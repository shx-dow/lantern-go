package bench

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shx-dow/lantern-go/internal/storage"
)

// fakeWorld links the in-process fake daemons so cross-daemon actions such as
// invitation pairing, neighboring discovery, and remote reads can be observed
// without spawning the real product binary.
type fakeWorld struct {
	mu                   sync.Mutex
	nextID               int
	peerIDs              map[string]string
	nodes                map[string]*fakeNode
	invitations          map[string]*fakeInvitation
	shares               map[string]*fakeShare
	nextInvite           int
	failNextPairing      bool
	discoveryBlocked     bool
	discoveryPollsNeeded int
}

type fakeInvitation struct {
	issuer *fakeNode
}

func newFakeLauncher() *fakeLauncher {
	return &fakeLauncher{world: &fakeWorld{
		peerIDs:              make(map[string]string),
		nodes:                make(map[string]*fakeNode),
		invitations:          make(map[string]*fakeInvitation),
		shares:               make(map[string]*fakeShare),
		discoveryPollsNeeded: 2,
	}}
}

func (w *fakeWorld) allocID() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.nextID++
	return w.nextID
}

func (w *fakeWorld) peerIDFor(dataDir, token string, candidate int) string {
	key := dataDir + "\x00" + token
	w.mu.Lock()
	defer w.mu.Unlock()
	if id, ok := w.peerIDs[key]; ok {
		return id
	}
	id := fmt.Sprintf("12D3KooWBenchFake%03d", candidate)
	w.peerIDs[key] = id
	return id
}

func (w *fakeWorld) register(n *fakeNode) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.nodes[n.peerID] = n
}

func (w *fakeWorld) lookupNode(peerID string) *fakeNode {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.nodes[peerID]
}

func (w *fakeWorld) createInvitation(issuer *fakeNode) string {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.nextInvite++
	code := fmt.Sprintf("invitation-%s-%d", issuer.peerID, w.nextInvite)
	w.invitations[code] = &fakeInvitation{issuer: issuer}
	return code
}

func (w *fakeWorld) lookupInvitation(code string) (*fakeInvitation, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	inv, ok := w.invitations[code]
	return inv, ok
}

func (w *fakeWorld) consumePairingFailure() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.failNextPairing {
		return false
	}
	w.failNextPairing = false
	return true
}

func (w *fakeWorld) registerShare(share *fakeShare) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.shares[share.code] = share
}

func (w *fakeWorld) lookupShare(code string) (*fakeShare, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	share, ok := w.shares[code]
	return share, ok
}

func (w *fakeWorld) discoverySettings() (blocked bool, needed int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.discoveryPollsNeeded <= 0 {
		return w.discoveryBlocked, 1
	}
	return w.discoveryBlocked, w.discoveryPollsNeeded
}

type fakeLauncher struct {
	world *fakeWorld

	mu       sync.Mutex
	specs    []ProcessSpec
	procs    []*fakeProcess
	nodes    []*fakeNode
	startErr error
	quiet    bool
	exitErr  error
}

type fakeProcess struct {
	pid      int
	node     *fakeNode
	done     chan struct{}
	waitErr  error
	early    bool
	stopOnce sync.Once
}

func (p *fakeProcess) PID() int { return p.pid }

func (p *fakeProcess) Wait() error {
	if p.early {
		return p.waitErr
	}
	<-p.done
	return nil
}

func (p *fakeProcess) Kill() error {
	if p.early {
		return nil
	}
	p.stopOnce.Do(func() {
		if p.node != nil {
			p.node.close()
		}
		close(p.done)
	})
	return nil
}

func cloneProcessSpec(spec ProcessSpec) ProcessSpec {
	out := spec
	out.Args = append([]string(nil), spec.Args...)
	out.Env = append([]string(nil), spec.Env...)
	return out
}

