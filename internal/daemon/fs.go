package daemon

import (
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/shx-dow/lantern-go/internal/filewire"
	"github.com/shx-dow/lantern-go/pkg/lantern"
)

// unknownDeviceError is a device reference that is neither a peer ID nor a
// paired alias. The handlers answer 404: the request is well-formed, and there
// is simply nothing by that name.
type unknownDeviceError struct{ ref string }

func (e *unknownDeviceError) Error() string {
	return fmt.Sprintf("no paired device named %q (see lantern trust list)", e.ref)
}

// resolveRef maps a device reference to a peer ID. A ref is either a full
// libp2p peer ID or the alias given at pairing time, so an agent can say
// "laptop" instead of pasting 52 characters of base58.
//
// A valid peer ID does not have to be paired locally. Push is gated by the
// receiver's trust and pairings are one-directional, so a sender that has
// paired nothing can still address the receiver by its raw peer ID. Only a
// ref that is neither paired nor a peer ID is an unknown device: passing that
// through would make the p2p layer answer with a peer ID parse error, which
// blames the syntax for what is really an unpaired or mistyped name.
func (h *Handler) resolveRef(ref string) (string, error) {
	return h.resolveDeviceRef(ref, true)
}

func (h *Handler) resolveDeviceRef(ref string, allowUnpaired bool) (string, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return "", fmt.Errorf("device must not be empty")
	}
	if h.daemon.Trust == nil {
		return ref, nil
	}
	// A peer ID contains no spaces and is long; try it verbatim first.
	entries := h.daemon.Trust.List()
	for _, e := range entries {
		if e.PeerID == ref {
			return e.PeerID, nil
		}
	}
	// Not paired here, but syntactically a peer ID: the receiver decides
	// whether the push is allowed, so let it be dialled.
	if _, err := peer.Decode(ref); err == nil {
		if allowUnpaired {
			return ref, nil
		}
		return "", &unknownDeviceError{ref: ref}
	}
	var match string
	for _, e := range entries {
		if strings.EqualFold(strings.TrimSpace(e.Alias), ref) {
			if match != "" {
				return "", fmt.Errorf("ambiguous device alias %q, use the full peer ID", ref)
			}
			match = e.PeerID
		}
	}
	if match != "" {
		return match, nil
	}
	return "", &unknownDeviceError{ref: ref}
}

// writeDeviceError answers a device reference error. An unknown device is a
// 404; an empty or otherwise malformed reference is the caller's bad input.
func writeDeviceError(w http.ResponseWriter, err error) {
	var unknown *unknownDeviceError
	if errors.As(err, &unknown) {
		writeError(w, http.StatusNotFound, err)
		return
	}
	writeError(w, http.StatusBadRequest, err)
}

type readResponse struct {
	Device   string `json:"device"`
	Path     string `json:"path"`
	Offset   int64  `json:"offset"`
	Length   int64  `json:"length"`
	Total    int64  `json:"total"`
	EOF      bool   `json:"eof"`
	Encoding string `json:"encoding"`
	Content  string `json:"content"`
	// SHA256 is the serving device's digest of the bytes in Content. A caller
	// that writes them to disk compares this against its own hash before
	// placing anything, which is what makes a download a verified landing.
	SHA256     string         `json:"sha256"`
	FileSHA256 string         `json:"file_sha256,omitempty"`
	Entry      *lantern.Entry `json:"entry,omitempty"`
	Warning    string         `json:"warning,omitempty"`
}

// encodeContent picks how file bytes are carried in a read response: text
// stays text so an agent can consume it directly, and anything that is not
// clean UTF-8 becomes base64. NUL bytes mark binary even when technically
// valid UTF-8. Callers get the encoding name alongside the payload so the
// agent never has to guess.
func encodeContent(data []byte) (encoding, content string) {
	if utf8.Valid(data) && !strings.ContainsRune(string(data), 0) {
		return "utf-8", string(data)
	}
	return "base64", base64.StdEncoding.EncodeToString(data)
}

