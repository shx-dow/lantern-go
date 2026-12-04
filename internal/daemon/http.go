package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
)

// Handler exposes the daemon over localhost HTTP for the CLI, GUI, and
// future MCP shim. All responses are JSON; bytes never flow through here.
type Handler struct {
	daemon     *Daemon
	peerID     string
	addrs      []string
	lanOnly    bool
	deviceName string
	defaultTTL time.Duration
	uploadDir  string
	p2pPort    int
	httpAddr   string
	stateDir   string
	// uploads tracks the browser uploads this daemon created, so cleanup and
	// sweeping act on identities this process owns rather than on a path from
	// a request.
	uploadsMu sync.Mutex
	uploads   *uploadRegistry
	// probeDevice is the reachability probe behind GET /v1/devices. It is a
	// field so a test can count dials without a network; NewHandler binds it
	// to the daemon's real probe.
	probeDevice func(context.Context, string) error
}

// NewHandler builds HTTP routes around d. peerID/addrs describe this node
// for GET /v1/status. defaultTTL applies to shares without ttl_seconds.
// uploadDir roots browser uploads (defaults to the OS temp dir).
func NewHandler(d *Daemon, peerID string, addrs []string, lanOnly bool, defaultTTL time.Duration, uploadDir string) *Handler {
	h := &Handler{daemon: d, peerID: peerID, addrs: addrs, lanOnly: lanOnly, defaultTTL: defaultTTL, uploadDir: uploadDir}
	if d != nil {
		h.probeDevice = d.ProbeDevice
	}
	return h
}

// WithP2PPort sets the libp2p listen port reported by GET /v1/status. Zero
// means the port was left random, which doctor surfaces as a warning because
// it invalidates any --peer address recorded on another device.
func (h *Handler) WithP2PPort(port int) *Handler {
	h.p2pPort = port
	return h
}

// WithDeviceName sets the human alias reported by GET /v1/status.
func (h *Handler) WithDeviceName(name string) *Handler {
	h.deviceName = name
	return h
}

// WithHTTPAddr sets the bound HTTP address reported by GET /v1/status. It is
// the listener's resolved address, so a daemon started on port 0 reports the
// port the kernel chose rather than 0.
func (h *Handler) WithHTTPAddr(addr string) *Handler {
	h.httpAddr = addr
	return h
}

// WithStateDir sets the resolved state directory reported by GET /v1/status.
// Clients that were given a custom --data-dir need this to find the token and
// the pairing store without guessing at the per-user default.
func (h *Handler) WithStateDir(dir string) *Handler {
	h.stateDir = dir
	return h
}

// registry returns the upload registry, creating it on first use so a Handler
// built directly still works.
func (h *Handler) registry() *uploadRegistry {
	h.uploadsMu.Lock()
	defer h.uploadsMu.Unlock()
	if h.uploads == nil {
		h.uploads = newUploadRegistry()
	}
	return h.uploads
}

// Route is one method and path pattern the daemon serves.
type Route struct {
	Method  string
	Pattern string
}

type route struct {
	Route
	handler http.HandlerFunc
}