func (l *fakeLauncher) Start(spec ProcessSpec) (Process, error) {
	l.mu.Lock()
	l.specs = append(l.specs, cloneProcessSpec(spec))
	startErr := l.startErr
	quiet := l.quiet
	exitErr := l.exitErr
	l.mu.Unlock()
	if startErr != nil {
		return nil, startErr
	}
	if exitErr != nil {
		id := l.world.allocID()
		proc := &fakeProcess{pid: 6000 + id, done: make(chan struct{}), waitErr: exitErr, early: true}
		l.mu.Lock()
		l.procs = append(l.procs, proc)
		l.mu.Unlock()
		return proc, nil
	}
	parsed, err := parseFakeArgs(spec.Args)
	if err != nil {
		return nil, err
	}
	id := l.world.allocID()
	p2pPort := 0
	if parsed.p2pPort != "" {
		parsedPort, err := strconv.Atoi(parsed.p2pPort)
		if err != nil || parsedPort < 0 {
			return nil, fmt.Errorf("fake daemon invalid --p2p-port %q", parsed.p2pPort)
		}
		p2pPort = parsedPort
	}
	listenPort := p2pPort
	if listenPort == 0 {
		listenPort = 41000 + id
	}
	node := &fakeNode{
		world:         l.world,
		id:            id,
		peerID:        l.world.peerIDFor(parsed.dataDir, parsed.token, id),
		deviceName:    parsed.deviceName,
		token:         parsed.token,
		configPath:    parsed.configPath,
		dataDir:       parsed.dataDir,
		sharedDirs:    append([]string(nil), parsed.sharedDirs...),
		writableDirs:  append([]string(nil), parsed.writableDirs...),
		allowWrites:   parsed.allowWrites,
		staticPeerIDs: parseStaticPeerIDs(parsed.peers),
		p2pPort:       p2pPort,
		p2pAddr:       fmt.Sprintf("/ip4/127.0.0.1/tcp/%d", listenPort),
		trust:         make(map[string]fakeTrustEntry),
		shares:        make(map[string]*fakeShare),
		transfers:     make(map[string]transferRecord),
	}
	server := httptest.NewServer(http.HandlerFunc(node.serveHTTP))
	node.server = server
	node.httpAddr = server.Listener.Addr().String()
	l.world.register(node)
	if !quiet && spec.Stdout != nil {
		fmt.Fprintf(spec.Stdout, "lantern daemon listening on http://%s\n", node.httpAddr)
	}
	proc := &fakeProcess{pid: 6000 + id, node: node, done: make(chan struct{})}
	l.mu.Lock()
	l.procs = append(l.procs, proc)
	l.nodes = append(l.nodes, node)
	l.mu.Unlock()
	return proc, nil
}

func (l *fakeLauncher) Close() {
	l.mu.Lock()
	procs := append([]*fakeProcess(nil), l.procs...)
	l.mu.Unlock()
	for _, p := range procs {
		_ = p.Kill()
	}
}

func (l *fakeLauncher) Specs() []ProcessSpec {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]ProcessSpec, len(l.specs))
	for i, spec := range l.specs {
		out[i] = cloneProcessSpec(spec)
	}
	return out
}

func (l *fakeLauncher) Nodes() []*fakeNode {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]*fakeNode(nil), l.nodes...)
}

func (l *fakeLauncher) Processes() []*fakeProcess {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]*fakeProcess(nil), l.procs...)
}

type parsedFakeArgs struct {
	configPath   string
	dataDir      string
	deviceName   string
	token        string
	sharedDirs   []string
	writableDirs []string
	peers        []string
	allowWrites  bool
	addr         string
	p2pPort      string
	lan          string
	bootstrap    string
}

func parseFakeArgs(args []string) (parsedFakeArgs, error) {
	var out parsedFakeArgs
	if len(args) == 0 || args[0] != "daemon" {
		return out, fmt.Errorf("fake daemon expects a daemon subcommand, got %v", args)
	}
	needValue := func(i *int, flag string) (string, error) {
		if *i+1 >= len(args) {
			return "", fmt.Errorf("fake daemon flag %s has no value", flag)
		}
		*i++
		return args[*i], nil
	}
	csv := func(v string) []string {
		var parts []string
		for _, p := range strings.Split(v, ",") {
			if p = strings.TrimSpace(p); p != "" {
				parts = append(parts, p)
			}
		}
		return parts
	}
	for i := 1; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--allow-writes":
			out.allowWrites = true
		case strings.HasPrefix(arg, "--lan="):
			out.lan = strings.TrimPrefix(arg, "--lan=")
		case arg == "--config":
			v, err := needValue(&i, arg)
			if err != nil {
				return out, err
			}
			out.configPath = v
		case arg == "--data-dir":
			v, err := needValue(&i, arg)
			if err != nil {
				return out, err
			}
			out.dataDir = v
		case arg == "--device-name":
			v, err := needValue(&i, arg)
			if err != nil {
				return out, err
			}
			out.deviceName = v
		case arg == "--token":
			v, err := needValue(&i, arg)
			if err != nil {
				return out, err
			}
			out.token = v
		case arg == "--shared-dirs":
			v, err := needValue(&i, arg)
			if err != nil {
				return out, err
			}
			out.sharedDirs = csv(v)
		case arg == "--writable-dirs":
			v, err := needValue(&i, arg)
			if err != nil {
				return out, err
			}
			out.writableDirs = csv(v)
		case arg == "--peer":
			v, err := needValue(&i, arg)
			if err != nil {
				return out, err
			}
			out.peers = append(out.peers, csv(v)...)
		case arg == "--addr":
			v, err := needValue(&i, arg)
			if err != nil {
				return out, err
			}
			out.addr = v
		case arg == "--p2p-port":
			v, err := needValue(&i, arg)
			if err != nil {
				return out, err
			}
			out.p2pPort = v
		case arg == "--bootstrap":
			v, err := needValue(&i, arg)
			if err != nil {
				return out, err
			}
			out.bootstrap = v
		default:
			return out, fmt.Errorf("fake daemon does not understand argument %q", arg)
		}
	}
	if out.configPath == "" || out.dataDir == "" || out.deviceName == "" || out.token == "" {
		return out, fmt.Errorf("fake daemon missing required arguments: %+v", out)
	}
	return out, nil
}