// getRemoteRead pulls a byte range from a paired device. Text comes back
// as text and binary as base64, so an agent never has to guess how to
// interpret a payload or decode it into its context by hand.
func (h *Handler) getRemoteRead(w http.ResponseWriter, r *http.Request) {
	ref, err := h.resolveRef(r.PathValue("id"))
	if err != nil {
		writeDeviceError(w, err)
		return
	}
	path := r.URL.Query().Get("path")
	if path == "" {
		writeError(w, http.StatusBadRequest, fmt.Errorf("path is required"))
		return
	}
	offset, err := queryInt(r, "offset", 0)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	length, err := queryInt(r, "length", 0)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if offset < 0 {
		writeError(w, http.StatusBadRequest, fmt.Errorf("offset must not be negative"))
		return
	}

	w.Header().Add("Vary", "Accept")
	if r.Header.Get("Accept") == filewire.MediaType && offset == 0 && length == 8<<20 && r.URL.Query().Get("want_file_sha256") == "true" && h.daemon.ln != nil {
		started := false
		err := h.daemon.ln.StreamDownload(r.Context(), ref, path, func(size int64, digest string, body io.Reader) error {
			length, err := filewire.Length(size)
			if err != nil {
				return err
			}
			w.Header().Set("Content-Type", filewire.MediaType)
			w.Header().Set("Content-Length", strconv.FormatInt(length, 10))
			w.Header().Set("Lantern-Size", strconv.FormatInt(size, 10))
			w.Header().Set("Lantern-SHA256", digest)
			started = true
			w.WriteHeader(http.StatusOK)
			_, err = io.CopyN(w, body, length)
			return err
		})
		switch {
		case err == nil:
			h.daemon.RememberPeer(peerIDOf(ref))
			return
		case started:
			// Never append an error document or retry after committing a body.
			panic(http.ErrAbortHandler)
		case !errors.Is(err, lantern.ErrDownloadUnsupported):
			writeError(w, http.StatusBadGateway, err)
			return
		}
	}

	res, err := h.daemon.readFile(r.Context(), ref, path, offset, length, r.URL.Query().Get("want_file_sha256") == "true")
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}

	out := readResponse{
		Device: ref,
		Path:   path,
		Offset: offset,
		Length: int64(len(res.Data)),
		Total:  res.Entry.Size,
		EOF:    res.EOF,
		SHA256: res.SHA256, FileSHA256: res.FileSHA256,
		Entry: &res.Entry,
	}
	out.Encoding, out.Content = encodeContent(res.Data)
	if !res.EOF && res.Entry.Size > offset+int64(len(res.Data)) {
		out.Warning = fmt.Sprintf("partial read: %d of %d bytes; pass offset=%d to continue", len(res.Data), res.Entry.Size, offset+int64(len(res.Data)))
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *Handler) getRemoteStat(w http.ResponseWriter, r *http.Request) {
	ref, err := h.resolveRef(r.PathValue("id"))
	if err != nil {
		writeDeviceError(w, err)
		return
	}
	path := r.URL.Query().Get("path")
	if path == "" {
		writeError(w, http.StatusBadRequest, fmt.Errorf("path is required"))
		return
	}
	entry, err := h.daemon.StatFile(r.Context(), ref, path)
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"device": ref, "entry": entry})
}

type pushRequest struct {
	// To is the destination alias or peer ID.
	To string `json:"to"`
	// Path is the local file to send.
	Path string `json:"path"`
	// RemotePath is the destination on the target device. Defaults to the
	// source base name.
	RemotePath string `json:"remote_path,omitempty"`
	// Overwrite allows replacing an existing file on the target.
	Overwrite bool `json:"overwrite,omitempty"`
}

type pushResponse struct {
	Device      string          `json:"device"`
	RemotePath  string          `json:"remote_path"`
	Bytes       int64           `json:"bytes"`
	SHA256      string          `json:"sha256"`
	LocalSHA256 string          `json:"local_sha256"`
	Entry       *lantern.Entry  `json:"entry,omitempty"`
	Entries     []lantern.Entry `json:"entries,omitempty"`
	Truncated   bool            `json:"truncated,omitempty"`
}

// postPush sends a local file to a paired device. Only paths and metadata
// cross this API; the bytes move p2p, so pushing a large file costs the same
// request as pushing a small one.
func (h *Handler) postPush(w http.ResponseWriter, r *http.Request) {
	var req pushRequest
	if err := readJSONBody(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Errorf("invalid JSON: %w", err))
		return
	}
	if strings.TrimSpace(req.Path) == "" {
		writeError(w, http.StatusBadRequest, fmt.Errorf("path is required"))
		return
	}
	ref, err := h.resolveRef(req.To)
	if err != nil {
		writeDeviceError(w, err)
		return
	}

	res, err := h.daemon.PushFile(r.Context(), ref, req.Path, req.RemotePath, req.Overwrite)
	if err != nil {
		// A problem with the caller's own input is a 400; anything the
		// remote refused or could not reach is a 502.
		var bad *RequestError
		if errors.As(err, &bad) {
			writeError(w, http.StatusBadRequest, bad)
			return
		}
		writeError(w, http.StatusBadGateway, err)
		return
	}
	remotePath := req.RemotePath
	if remotePath == "" {
		remotePath = filepath.Base(filepath.Clean(req.Path))
	}
	resp := pushResponse{
		Device:      ref,
		RemotePath:  remotePath,
		Bytes:       res.Bytes,
		SHA256:      res.SHA256,
		LocalSHA256: res.LocalSHA256,
		// A directory push reports the tree it created; a file push reports
		// the file it stored. Sending both would mean one of them is always
		// absent, and a caller cannot tell which shape it got.
		Entries:   res.Entries,
		Truncated: res.Truncated,
	}
	if len(res.Entries) == 0 && !res.Truncated {
		entry := res.Entry
		resp.Entry = &entry
	}
	writeJSON(w, http.StatusOK, resp)
}