// routeTable is the single list of v1 endpoints. Routes registers it and
// RouteTable exposes it to the spec test, so a route cannot exist in only one
// of the daemon and api/openapi.yaml.
func (h *Handler) routeTable() []route {
	return []route{
		{Route{"POST", "/v1/shares"}, h.postShares},
		{Route{"GET", "/v1/shares"}, h.getShares},
		{Route{"DELETE", "/v1/shares/{id}"}, h.deleteTransfer},
		{Route{"POST", "/v1/fetches"}, h.postFetches},
		{Route{"GET", "/v1/transfers"}, h.getTransfers},
		{Route{"GET", "/v1/transfers/{id}"}, h.getTransfer},
		{Route{"DELETE", "/v1/transfers/{id}"}, h.deleteTransfer},
		{Route{"GET", "/v1/history"}, h.getHistory},
		{Route{"GET", "/v1/status"}, h.getStatus},
		{Route{"GET", "/v1/peers"}, h.getPeers},
		{Route{"POST", "/v1/uploads"}, h.postUploads},
		{Route{"GET", "/v1/events"}, h.getEvents},
		{Route{"GET", "/v1/trust"}, h.getTrust},
		{Route{"POST", "/v1/trust"}, h.postTrust},
		{Route{"PATCH", "/v1/trust/{id}"}, h.patchTrust},
		{Route{"DELETE", "/v1/trust/{id}"}, h.deleteTrust},
		{Route{"POST", "/v1/pairing/invitations"}, h.postPairingInvitations},
		{Route{"POST", "/v1/pairing/redeem"}, h.postPairingRedeem},
		{Route{"GET", "/v1/files"}, h.getFiles},
		{Route{"GET", "/v1/devices"}, h.getDevices},
		{Route{"GET", "/v1/peers/{id}/files"}, h.getRemoteFiles},
		{Route{"GET", "/v1/peers/{id}/read"}, h.getRemoteRead},
		{Route{"GET", "/v1/peers/{id}/stat"}, h.getRemoteStat},
		{Route{"POST", "/v1/pushes"}, h.postPush},
	}
}

// Routes registers v1 endpoints on mux.
func (h *Handler) Routes(mux *http.ServeMux) {
	for _, r := range h.routeTable() {
		mux.HandleFunc(r.Method+" "+r.Pattern, r.handler)
	}
}

// RouteTable lists every method and path the daemon serves. The API spec test
// compares it with api/openapi.yaml.
func (h *Handler) RouteTable() []Route {
	routes := h.routeTable()
	out := make([]Route, len(routes))
	for i, r := range routes {
		out[i] = r.Route
	}
	return out
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// maxJSONBody bounds a JSON request body. Every request in this API is a small
// document of paths, aliases, and flags, so 64 KiB is generous; without a
// bound, a single oversized field would be buffered into memory in full.
const maxJSONBody = 64 * 1024

// readJSONBody reads one bounded JSON request body into dst.
func readJSONBody(w http.ResponseWriter, r *http.Request, dst any) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBody)
	return json.NewDecoder(r.Body).Decode(dst)
}

func writeError(w http.ResponseWriter, status int, err error) {
	writeJSON(w, status, map[string]string{"error": err.Error()})
}

type shareRequest struct {
	Path       string `json:"path"`
	TTLSeconds int64  `json:"ttl_seconds,omitempty"`
}

func (h *Handler) postShares(w http.ResponseWriter, r *http.Request) {
	var req shareRequest
	if err := readJSONBody(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Errorf("invalid JSON: %w", err))
		return
	}
	if req.TTLSeconds < 0 {
		writeError(w, http.StatusBadRequest, fmt.Errorf("ttl_seconds must not be negative"))
		return
	}
	ttl := time.Duration(req.TTLSeconds) * time.Second
	if ttl == 0 {
		ttl = h.defaultTTL
	}
	// Claim the upload before starting the share. If the share terminates while
	// this call is still in flight, the claim is already held, so a sweep
	// cannot remove the source out from under it.
	uploadPath := uploadKey(req.Path)
	claimed := h.registry().claim(uploadPath)
	if !claimed && h.isManagedUpload(uploadPath) {
		// The registry does not own this path: the sweep took it, or this
		// daemon restarted before recovering it. Sharing it would race the
		// deletion, so refuse instead of handing out a file that may vanish.
		writeError(w, http.StatusConflict, fmt.Errorf("this upload is no longer available; upload the file again"))
		return
	}
	sharePath := req.Path
	if claimed {
		sharePath = uploadPath
	}
	rec, err := h.daemon.Share(sharePath, ttl)
	if err != nil {
		// A browser upload whose share was never created has no purpose left.
		if claimed {
			h.registry().release(uploadPath)
		}
		writeError(w, http.StatusBadRequest, err)
		return
	}
	// A browser upload lives only for the share it was made for. Registering
	// it here means revoking, expiry, completion, and failure all release it.
	if claimed {
		h.daemon.RemoveWhenDone(rec.ID, func() { h.registry().release(uploadPath) })
	}
	snap := mustGet(h, rec.ID)
	writeJSON(w, http.StatusCreated, snap)
}