func parseStaticPeerIDs(peers []string) map[string]bool {
	out := make(map[string]bool, len(peers))
	for _, peer := range peers {
		if idx := strings.LastIndex(peer, "/p2p/"); idx >= 0 {
			if id := strings.TrimSpace(peer[idx+len("/p2p/"):]); id != "" {
				out[id] = true
			}
		}
	}
	return out
}

type fakeRequest struct {
	Method   string
	Path     string
	RawQuery string
	Auth     string
	Body     string
}

type fakeTrustEntry struct {
	PeerID  string `json:"peer_id"`
	Alias   string `json:"alias,omitempty"`
	AddedAt string `json:"added_at,omitempty"`
	Tier    string `json:"tier,omitempty"`
}

type fakeDevice struct {
	PeerID         string `json:"peer_id"`
	Alias          string `json:"alias,omitempty"`
	Tier           string `json:"tier,omitempty"`
	Online         bool   `json:"online"`
	KnownAddresses int    `json:"known_addresses"`
}

type fakeShare struct {
	code     string
	owner    *fakeNode
	path     string
	fileName string
	fileSize int64
}

type fakePushEntry struct {
	Name  string `json:"name"`
	Size  int64  `json:"size"`
	IsDir bool   `json:"is_dir,omitempty"`
}

type fakeNode struct {
	world         *fakeWorld
	id            int
	peerID        string
	deviceName    string
	token         string
	configPath    string
	dataDir       string
	sharedDirs    []string
	writableDirs  []string
	allowWrites   bool
	staticPeerIDs map[string]bool
	p2pPort       int
	p2pAddr       string
	httpAddr      string
	server        *httptest.Server
	closeOnce     sync.Once

	mu                 sync.Mutex
	trust              map[string]fakeTrustEntry
	requests           []fakeRequest
	devicePolls        int
	shareSeq           int
	shares             map[string]*fakeShare
	transfers          map[string]transferRecord
	retryClaimFailures int
}

func (n *fakeNode) close() {
	n.closeOnce.Do(func() {
		if n.server != nil {
			n.server.CloseClientConnections()
			n.server.Close()
		}
	})
}

func writeFakeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func (n *fakeNode) recordRequest(r *http.Request) {
	var body []byte
	if r.Body != nil {
		body, _ = io.ReadAll(io.LimitReader(r.Body, 8<<20))
		_ = r.Body.Close()
		r.Body = io.NopCloser(bytes.NewReader(body))
	}
	n.mu.Lock()
	n.requests = append(n.requests, fakeRequest{
		Method:   r.Method,
		Path:     r.URL.Path,
		RawQuery: r.URL.RawQuery,
		Auth:     r.Header.Get("Authorization"),
		Body:     string(body),
	})
	n.mu.Unlock()
}

func (n *fakeNode) Requests() []fakeRequest {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]fakeRequest(nil), n.requests...)
}