func queryInt(r *http.Request, key string, def int64) (int64, error) {
	raw := r.URL.Query().Get(key)
	if raw == "" {
		return def, nil
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid %s: %w", key, err)
	}
	return v, nil
}

// deviceInfo is one paired device with the details an agent needs to
// decide whether to reach for it.
//
// Reachable is only set when the caller asked to probe. `online` is a live
// connection, which says nothing about a peer that is merely idle, so
// ?probe=1 dials each device and reports whether a request would work now.
type deviceInfo struct {
	PeerID string `json:"peer_id"`
	Alias  string `json:"alias,omitempty"`
	// Tier is what this pairing actually confers. An agent needs it to
	// explain a refusal: "not paired" and "paired but read-only" need
	// different answers.
	Tier          string   `json:"tier,omitempty"`
	WritableRoots []string `json:"writable_roots,omitempty"`
	AddedAt       string   `json:"added_at,omitempty"`
	Online        bool     `json:"online"`
	Addresses     int      `json:"known_addresses"`
	// ObservedPaths lists live connections by kind, independent of stream selection.
	ObservedPaths []string `json:"observed_paths,omitempty"`
	Reachable     *bool    `json:"reachable,omitempty"`
	Error         string   `json:"error,omitempty"`
}

// getDevices lists paired devices and whether each is currently connected,
// so an agent can pick a live target instead of guessing.
//
// Probing is opt-in via ?probe=1 because it opens connections: Lantern
// deliberately does not connect to a device merely to learn whether it is
// there. An operator debugging reachability asks for that cost once.
func (h *Handler) getDevices(w http.ResponseWriter, r *http.Request) {
	if h.daemon.Trust == nil {
		writeError(w, http.StatusServiceUnavailable, fmt.Errorf("pairing is not configured on this daemon"))
		return
	}
	probe := isTruthy(r.URL.Query().Get("probe"))
	entries := h.daemon.Trust.List()

	// Probe concurrently: each dial is bounded, but serialising them would
	// make N unreachable peers take N times the timeout. Nothing dials unless
	// the caller asked for a probe; a listing must not open connections.
	type probeResult struct {
		ok    bool
		error string
	}
	results := make([]probeResult, len(entries))
	if probe {
		var wg sync.WaitGroup
		for i, e := range entries {
			wg.Add(1)
			go func(i int, ref string) {
				defer wg.Done()
				err := h.probeDevice(r.Context(), ref)
				ok := err == nil
				msg := ""
				if err != nil {
					msg = err.Error()
				}
				results[i] = probeResult{ok: ok, error: msg}
			}(i, e.PeerID)
		}
		wg.Wait()
	}

	connected := map[string]bool{}
	if node := h.daemon.node(); node != nil && node.Host != nil {
		for _, p := range node.Host.Network().Peers() {
			connected[p.String()] = true
		}
	}
	node := h.daemon.node()
	out := make([]deviceInfo, 0, len(entries))
	for i, e := range entries {
		addrs := 0
		var paths []string
		if node != nil && node.Host != nil {
			if id, err := peer.Decode(e.PeerID); err == nil {
				addrs = len(node.Host.Peerstore().Addrs(id))
				paths = observedPaths(node.Host.Network().ConnsToPeer(id))
			}
		}
		info := deviceInfo{
			PeerID:        e.PeerID,
			Alias:         e.Alias,
			Tier:          string(e.Tier),
			WritableRoots: e.WritableRoots,
			AddedAt:       e.AddedAt,
			Online:        connected[e.PeerID],
			Addresses:     addrs,
			ObservedPaths: paths,
		}
		if probe {
			ok := results[i].ok
			info.Reachable = &ok
			info.Error = results[i].error
		}
		out = append(out, info)
	}
	writeJSON(w, http.StatusOK, map[string]any{"devices": out})
}

// isTruthy reads a query flag. Only an explicit affirmative counts, so a
// stray empty value cannot silently switch on an expensive code path.
func isTruthy(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes":
		return true
	}
	return false
}