func (h *Handler) getShares(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"shares": h.daemon.List(KindShare)})
}

type fetchRequest struct {
	Code   string `json:"code"`
	OutDir string `json:"out_dir"`
}

func (h *Handler) postFetches(w http.ResponseWriter, r *http.Request) {
	var req fetchRequest
	if err := readJSONBody(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Errorf("invalid JSON: %w", err))
		return
	}
	outDir := strings.TrimSpace(req.OutDir)
	if outDir == "" {
		outDir = h.defaultDownloadDir()
	}
	rec, err := h.daemon.Fetch(req.Code, outDir)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	snap := mustGet(h, rec.ID)
	writeJSON(w, http.StatusCreated, snap)
}

// defaultDownloadDir is where a fetch lands when the caller does not name a
// destination. It is a per-user directory rather than the daemon's working
// directory, which a service may set somewhere unexpected or unwritable.
func (h *Handler) defaultDownloadDir() string {
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, "Downloads")
	}
	if h.stateDir != "" {
		return filepath.Join(h.stateDir, "downloads")
	}
	return "downloads"
}

func (h *Handler) getTransfers(w http.ResponseWriter, r *http.Request) {
	kind := Kind(strings.TrimSpace(r.URL.Query().Get("kind")))
	if kind != "" && kind != KindShare && kind != KindFetch {
		writeError(w, http.StatusBadRequest, fmt.Errorf("invalid kind %q", kind))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"transfers": h.daemon.List(kind)})
}

func (h *Handler) getTransfer(w http.ResponseWriter, r *http.Request) {
	rec, ok := h.daemon.Get(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, fmt.Errorf("transfer not found"))
		return
	}
	writeJSON(w, http.StatusOK, rec)
}

func (h *Handler) deleteTransfer(w http.ResponseWriter, r *http.Request) {
	if !h.daemon.Cancel(r.PathValue("id")) {
		writeError(w, http.StatusNotFound, fmt.Errorf("transfer not found"))
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) getHistory(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"history": h.daemon.History()})
}

func (h *Handler) getStatus(w http.ResponseWriter, _ *http.Request) {
	// A nil slice would encode as null; clients iterate this list.
	shared := []string{}
	if h.daemon != nil && h.daemon.SharedDirs != nil {
		shared = h.daemon.SharedDirs
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"peer_id":     h.peerID,
		"addrs":       h.addrs,
		"lan_only":    h.lanOnly,
		"device_name": h.deviceName,
		// http_addr is the listener's resolved address. A daemon started on
		// port 0 is only reachable at the port reported here and in its
		// startup line, not at the :0 it was asked for.
		"http_addr": h.httpAddr,
		// state_dir is the resolved --data-dir. It is where the token and
		// pairings live, which a client cannot derive from a custom path
		// unless the daemon says so.
		"state_dir": h.stateDir,
		// p2p_port is 0 when the daemon was started without a fixed
		// --p2p-port, which means the listen port changes on every restart
		// and any --peer address recorded elsewhere goes stale. Reporting it
		// is what lets `lantern doctor` say so instead of guessing.
		"p2p_port": h.p2pPort,
		// shared_dirs is what paired devices may read, as the daemon
		// resolved it. A root that does not exist on disk is invisible at
		// every later step, so doctor needs the paths to check them.
		"shared_dirs": shared,
	})
}

func (h *Handler) getPeers(w http.ResponseWriter, _ *http.Request) {
	peers := h.daemon.Peers()
	if peers == nil {
		peers = []PeerInfo{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"peers": peers})
}