func (n *fakeNode) serveHTTP(w http.ResponseWriter, r *http.Request) {
	n.recordRequest(r)
	if r.Header.Get("Authorization") != "Bearer "+n.token {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	path := r.URL.Path
	switch {
	case r.Method == http.MethodGet && path == "/v1/status":
		n.handleStatus(w)
	case r.Method == http.MethodGet && path == "/v1/trust":
		n.handleTrustList(w)
	case r.Method == http.MethodPost && path == "/v1/trust":
		n.handleTrustAdd(w, r)
	case r.Method == http.MethodGet && path == "/v1/devices":
		n.handleDevices(w)
	case r.Method == http.MethodPost && path == "/v1/pairing/invitations":
		n.handleInvitation(w)
	case r.Method == http.MethodPost && strings.HasPrefix(path, "/v1/pairing/redeem-from/"):
		n.handleRedeem(w, r)
	case r.Method == http.MethodPost && path == "/v1/shares":
		n.handleShare(w, r)
	case r.Method == http.MethodPost && path == "/v1/fetches":
		n.handleFetch(w, r)
	case r.Method == http.MethodGet && strings.HasPrefix(path, "/v1/transfers/"):
		n.handleGetTransfer(w, r)
	case r.Method == http.MethodDelete && strings.HasPrefix(path, "/v1/transfers/"):
		n.handleCancelTransfer(w, r)
	case r.Method == http.MethodGet && strings.HasPrefix(path, "/v1/peers/"):
		n.handleRead(w, r)
	case r.Method == http.MethodPost && path == "/v1/pushes":
		n.handlePush(w, r)
	default:
		http.Error(w, "fake daemon route not found: "+r.Method+" "+path, http.StatusNotFound)
	}
}

func (n *fakeNode) handleStatus(w http.ResponseWriter) {
	writeFakeJSON(w, http.StatusOK, Status{
		PeerID:     n.peerID,
		DeviceName: n.deviceName,
		Addrs:      []string{n.p2pAddr},
		LANOnly:    true,
		P2PPort:    n.p2pPort,
		HTTPAddr:   n.httpAddr,
		StateDir:   n.dataDir,
		SharedDirs: append([]string(nil), n.sharedDirs...),
	})
}

func (n *fakeNode) addTrustEntry(peerID, alias, tier string) {
	if tier == "" {
		tier = "read"
	}
	n.mu.Lock()
	n.trust[peerID] = fakeTrustEntry{
		PeerID:  peerID,
		Alias:   alias,
		AddedAt: time.Now().UTC().Format(time.RFC3339Nano),
		Tier:    tier,
	}
	n.mu.Unlock()
}

func (n *fakeNode) trustEntry(peerID string) (fakeTrustEntry, bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	entry, ok := n.trust[peerID]
	return entry, ok
}

func (n *fakeNode) handleTrustAdd(w http.ResponseWriter, r *http.Request) {
	var body struct {
		PeerID string `json:"peer_id"`
		Alias  string `json:"alias"`
		Tier   string `json:"tier"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "invalid trust request: "+err.Error(), http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(body.PeerID) == "" {
		http.Error(w, "peer_id is required", http.StatusBadRequest)
		return
	}
	if body.Tier == "" {
		body.Tier = "read"
	}
	entry := fakeTrustEntry{
		PeerID:  body.PeerID,
		Alias:   body.Alias,
		AddedAt: time.Now().UTC().Format(time.RFC3339Nano),
		Tier:    body.Tier,
	}
	n.mu.Lock()
	n.trust[body.PeerID] = entry
	n.mu.Unlock()
	writeFakeJSON(w, http.StatusCreated, entry)
}

func (n *fakeNode) handleTrustList(w http.ResponseWriter) {
	n.mu.Lock()
	entries := make([]fakeTrustEntry, 0, len(n.trust))
	for _, entry := range n.trust {
		entries = append(entries, entry)
	}
	n.mu.Unlock()
	sort.Slice(entries, func(i, j int) bool { return entries[i].PeerID < entries[j].PeerID })
	writeFakeJSON(w, http.StatusOK, struct {
		Trusted []fakeTrustEntry `json:"trusted"`
	}{Trusted: entries})
}

func (n *fakeNode) handleDevices(w http.ResponseWriter) {
	blocked, needed := n.world.discoverySettings()
	n.mu.Lock()
	n.devicePolls++
	polls := n.devicePolls
	entries := make([]fakeTrustEntry, 0, len(n.trust))
	for _, entry := range n.trust {
		entries = append(entries, entry)
	}
	n.mu.Unlock()
	sort.Slice(entries, func(i, j int) bool { return entries[i].PeerID < entries[j].PeerID })
	devices := make([]fakeDevice, 0, len(entries))
	for _, entry := range entries {
		known := 0
		if n.staticPeerIDs[entry.PeerID] {
			known = 1
		} else if !blocked && polls >= needed {
			known = 1
		}
		devices = append(devices, fakeDevice{
			PeerID:         entry.PeerID,
			Alias:          entry.Alias,
			Tier:           entry.Tier,
			Online:         false,
			KnownAddresses: known,
		})
	}
	writeFakeJSON(w, http.StatusOK, struct {
		Devices []fakeDevice `json:"devices"`
	}{Devices: devices})
}

func (n *fakeNode) handleInvitation(w http.ResponseWriter) {
	code := n.world.createInvitation(n)
	writeFakeJSON(w, http.StatusOK, map[string]any{
		"invitation": code,
		"expires_at": time.Now().Add(5 * time.Minute).UTC().Format(time.RFC3339),
	})
}

func (n *fakeNode) handleRedeem(w http.ResponseWriter, r *http.Request) {
	raw := strings.TrimPrefix(r.URL.Path, "/v1/pairing/redeem-from/")
	expectedPeer, err := url.PathUnescape(raw)
	if err != nil || expectedPeer == "" {
		http.Error(w, "invalid expected peer id", http.StatusBadRequest)
		return
	}
	var body struct {
		Invitation string   `json:"invitation"`
		Addrs      []string `json:"addrs"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "invalid redeem request: "+err.Error(), http.StatusBadRequest)
		return
	}
	if n.world.consumePairingFailure() {
		http.Error(w, "simulated pairing failure", http.StatusInternalServerError)
		return
	}
	inv, ok := n.world.lookupInvitation(body.Invitation)
	if !ok || inv.issuer == nil || inv.issuer.peerID != expectedPeer {
		http.Error(w, "invalid invitation for expected peer", http.StatusBadRequest)
		return
	}
	if inv.issuer == n {
		http.Error(w, "cannot pair with self", http.StatusBadRequest)
		return
	}
	issuer := inv.issuer
	addrMatched := false
	for _, addr := range body.Addrs {
		if addr == issuer.p2pAddr {
			addrMatched = true
		}
	}
	if len(body.Addrs) == 0 || !addrMatched {
		http.Error(w, "direct addresses missing or mismatched", http.StatusBadRequest)
		return
	}
	n.addTrustEntry(issuer.peerID, issuer.deviceName, "read")
	issuer.addTrustEntry(n.peerID, n.deviceName, "read")
	writeFakeJSON(w, http.StatusOK, map[string]any{
		"peer_id":     issuer.peerID,
		"device_name": issuer.deviceName,
		"tier":        "read",
	})
}

func (n *fakeNode) handleShare(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Path       string `json:"path"`
		TTLSeconds int64  `json:"ttl_seconds"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "invalid share request: "+err.Error(), http.StatusBadRequest)
		return
	}
	if body.Path == "" {
		http.Error(w, "path is required", http.StatusBadRequest)
		return
	}
	info, err := os.Stat(body.Path)
	if err != nil || !info.Mode().IsRegular() {
		http.Error(w, "shared path is not a regular file", http.StatusBadRequest)
		return
	}
	if !pathWithinAny(body.Path, n.sharedDirs) {
		http.Error(w, "shared path is outside configured shared dirs", http.StatusForbidden)
		return
	}
	n.mu.Lock()
	n.shareSeq++
	code := fmt.Sprintf("share-%04d", n.shareSeq)
	share := &fakeShare{
		code:     code,
		owner:    n,
		path:     body.Path,
		fileName: filepath.Base(body.Path),
		fileSize: info.Size(),
	}
	n.shares[code] = share
	n.mu.Unlock()
	n.world.registerShare(share)
	writeFakeJSON(w, http.StatusCreated, transferRecord{
		ID:       code,
		Kind:     "share",
		Code:     code,
		FileName: filepath.Base(body.Path),
		FileSize: info.Size(),
		State:    "done",
	})
}

func (n *fakeNode) handleFetch(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Code   string `json:"code"`
		OutDir string `json:"out_dir"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "invalid fetch request: "+err.Error(), http.StatusBadRequest)
		return
	}
	if body.Code == "" || body.OutDir == "" {
		http.Error(w, "code and out_dir are required", http.StatusBadRequest)
		return
	}
	outInfo, err := os.Stat(body.OutDir)
	if err != nil || !outInfo.IsDir() {
		http.Error(w, "out_dir is not an existing directory", http.StatusBadRequest)
		return
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	share, ok := n.world.lookupShare(body.Code)
	if !ok {
		http.Error(w, "unknown share code", http.StatusNotFound)
		return
	}
	if rec, exists := n.transfers[body.Code]; exists {
		switch rec.State {
		case "running":
			http.Error(w, "fetch already in progress", http.StatusConflict)
			return
		case "done":
			writeFakeJSON(w, http.StatusOK, rec)
			return
		case "canceled":
			if n.retryClaimFailures > 0 {
				n.retryClaimFailures--
				http.Error(w, "fetch already in progress", http.StatusConflict)
				return
			}
			data, err := os.ReadFile(share.path)
			if err != nil {
				http.Error(w, "read shared fixture: "+err.Error(), http.StatusInternalServerError)
				return
			}
			finalPath := filepath.Join(body.OutDir, share.fileName)
			if err := os.WriteFile(finalPath, data, 0o644); err != nil {
				http.Error(w, "write final fixture: "+err.Error(), http.StatusInternalServerError)
				return
			}
			if partial, err := storage.PartialPath(body.OutDir, rec.Code, rec.FileName); err == nil {
				_ = os.Remove(partial)
			}
			_ = storage.ClearResume(body.OutDir, rec.Code)
			rec.State = "done"
			rec.Bytes = int64(len(data))
			rec.Total = share.fileSize
			rec.OutPath = finalPath
			rec.OutDir = body.OutDir
			rec.Error = ""
			n.transfers[body.Code] = rec
			writeFakeJSON(w, http.StatusOK, rec)
			return
		default:
			http.Error(w, "fetch already in progress", http.StatusConflict)
			return
		}
	}
	progress := share.fileSize / 2
	if progress <= 0 || progress >= share.fileSize {
		http.Error(w, "fixture is too small to interrupt mid-transfer", http.StatusInternalServerError)
		return
	}
	partialPath, err := storage.PartialPath(body.OutDir, share.code, share.fileName)
	if err != nil {
		http.Error(w, "derive partial path: "+err.Error(), http.StatusInternalServerError)
		return
	}
	if err := copyFilePrefix(share.path, partialPath, progress); err != nil {
		http.Error(w, "create partial fetch: "+err.Error(), http.StatusInternalServerError)
		return
	}
	rec := transferRecord{
		ID:       share.code,
		Kind:     "fetch",
		Code:     share.code,
		FileName: share.fileName,
		FileSize: share.fileSize,
		Bytes:    progress,
		Total:    share.fileSize,
		State:    "running",
		PeerID:   share.owner.peerID,
		OutDir:   body.OutDir,
	}
	n.transfers[share.code] = rec
	n.retryClaimFailures = 1
	writeFakeJSON(w, http.StatusOK, rec)
}