// getEvents streams transfer events as SSE. Clients reconnect with
// Last-Event-ID ignored in v1; they reconcile via GET /v1/transfers.
func (h *Handler) getEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, fmt.Errorf("streaming unsupported"))
		return
	}
	// Subscribe before the response headers go out. A client treats the first
	// bytes as proof that it is listening, and a terminal event broadcast
	// between that point and the subscription would otherwise be lost, leaving
	// the client on a stream that will never carry the ending it waits for.
	events, unsub := h.daemon.Subscribe(64)
	defer unsub()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	_, _ = fmt.Fprintf(w, ": connected\n\n")
	flusher.Flush()

	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case e, ok := <-events:
			if !ok {
				return
			}
			data, _ := json.Marshal(e)
			_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", e.Type, data)
			flusher.Flush()
		case <-ticker.C:
			_, _ = fmt.Fprintf(w, ": ping\n\n")
			flusher.Flush()
		}
	}
}

func mustGet(h *Handler, id string) Record {
	rec, _ := h.daemon.Get(id)
	return rec
}

type trustRequest struct {
	PeerID string `json:"peer_id"`
	Alias  string `json:"alias,omitempty"`
	// Tier is the standing capability the pairing confers. Absent means
	// DefaultTier, which is read-only: pairing alone never grants a write.
	Tier AccessTier `json:"tier,omitempty"`
	// WritableRoots confines this device to a subset of this daemon's
	// writable dirs. It can only narrow them, never widen them.
	WritableRoots []string `json:"writable_roots,omitempty"`
}

func (h *Handler) trustStore() (*TrustStore, error) {
	if h.daemon.Trust == nil {
		return nil, fmt.Errorf("pairing is not configured on this daemon")
	}
	return h.daemon.Trust, nil
}

func (h *Handler) getTrust(w http.ResponseWriter, _ *http.Request) {
	store, err := h.trustStore()
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"trusted": store.List()})
}

// trustPatchRequest is the PATCH body. Unlike trustRequest, every field is a
// pointer or slice so an omitted field (nil) is distinguishable from one
// explicitly set to empty: {"alias":""} clears the alias, while omitting
// "alias" leaves it alone. A tier must not be empty, because an empty tier is
// not a revocation — use "none".
type trustPatchRequest struct {
	Alias         *string     `json:"alias"`
	Tier          *AccessTier `json:"tier"`
	WritableRoots []string    `json:"writable_roots"`
}

// PATCH /v1/trust/{id} changes an existing pairing without re-adding it, so
// granting or revoking a tier is one call and cannot clobber the alias or the
// cached addresses.
func (h *Handler) patchTrust(w http.ResponseWriter, r *http.Request) {
	store, err := h.trustStore()
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, err)
		return
	}
	peerID, err := h.resolveTrustRef(r.PathValue("id"))
	if err != nil {
		writeDeviceError(w, err)
		return
	}
	var req trustPatchRequest
	if err := readJSONBody(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Errorf("invalid JSON: %w", err))
		return
	}

	_, found := store.Get(peerID)
	if !found {
		writeError(w, http.StatusNotFound, fmt.Errorf("peer not found"))
		return
	}
	// Only the fields present in the request change. An absent tier or root
	// list leaves the existing one alone, so a caller cannot revoke a tier by
	// forgetting to resend it. The whole request is validated and saved as one
	// change, so a later invalid field cannot leave an earlier one applied.
	patch := TrustPatch{WritableRoots: req.WritableRoots}
	if req.Tier != nil {
		tier := strings.TrimSpace(string(*req.Tier))
		if tier == "" {
			writeError(w, http.StatusBadRequest, fmt.Errorf("tier must not be empty; use %q to revoke access", TierNone))
			return
		}
		patch.Tier = &tier
	}
	if req.Alias != nil {
		alias := *req.Alias
		patch.Alias = &alias
	}
	entry, err := store.Patch(peerID, patch, h.daemon.WritableRoots)
	if err != nil {
		writeTrustError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, entry)
}