func (n *fakeNode) handleGetTransfer(w http.ResponseWriter, r *http.Request) {
	id, err := url.PathUnescape(strings.TrimPrefix(r.URL.Path, "/v1/transfers/"))
	if err != nil || id == "" {
		http.Error(w, "invalid transfer id", http.StatusBadRequest)
		return
	}
	n.mu.Lock()
	rec, ok := n.transfers[id]
	n.mu.Unlock()
	if !ok {
		http.Error(w, "transfer not found", http.StatusNotFound)
		return
	}
	writeFakeJSON(w, http.StatusOK, rec)
}

func (n *fakeNode) handleCancelTransfer(w http.ResponseWriter, r *http.Request) {
	id, err := url.PathUnescape(strings.TrimPrefix(r.URL.Path, "/v1/transfers/"))
	if err != nil || id == "" {
		http.Error(w, "invalid transfer id", http.StatusBadRequest)
		return
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	rec, ok := n.transfers[id]
	if !ok {
		http.Error(w, "transfer not found", http.StatusNotFound)
		return
	}
	if rec.State == "running" {
		if err := storage.SaveResume(rec.OutDir, storage.ResumeState{
			Code:     rec.Code,
			FileName: rec.FileName,
			FileSize: rec.FileSize,
			Offset:   rec.Bytes,
		}); err != nil {
			http.Error(w, "save resume checkpoint: "+err.Error(), http.StatusInternalServerError)
			return
		}
		rec.State = "canceled"
		n.transfers[id] = rec
	}
	w.WriteHeader(http.StatusNoContent)
}

func (n *fakeNode) handleRead(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/v1/peers/")
	idx := strings.LastIndex(rest, "/read")
	if idx < 0 {
		http.Error(w, "not a read route", http.StatusNotFound)
		return
	}
	peerID, err := url.PathUnescape(rest[:idx])
	if err != nil || peerID == "" {
		http.Error(w, "invalid peer id", http.StatusBadRequest)
		return
	}
	if _, ok := n.trustEntry(peerID); !ok {
		http.Error(w, "peer is not trusted", http.StatusForbidden)
		return
	}
	owner := n.world.lookupNode(peerID)
	if owner == nil {
		http.Error(w, "unknown peer", http.StatusNotFound)
		return
	}
	q := r.URL.Query()
	path := q.Get("path")
	if path == "" {
		http.Error(w, "path is required", http.StatusBadRequest)
		return
	}
	if !pathWithinAny(path, owner.sharedDirs) {
		http.Error(w, "path is outside the serving peer's shared dirs", http.StatusForbidden)
		return
	}
	data, err := os.ReadFile(path)
	if err != nil {
		http.Error(w, "read remote file: "+err.Error(), http.StatusNotFound)
		return
	}
	total := int64(len(data))
	offset := int64(0)
	if raw := q.Get("offset"); raw != "" {
		offset, err = strconv.ParseInt(raw, 10, 64)
		if err != nil || offset < 0 || offset > total {
			http.Error(w, "invalid offset", http.StatusBadRequest)
			return
		}
	}
	length := int64(0)
	if raw := q.Get("length"); raw != "" {
		length, err = strconv.ParseInt(raw, 10, 64)
		if err != nil || length < 0 {
			http.Error(w, "invalid length", http.StatusBadRequest)
			return
		}
	}
	if length == 0 {
		length = total - offset
	}
	if offset+length > total {
		length = total - offset
	}
	chunk := data[int(offset):int(offset+length)]
	chunkSum := sha256.Sum256(chunk)
	resp := map[string]any{
		"device":   owner.deviceName,
		"path":     path,
		"offset":   offset,
		"length":   int64(len(chunk)),
		"total":    total,
		"eof":      offset+int64(len(chunk)) == total,
		"encoding": "base64",
		"content":  base64.StdEncoding.EncodeToString(chunk),
		"sha256":   hex.EncodeToString(chunkSum[:]),
	}
	if raw := q.Get("want_file_sha256"); raw == "true" || raw == "1" || strings.EqualFold(raw, "yes") {
		whole := sha256.Sum256(data)
		resp["file_sha256"] = hex.EncodeToString(whole[:])
	}
	writeFakeJSON(w, http.StatusOK, resp)
}

func (n *fakeNode) resolvePeer(target string) *fakeNode {
	if target == "" {
		return nil
	}
	if node := n.world.lookupNode(target); node != nil {
		return node
	}
	n.mu.Lock()
	var peerID string
	for _, entry := range n.trust {
		if entry.Alias == target {
			peerID = entry.PeerID
			break
		}
	}
	n.mu.Unlock()
	if peerID == "" {
		return nil
	}
	return n.world.lookupNode(peerID)
}

func (n *fakeNode) handlePush(w http.ResponseWriter, r *http.Request) {
	var body struct {
		To         string `json:"to"`
		Path       string `json:"path"`
		RemotePath string `json:"remote_path"`
		Overwrite  bool   `json:"overwrite"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "invalid push request: "+err.Error(), http.StatusBadRequest)
		return
	}
	if body.To == "" || body.Path == "" {
		http.Error(w, "to and path are required", http.StatusBadRequest)
		return
	}
	target := n.resolvePeer(body.To)
	if target == nil || target == n {
		http.Error(w, "target peer not found", http.StatusNotFound)
		return
	}
	if _, ok := n.trustEntry(target.peerID); !ok {
		http.Error(w, "target peer is not trusted", http.StatusForbidden)
		return
	}
	targetEntry, ok := target.trustEntry(n.peerID)
	if !ok || targetEntry.Tier != "read-write" {
		http.Error(w, "target peer did not grant read-write trust", http.StatusForbidden)
		return
	}
	if !target.allowWrites {
		http.Error(w, "target peer has writes disabled", http.StatusForbidden)
		return
	}
	remote := body.RemotePath
	if remote == "" {
		if len(target.writableDirs) == 0 {
			http.Error(w, "target peer has no writable dirs", http.StatusBadRequest)
			return
		}
		remote = filepath.Join(target.writableDirs[0], filepath.Base(filepath.Clean(body.Path)))
	}
	if !pathWithinAny(remote, target.writableDirs) {
		http.Error(w, "remote path is outside target writable dirs", http.StatusForbidden)
		return
	}
	if _, err := os.Lstat(remote); err == nil {
		if !body.Overwrite {
			http.Error(w, "remote destination already exists", http.StatusConflict)
			return
		}
		if err := os.RemoveAll(remote); err != nil {
			http.Error(w, "clear existing remote destination: "+err.Error(), http.StatusInternalServerError)
			return
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		http.Error(w, "inspect remote destination: "+err.Error(), http.StatusInternalServerError)
		return
	}
	entries, digest, bytes, err := inspectTree(body.Path)
	if err != nil {
		http.Error(w, "inspect source directory: "+err.Error(), http.StatusBadRequest)
		return
	}
	if err := copyTree(body.Path, remote); err != nil {
		http.Error(w, "copy directory tree: "+err.Error(), http.StatusInternalServerError)
		return
	}
	writeFakeJSON(w, http.StatusOK, map[string]any{
		"device":       target.deviceName,
		"remote_path":  remote,
		"bytes":        bytes,
		"sha256":       digest,
		"local_sha256": digest,
		"entries":      entries,
		"truncated":    false,
	})
}

func pathWithinAny(child string, roots []string) bool {
	for _, root := range roots {
		if root != "" && pathWithinRoot(child, root) {
			return true
		}
	}
	return false
}

func copyFilePrefix(src, dst string, n int64) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.CopyN(out, in, n); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

func inspectTree(root string) ([]fakePushEntry, string, int64, error) {
	info, err := os.Stat(root)
	if err != nil {
		return nil, "", 0, err
	}
	if !info.IsDir() {
		return nil, "", 0, fmt.Errorf("%s is not a directory", root)
	}
	type item struct {
		rel  string
		full string
	}
	var items []item
	err = filepath.WalkDir(root, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if path == root {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			return nil
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("non-regular entry %s", rel)
		}
		items = append(items, item{rel: rel, full: path})
		return nil
	})
	if err != nil {
		return nil, "", 0, err
	}
	sort.Slice(items, func(i, j int) bool { return items[i].rel < items[j].rel })
	h := sha256.New()
	entries := make([]fakePushEntry, 0, len(items))
	var total int64
	for _, item := range items {
		data, err := os.ReadFile(item.full)
		if err != nil {
			return nil, "", 0, err
		}
		_, _ = h.Write([]byte(item.rel))
		_, _ = h.Write([]byte{0})
		var sizeBuf [8]byte
		binary.LittleEndian.PutUint64(sizeBuf[:], uint64(len(data)))
		_, _ = h.Write(sizeBuf[:])
		_, _ = h.Write(data)
		entries = append(entries, fakePushEntry{Name: item.rel, Size: int64(len(data))})
		total += int64(len(data))
	}
	return entries, hex.EncodeToString(h.Sum(nil)), total, nil
}

func copyTree(srcRoot, dstRoot string) error {
	if err := os.MkdirAll(dstRoot, 0o755); err != nil {
		return err
	}
	return filepath.WalkDir(srcRoot, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(srcRoot, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		dst := filepath.Join(dstRoot, rel)
		if d.IsDir() {
			return os.MkdirAll(dst, 0o755)
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("non-regular entry %s", rel)
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(dst, data, 0o644)
	})
}

type scriptedSampler struct {
	mu        sync.Mutex
	pids      []int
	calls     int
	cpuStep   time.Duration
	rssBase   uint64
	rssStep   uint64
	failAfter int
}

func (s *scriptedSampler) Sample(pid int) (ResourceSample, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pids = append(s.pids, pid)
	if s.failAfter > 0 && s.calls >= s.failAfter {
		return ResourceSample{}, errors.New("simulated sampler failure")
	}
	call := s.calls
	s.calls++
	cpu := time.Duration(call) * s.cpuStep
	rss := s.rssBase
	if call > 0 {
		rss += s.rssStep * uint64(call)
	}
	return ResourceSample{CPUTime: cpu, RSSBytes: rss}, nil
}

func newTestConfig(l *fakeLauncher, scenarios ...string) Config {
	return Config{
		LanternBinary:    "fake-lantern",
		Scenarios:        scenarios,
		SmallBytes:       32 << 10,
		LargeBytes:       64 << 10,
		DirectoryBytes:   16 << 10,
		DirectoryFiles:   4,
		ConcurrentFiles:  2,
		ConcurrentBytes:  16 << 10,
		InterruptBytes:   64 << 10,
		IdleWindow:       20 * time.Millisecond,
		ScenarioTimeout:  5 * time.Second,
		DiscoveryTimeout: 2 * time.Second,
		PairingTimeout:   2 * time.Second,
		StartupTimeout:   2 * time.Second,
		PollInterval:     5 * time.Millisecond,
		Seed:             42,
	}
}

func requirePassReport(t *testing.T, report *Report) {
	t.Helper()
	if report == nil {
		t.Fatal("report is nil")
	}
	if report.Status != StatusPass {
		t.Fatalf("report status = %q, want pass; failures=%+v", report.Status, report.Failures)
	}
	if report.Summary.Failed != 0 || len(report.Failures) != 0 {
		t.Fatalf("report has failures: summary=%+v failures=%+v", report.Summary, report.Failures)
	}
}

func scenarioByName(t *testing.T, report *Report, name string) ScenarioResult {
	t.Helper()
	for _, s := range report.Scenarios {
		if s.Name == name {
			return s
		}
	}
	t.Fatalf("scenario %q missing from report (%d scenarios)", name, len(report.Scenarios))
	return ScenarioResult{}
}