// writeTrustError separates a change the caller got wrong (400) from one the
// daemon could not persist (500). Reporting a disk failure as a bad request
// hides an operational problem behind a message about the request body.
func writeTrustError(w http.ResponseWriter, err error) {
	if errors.Is(err, ErrNotPersisted) {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeError(w, http.StatusBadRequest, err)
}

func (h *Handler) postTrust(w http.ResponseWriter, r *http.Request) {
	store, err := h.trustStore()
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, err)
		return
	}
	var req trustRequest
	if err := readJSONBody(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Errorf("invalid JSON: %w", err))
		return
	}
	// A peer ID that does not decode names a device that does not exist:
	// nothing can ever dial it, and a "paired" device that can never be
	// reached is the most confusing state this store can be in. Store the
	// canonical form too, because every lookup at transfer time compares
	// against the string libp2p reports, not against what was pasted.
	wanted := strings.TrimSpace(req.PeerID)
	if wanted == "" {
		writeError(w, http.StatusBadRequest, fmt.Errorf("peer_id must not be empty"))
		return
	}
	peerID, err := peer.Decode(wanted)
	if err != nil {
		writeError(w, http.StatusBadRequest, fmt.Errorf("peer_id %q is not a libp2p peer ID (paste the ID `lantern status` prints on the other device)", wanted))
		return
	}
	entry, err := store.Add(TrustSpec{
		PeerID:        peerID.String(),
		Alias:         strings.TrimSpace(req.Alias),
		Tier:          string(req.Tier),
		WritableRoots: req.WritableRoots,
		DeviceRoots:   h.daemon.WritableRoots,
	})
	if err != nil {
		writeTrustError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, entry)
}

func (h *Handler) deleteTrust(w http.ResponseWriter, r *http.Request) {
	store, err := h.trustStore()
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, err)
		return
	}
	peerID, err := h.resolveTrustRef(r.PathValue("id"))
	if err != nil {
		writeDeviceError(w, err)
		return
	}
	removed, err := store.Remove(peerID)
	if err != nil {
		// The pairing is still in effect on disk; saying "unpaired" would
		// make the next restart bring the device back.
		writeError(w, http.StatusInternalServerError, fmt.Errorf("unpair: %w", err))
		return
	}
	if !removed {
		writeError(w, http.StatusNotFound, fmt.Errorf("peer not found"))
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// resolveTrustRef maps an alias or a peer ID to the stored peer ID. A ref that
// matches neither is an unknown device, so the handler can answer 404 with the
// name that was actually typed rather than a bare "peer not found".
func (h *Handler) resolveTrustRef(ref string) (string, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return "", fmt.Errorf("device must not be empty")
	}
	if h.daemon.Trust == nil {
		return ref, nil
	}
	for _, e := range h.daemon.Trust.List() {
		if e.PeerID == ref {
			return e.PeerID, nil
		}
	}
	for _, e := range h.daemon.Trust.List() {
		if e.Alias != "" && strings.EqualFold(e.Alias, ref) {
			return e.PeerID, nil
		}
	}
	return "", &unknownDeviceError{ref: ref}
}

func (h *Handler) getFiles(w http.ResponseWriter, r *http.Request) {
	entries, err := ListSharedFiles(h.daemon.SharedDirs, r.URL.Query().Get("dir"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if entries == nil {
		entries = []FileEntry{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"files": entries})
}

func (h *Handler) getRemoteFiles(w http.ResponseWriter, r *http.Request) {
	ref, err := h.resolveRef(r.PathValue("id"))
	if err != nil {
		writeDeviceError(w, err)
		return
	}
	entries, err := h.daemon.RemoteFiles(r.Context(), ref, r.URL.Query().Get("dir"))
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	if entries == nil {
		writeJSON(w, http.StatusOK, map[string]any{"files": []any{}})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"files": entries})
}
