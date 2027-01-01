// Package lanternclient is the single Go client for lanternd's localhost
// v1 API (api/openapi.yaml). The CLI daemon path and the MCP shim both sit
// on it; no transfer logic lives here, so it cannot drift from the daemon.
package lanternclient

import (
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/shx-dow/lantern-go/internal/paths"
)

// DefaultURL is the default lanternd listen address.
const DefaultURL = "http://127.0.0.1:43782"

// Record mirrors the daemon transfer record. ID always equals the share code.
type Record struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	Code     string `json:"code"`
	FileName string `json:"file_name"`
	FileSize int64  `json:"file_size"`
	Bytes    int64  `json:"bytes"`
	Total    int64  `json:"total"`
	State    string `json:"state"`
	Error    string `json:"error"`
	PeerID   string `json:"peer_id"`
	// OutDir is the resolved destination of a fetch. Empty for shares and for
	// daemons that predate the field.
	OutDir string `json:"out_dir,omitempty"`
	// OutPath is the path of the file written by a successful fetch.
	OutPath string `json:"out_path,omitempty"`
}

// Status mirrors GET /v1/status. P2PPort is 0 when the daemon was started
// without a fixed --p2p-port, meaning its listen port changes every restart.
type Status struct {
	PeerID     string   `json:"peer_id"`
	DeviceName string   `json:"device_name"`
	Addrs      []string `json:"addrs"`
	LANOnly    bool     `json:"lan_only"`
	P2PPort    int      `json:"p2p_port"`
	// HTTPAddr is the address the API is actually listening on. With
	// --addr host:0 it carries the port the kernel chose.
	HTTPAddr string `json:"http_addr"`
	// StateDir is the resolved --data-dir: where the token and pairings live.
	StateDir string `json:"state_dir"`
	// SharedDirs is what paired devices may read, as the daemon resolved it.
	// Nil from a daemon older than the field, which is why doctor skips its
	// root check rather than reporting every device as sharing nothing.
	SharedDirs []string `json:"shared_dirs"`
}

// PeerInfo mirrors one connected peer.
type PeerInfo struct {
	ID        string   `json:"id"`
	Addrs     []string `json:"addrs"`
	Connected bool     `json:"connected"`
	// ObservedPaths lists live connections by kind, independent of stream selection.
	ObservedPaths []string `json:"observed_paths,omitempty"`
}

// TrustEntry is one paired device and what it is allowed to do. Tier is the
// standing capability the pairing confers; WritableRoots, when set, confines
// this device to a subset of the daemon's writable dirs.
type TrustEntry struct {
	PeerID        string   `json:"peer_id"`
	Alias         string   `json:"alias"`
	AddedAt       string   `json:"added_at"`
	Tier          string   `json:"tier"`
	WritableRoots []string `json:"writable_roots"`
}

// Device is one paired device with the details an agent needs to decide
// whether to reach for it. Online is point-in-time: a live connection,
// not a promise that the next dial succeeds.
//
// Reachable is only present when the listing was probed (?probe=1). Probing
// dials each peer, which is deliberately opt-in: Lantern does not connect to
// devices just to announce itself.
type Device struct {
	PeerID         string   `json:"peer_id"`
	Alias          string   `json:"alias"`
	Tier           string   `json:"tier"`
	WritableRoots  []string `json:"writable_roots"`
	AddedAt        string   `json:"added_at"`
	Online         bool     `json:"online"`
	KnownAddresses int      `json:"known_addresses"`
	// ObservedPaths lists live connections by kind, independent of stream selection.
	ObservedPaths []string `json:"observed_paths,omitempty"`
	Reachable     *bool    `json:"reachable,omitempty"`
	Error         string   `json:"error,omitempty"`
}

// APIError is a non-2xx response from the daemon. It carries the status code
// so callers can tell "wrong token" (401) from "refused or unreachable"
// (502), which are different problems with different fixes.
type APIError struct {
	Code    int
	Path    string
	Message string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("daemon: %s (status %d)", e.Message, e.Code)
}

// IsUnavailable reports whether err says the requested listing does not exist
// on this daemon: a route an older daemon does not serve (404), or a feature
// it was not started with (503, for example /v1/devices without a trust
// store). A caller that already has something to show can treat that as an
// empty listing; every other error is real.
func IsUnavailable(err error) bool {
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		return false
	}
	return apiErr.Code == http.StatusNotFound || apiErr.Code == http.StatusServiceUnavailable
}

// FileEntry is one local or remote file listing entry.
type FileEntry struct {
	NameB64 string `json:"name_b64,omitempty"`
	Name    string `json:"name"`
	Size    int64  `json:"size"`
	ModTime string `json:"mod_time"`
	IsDir   bool   `json:"is_dir"`
}

// Client talks to one lanternd over localhost HTTP.
type Client struct {
	base  string
	token string
	api   *http.Client
	// transfer carries calls whose duration is bounded by how fast bytes move,
	// not by a wall clock: the event stream, range reads, and pushes. The
	// transport already bounds silence (fsiOTimeout in internal/p2p and the
	// daemon's idle reads), so a whole-request deadline here would kill a
	// transfer that is still making progress. A slow link would fail at the
	// deadline and the retry would start over.
	transfer *http.Client
	// pair is api with a deadline wide enough for a redeem's discovery and
	// dial. Only PairRedeem uses it.
	pair *http.Client
}

// DefaultTimeout bounds ordinary API calls, including device probes.
const DefaultTimeout = 30 * time.Second

// ProbeTimeout is retained for compatibility. Devices uses DefaultTimeout.
const ProbeTimeout = 12 * time.Second

// pairTimeout bounds a redeem on the caller's side. The daemon discovers the
// other device and then dials it, and the dial alone has a 30 second budget
// (fsiOTimeout in internal/p2p), so a DefaultTimeout deadline can fire while
// the daemon is still inside its own budget. The caller then reports a timeout
// for a redeem that was still running, and a retry arrives with the invitation
// already spent.
const pairTimeout = 2 * time.Minute

// New builds a client for base with token.
func New(base, token string) *Client {
	return &Client{
		base:     strings.TrimSuffix(base, "/"),
		token:    token,
		api:      &http.Client{Timeout: DefaultTimeout},
		transfer: &http.Client{Timeout: 0},
		pair:     &http.Client{Timeout: pairTimeout},
	}
}

// NewFromEnv builds a client from LANTERND_URL and LANTERN_DAEMON_TOKEN
// (or LANTERND_TOKEN), falling back to DefaultURL and, when the URL is
// loopback, to the daemon's persisted token file.
//
// It always returns a usable client. A token file named by the environment
// that cannot be read leaves the client without a token, which surfaces as the
// daemon's 401; a caller that can report the file error at startup should use
// NewFromEnvChecked instead. This wrapper must never return nil: its callers
// have no error to inspect and would panic on the first method call.
func NewFromEnv() *Client {
	base := envBase()
	token, err := ResolveToken(base, envToken(), "")
	if err != nil {
		token = ""
	}
	return New(base, token)
}

// NewFromEnvChecked is NewFromEnv but preserves a token-file error, so a
// long-lived process can refuse to start with no credential rather than
// reporting the daemon's 401 much later.
func NewFromEnvChecked() (*Client, error) {
	base := envBase()
	token, err := ResolveToken(base, envToken(), "")
	if err != nil {
		return nil, err
	}
	return New(base, token), nil
}

func envBase() string {
	return strings.TrimSuffix(cmp.Or(os.Getenv("LANTERND_URL"), DefaultURL), "/")
}

func envToken() string {
	return cmp.Or(os.Getenv("LANTERN_DAEMON_TOKEN"), os.Getenv("LANTERND_TOKEN"))
}

// BaseURL reports the daemon address this client talks to.
func (c *Client) BaseURL() string { return c.base }

// TokenFile is the name the daemon persists its bearer token under.
const TokenFile = ".lanternd-token"

// TokenFileEnv names an environment variable that overrides where the client
// looks for the token file. It exists for a daemon started with a custom
// --data-dir, whose token is not in the default per-user directory.
const TokenFileEnv = "LANTERN_DAEMON_TOKEN_FILE"

// TokenPath is where the daemon persists its bearer token in the default
// per-user data dir, so a tool can name the exact file an operator should
// read rather than describing it. A daemon started with --data-dir keeps its
// token there instead.
func TokenPath() string {
	return filepath.Join(paths.Data(), TokenFile)
}

// ResolveToken returns the bearer token to send to base.
//
// Precedence is explicit (a flag, or the token environment variables), then a
// token file. The file is only read when base is loopback: a token written for
// a daemon on this machine is not a credential to send to some other host.
// A file named explicitly (tokenFile, or TokenFileEnv) is honored only for a
// loopback URL too, and an unreadable one is an error -- silently ignoring a
// path the caller typed would hide a typo.
//
// A missing default file is not an error. The client then has no token and
// the daemon's 401 is the place that explains it.
func ResolveToken(base, explicit, tokenFile string) (string, error) {
	if tok := strings.TrimSpace(explicit); tok != "" {
		return tok, nil
	}

	namedFile := strings.TrimSpace(tokenFile)
	if namedFile == "" {
		namedFile = strings.TrimSpace(os.Getenv(TokenFileEnv))
	}
	path := namedFile
	if path == "" {
		path = TokenPath()
	}

	if !IsLoopbackURL(base) {
		if namedFile != "" {
			return "", fmt.Errorf("refusing to read token file %s for non-loopback daemon URL %s", path, base)
		}
		return "", nil
	}

	tok, err := readTokenFile(path)
	if err != nil {
		if namedFile != "" {
			return "", err
		}
		return "", nil
	}
	return tok, nil
}

// IsLoopbackURL reports whether base names this machine. Only loopback URLs
// are allowed to pick up the local token file.
func IsLoopbackURL(base string) bool {
	s := strings.TrimSpace(base)
	if s == "" {
		return false
	}
	// Accept the bare host:port spelling the CLI normalizes before this is
	// called, so a caller cannot accidentally classify it as remote.
	if !strings.Contains(s, "://") {
		s = "http://" + s
	}
	u, err := url.Parse(s)
	if err != nil || u.Hostname() == "" {
		return false
	}
	host := u.Hostname()
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func readTokenFile(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read daemon token file: %w", err)
	}
	tok := strings.TrimSpace(string(data))
	if tok == "" {
		return "", fmt.Errorf("daemon token file %s is empty", path)
	}
	return tok, nil
}

// InsecureTokenEnv lets an operator knowingly send the daemon token over
// cleartext to a remote host, for example through a tunnel they trust. Unset,
// a remote http URL with a token is refused rather than sending the secret in
// the clear.
const InsecureTokenEnv = "LANTERN_ALLOW_INSECURE_TOKEN"

// checkAuthTransport reports why this client must not send its token to base.
//
// A loopback URL never crosses a network, and https protects the header, so
// only a remote cleartext URL is a problem. The token is not sent at all when
// there is none, which is the case for a remote daemon that runs without
// authentication.
func (c *Client) checkAuthTransport() error {
	if c.token == "" || IsLoopbackURL(c.base) {
		return nil
	}
	if strings.HasPrefix(strings.ToLower(c.base), "https://") {
		return nil
	}
	if os.Getenv(InsecureTokenEnv) == "1" {
		return nil
	}
	return fmt.Errorf("refusing to send the daemon token to %s over plaintext http: the token would cross the network readable; use an https URL, a loopback address, or set %s=1 when a tunnel already protects it", c.base, InsecureTokenEnv)
}

func (c *Client) setAuth(req *http.Request) {
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
}

func apiError(path string, resp *http.Response) error {
	var m map[string]string
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4*1024))
	msg := resp.Status
	if err := json.Unmarshal(body, &m); err == nil && m["error"] != "" {
		msg = m["error"]
	} else if trimmed := strings.TrimSpace(string(body)); trimmed != "" {
		msg = trimmed
	}
	return &APIError{Code: resp.StatusCode, Path: path, Message: msg}
}

func (c *Client) roundTrip(method, path string, body any, out any, ok ...int) error {
	return c.roundTripWith(context.Background(), c.api, method, path, body, out, ok...)
}

func (c *Client) roundTripWith(ctx context.Context, hc *http.Client, method, path string, body any, out any, ok ...int) error {
	if err := c.checkAuthTransport(); err != nil {
		return err
	}
	var rdr io.Reader
	if body != nil {
		var buf bytes.Buffer
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			return err
		}
		rdr = &buf
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, rdr)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	c.setAuth(req)
	resp, err := hc.Do(req)
	if err != nil {
		return fmt.Errorf("daemon %s: %w (is lanternd running at %s?)", path, err, c.base)
	}
	defer resp.Body.Close()
	good := map[int]bool{http.StatusOK: true, http.StatusCreated: true, http.StatusNoContent: true}
	if len(ok) > 0 {
		good = map[int]bool{}
		for _, s := range ok {
			good[s] = true
		}
	}
	if !good[resp.StatusCode] {
		return apiError(path, resp)
	}
	if out != nil && resp.StatusCode != http.StatusNoContent {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	return nil
}

// DoTransferContext passes through a read or push response without imposing
// the control API timeout or discarding daemon-specific response fields.
func (c *Client) DoTransferContext(ctx context.Context, method, path string, body any) (any, error) {
	var v any
	if err := c.roundTripWith(ctx, c.transfer, method, path, body, &v); err != nil {
		return nil, err
	}
	return v, nil
}

// Do performs a raw JSON call and returns the decoded payload. It exists
// for pass-through shims (MCP); prefer the typed methods.
func (c *Client) Do(method, path string, body any) (any, error) {
	var v any
	if err := c.roundTrip(method, path, body, &v); err != nil {
		return nil, err
	}
	return v, nil
}

// OpenEventsStream opens GET /v1/events (SSE) for ctx. The caller owns the
// body and must close it.
func (c *Client) OpenEventsStream(ctx context.Context) (*http.Response, error) {
	if err := c.checkAuthTransport(); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/v1/events", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "text/event-stream")
	c.setAuth(req)
	resp, err := c.transfer.Do(req)
	if err != nil {
		return nil, fmt.Errorf("daemon /v1/events: %w (is lanternd running at %s?)", err, c.base)
	}
	if resp.StatusCode != http.StatusOK {
		defer resp.Body.Close()
		return nil, apiError("/v1/events", resp)
	}
	return resp, nil
}

// Share advertises path with an optional TTL in seconds (0 = daemon default).
func (c *Client) Share(path string, ttlSeconds int64) (Record, error) {
	var rec Record
	body := map[string]any{"path": path}
	if ttlSeconds != 0 {
		body["ttl_seconds"] = ttlSeconds
	}
	err := c.roundTrip(http.MethodPost, "/v1/shares", body, &rec, http.StatusCreated)
	return rec, err
}

// Fetch starts pulling code into outDir.
func (c *Client) Fetch(code, outDir string) (Record, error) {
	var rec Record
	err := c.roundTrip(http.MethodPost, "/v1/fetches", map[string]any{"code": code, "out_dir": outDir}, &rec, http.StatusCreated)
	return rec, err
}

// Get returns one transfer snapshot.
func (c *Client) Get(id string) (Record, error) {
	var rec Record
	err := c.roundTrip(http.MethodGet, "/v1/transfers/"+id, nil, &rec)
	return rec, err
}

// Cancel revokes a share or cancels a transfer (no-op when terminal).
func (c *Client) Cancel(id string) error {
	return c.roundTrip(http.MethodDelete, "/v1/transfers/"+id, nil, nil, http.StatusNoContent, http.StatusOK)
}

// Transfers lists live transfers, optionally filtered by kind.
func (c *Client) Transfers(kind string) ([]Record, error) {
	path := "/v1/transfers"
	if kind != "" {
		path += "?kind=" + kind
	}
	var out struct {
		Transfers []Record `json:"transfers"`
	}
	err := c.roundTrip(http.MethodGet, path, nil, &out)
	return out.Transfers, err
}

// Shares lists live shares.
func (c *Client) Shares() ([]Record, error) {
	var out struct {
		Shares []Record `json:"shares"`
	}
	err := c.roundTrip(http.MethodGet, "/v1/shares", nil, &out)
	return out.Shares, err
}

// History returns recent terminal transfers.
func (c *Client) History() ([]Record, error) {
	var out struct {
		History []Record `json:"history"`
	}
	err := c.roundTrip(http.MethodGet, "/v1/history", nil, &out)
	return out.History, err
}

// Status returns daemon and node status.
func (c *Client) Status() (Status, error) {
	return c.StatusContext(context.Background())
}

// StatusContext returns daemon status within the caller's deadline.
func (c *Client) StatusContext(ctx context.Context) (Status, error) {
	var st Status
	err := c.roundTripWith(ctx, c.api, http.MethodGet, "/v1/status", nil, &st)
	return st, err
}

// Peers lists connected peers.
func (c *Client) Peers() ([]PeerInfo, error) {
	var out struct {
		Peers []PeerInfo `json:"peers"`
	}
	if out.Peers == nil {
		out.Peers = []PeerInfo{}
	}
	err := c.roundTrip(http.MethodGet, "/v1/peers", nil, &out)
	if out.Peers == nil {
		out.Peers = []PeerInfo{}
	}
	return out.Peers, err
}

// Discover returns self status plus connected peers.
func (c *Client) Discover() (Status, []PeerInfo, error) {
	st, err := c.Status()
	if err != nil {
		return st, nil, err
	}
	peers, err := c.Peers()
	return st, peers, err
}

// TrustList returns paired devices.
func (c *Client) TrustList() ([]TrustEntry, error) {
	var out struct {
		Trusted []TrustEntry `json:"trusted"`
	}
	err := c.roundTrip(http.MethodGet, "/v1/trust", nil, &out)
	return out.Trusted, err
}

// TrustAdd pairs peerID with an optional alias, at the default tier.
func (c *Client) TrustAdd(peerID, alias string) (TrustEntry, error) {
	var e TrustEntry
	err := c.roundTrip(http.MethodPost, "/v1/trust", map[string]any{"peer_id": peerID, "alias": alias}, &e, http.StatusCreated)
	return e, err
}

// TrustAddSpec pairs a device with the full policy: a tier, and optionally the
// subset of the daemon's writable dirs it may use. Empty tier and roots mean
// the daemon's defaults, which are read-only and this device's whole writable
// set respectively.
func (c *Client) TrustAddSpec(body map[string]any) (TrustEntry, error) {
	var e TrustEntry
	err := c.roundTrip(http.MethodPost, "/v1/trust", body, &e, http.StatusCreated)
	return e, err
}

// TrustSetTier changes one paired device's tier without re-adding it, so the
// alias and cached addresses survive.
func (c *Client) TrustSetTier(peerID, tier string) (TrustEntry, error) {
	var e TrustEntry
	err := c.roundTrip(http.MethodPatch, "/v1/trust/"+url.PathEscape(peerID),
		map[string]any{"tier": tier}, &e)
	return e, err
}

// TrustSetRoots confines one paired device to a subset of the daemon's
// writable dirs. An empty list clears the restriction.
func (c *Client) TrustSetRoots(peerID string, roots []string) (TrustEntry, error) {
	var e TrustEntry
	if roots == nil {
		roots = []string{}
	}
	err := c.roundTrip(http.MethodPatch, "/v1/trust/"+url.PathEscape(peerID),
		map[string]any{"writable_roots": roots}, &e)
	return e, err
}

// TrustRemove unpairs peerID.
func (c *Client) TrustRemove(peerID string) error {
	return c.roundTrip(http.MethodDelete, "/v1/trust/"+peerID, nil, nil, http.StatusNoContent, http.StatusOK)
}

// PairInvitation is a single-use invitation and the moment it stops working.
type PairInvitation struct {
	Invitation string `json:"invitation"`
	ExpiresAt  string `json:"expires_at"`
}

// PairResult says who a redeemed invitation paired with this device.
type PairResult struct {
	PeerID     string `json:"peer_id"`
	DeviceName string `json:"device_name"`
	Tier       string `json:"tier"`
}

// PairInvite mints a pairing invitation valid for ttlSeconds. Zero means the
// daemon's default, which is ten minutes.
func (c *Client) PairInvite(ttlSeconds int64) (PairInvitation, error) {
	var inv PairInvitation
	body := map[string]any{}
	if ttlSeconds > 0 {
		body["ttl_seconds"] = ttlSeconds
	}
	err := c.roundTrip(http.MethodPost, "/v1/pairing/invitations", body, &inv, http.StatusCreated)
	return inv, err
}

// PairRedeem redeems an invitation, pairing both devices at read. It waits
// under pairTimeout, not DefaultTimeout: see the constant for why.
func (c *Client) PairRedeem(invitation string) (PairResult, error) {
	var res PairResult
	err := c.roundTripWith(context.Background(), c.pair, http.MethodPost, "/v1/pairing/redeem", map[string]any{"invitation": invitation}, &res)
	return res, err
}

// PairRedeemFrom redeems only with the expected peer. Using a distinct route
// makes older daemons refuse the request rather than ignore the peer ID.
func (c *Client) PairRedeemFrom(ctx context.Context, invitation, peerID string) (PairResult, error) {
	return c.PairRedeemFromAddresses(ctx, invitation, peerID, nil)
}

// PairRedeemFromAddresses tries addresses supplied by a trusted channel before
// discovery. The daemon verifies the peer ID before sending the invitation.
func (c *Client) PairRedeemFromAddresses(ctx context.Context, invitation, peerID string, addrs []string) (PairResult, error) {
	if strings.TrimSpace(peerID) == "" {
		return PairResult{}, errors.New("expected peer ID is required")
	}
	var res PairResult
	path := "/v1/pairing/redeem-from/" + url.PathEscape(peerID)
	body := struct {
		Invitation string   `json:"invitation"`
		Addrs      []string `json:"addrs,omitempty"`
	}{Invitation: invitation, Addrs: addrs}
	err := c.roundTripWith(ctx, c.pair, http.MethodPost, path, body, &res)
	return res, err
}

// Files lists local shared-dir files.
func (c *Client) Files(dir string) ([]FileEntry, error) {
	path := "/v1/files"
	if dir != "" {
		path += "?dir=" + url.QueryEscape(dir)
	}
	var out struct {
		Files []FileEntry `json:"files"`
	}
	err := c.roundTrip(http.MethodGet, path, nil, &out)
	return out.Files, err
}

// Devices lists paired devices. probe asks the daemon to dial each one and
// report reachability, which is slower and opens connections that Lantern
// otherwise defers, so it is opt-in.
func (c *Client) Devices(probe bool) ([]Device, error) {
	return c.DevicesContext(context.Background(), probe)
}

// DevicesContext is Devices with cancellation for the HTTP request.
func (c *Client) DevicesContext(ctx context.Context, probe bool) ([]Device, error) {
	path := "/v1/devices"
	if probe {
		path += "?probe=1"
	}
	var out struct {
		Devices []Device `json:"devices"`
	}
	err := c.roundTripWith(ctx, c.api, http.MethodGet, path, nil, &out)
	if out.Devices == nil {
		out.Devices = []Device{}
	}
	return out.Devices, err
}

// RemoteFiles lists files on a connected peer.
func (c *Client) RemoteFiles(peerID, dir string) ([]FileEntry, error) {
	return c.RemoteFilesContext(context.Background(), peerID, dir)
}

// RemoteFilesContext is RemoteFiles with cancellation for the HTTP request.
func (c *Client) RemoteFilesContext(ctx context.Context, peerID, dir string) ([]FileEntry, error) {
	path := "/v1/peers/" + url.PathEscape(peerID) + "/files"
	if dir != "" {
		path += "?dir=" + url.QueryEscape(dir)
	}
	var out struct {
		Files []FileEntry `json:"files"`
	}
	err := c.roundTripWith(ctx, c.api, http.MethodGet, path, nil, &out)
	return out.Files, err
}

// PushResult reports what a receiving device stored. A file push sets Entry;
// a directory push sets Entries, because the receiver expands an archive into
// a tree rather than storing one file.
type PushResult struct {
	Device      string      `json:"device"`
	RemotePath  string      `json:"remote_path"`
	Bytes       int64       `json:"bytes"`
	SHA256      string      `json:"sha256"`
	LocalSHA256 string      `json:"local_sha256"`
	Entry       *FileEntry  `json:"entry,omitempty"`
	Entries     []FileEntry `json:"entries,omitempty"`
	Truncated   bool        `json:"truncated,omitempty"`
}

// Push sends a local file or directory to another device. to is a paired
// alias or peer ID, path is the local source, and remotePath is where the
// receiver stores it; an empty remotePath asks the daemon to use the source's
// base name. A directory is archived and expanded on the receiver, replacing
// any tree already there, so overwrite is required for an existing tree.
//
// Push uses the transfer client: the daemon archives, dials and sends before
// answering, and on a slow link that outlasts a normal API call without ever
// going idle.
func (c *Client) Push(to, path, remotePath string, overwrite bool) (PushResult, error) {
	return c.PushContext(context.Background(), to, path, remotePath, overwrite)
}

// PushContext is Push with cancellation for the HTTP request and response.
func (c *Client) PushContext(ctx context.Context, to, path, remotePath string, overwrite bool) (PushResult, error) {
	body := map[string]any{"to": to, "path": path}
	if remotePath != "" {
		body["remote_path"] = remotePath
	}
	if overwrite {
		body["overwrite"] = true
	}
	var out PushResult
	err := c.roundTripWith(ctx, c.transfer, http.MethodPost, "/v1/pushes", body, &out)
	return out, err
}

// StatContext returns metadata without downloading file contents.
func (c *Client) StatContext(ctx context.Context, peer, path string) (FileEntry, error) {
	var out struct {
		Entry *FileEntry `json:"entry"`
	}
	route := "/v1/peers/" + url.PathEscape(peer) + "/stat?path=" + url.QueryEscape(path)
	if err := c.roundTripWith(ctx, c.api, http.MethodGet, route, nil, &out); err != nil {
		return FileEntry{}, err
	}
	if out.Entry == nil {
		return FileEntry{}, fmt.Errorf("missing file metadata")
	}
	return *out.Entry, nil
}

// ReadChunk is one byte range of a file on a paired device, as the daemon
// serves it. Data is decoded from Content per Encoding. SHA256 is the serving
// device's digest of exactly those bytes; a caller that writes them somewhere
// must verify it first.
type ReadChunk struct {
	Device     string     `json:"device"`
	Path       string     `json:"path"`
	Offset     int64      `json:"offset"`
	Length     int64      `json:"length"`
	Total      int64      `json:"total"`
	EOF        bool       `json:"eof"`
	Encoding   string     `json:"encoding"`
	Content    string     `json:"content"`
	SHA256     string     `json:"sha256"`
	FileSHA256 string     `json:"file_sha256,omitempty"`
	Entry      *FileEntry `json:"entry,omitempty"`
	Warning    string     `json:"warning,omitempty"`

	// Data is Content decoded: raw bytes, whatever the encoding was.
	Data []byte `json:"-"`
}

// Read pulls offset..offset+length from path on a paired device. A zero length
// asks for the daemon's default, and both zero means the start of the file.
// peer is a paired alias or a peer ID.
func (c *Client) Read(peer, path string, offset, length int64) (ReadChunk, error) {
	return c.ReadContext(context.Background(), peer, path, offset, length)
}

// ReadContext is Read with cancellation for the HTTP request and response.
//
// It uses the transfer client, so a range that keeps arriving is not cut off
// by the API wall clock. The serving device already bounds silence, not the
// total time, and this is the client half of that rule: an 8 MiB range on a
// link slower than about 270 KB/s outlived DefaultTimeout and every chunk
// failed, so a slow-but-working transfer could never finish.
func (c *Client) ReadContext(ctx context.Context, peer, path string, offset, length int64) (ReadChunk, error) {
	return c.readContext(ctx, peer, path, offset, length, false)
}

// ReadDownloadContext requests the whole-file digest when starting a download.
func (c *Client) ReadDownloadContext(ctx context.Context, peer, path string, offset, length int64) (ReadChunk, error) {
	return c.readContext(ctx, peer, path, offset, length, offset == 0)
}
func (c *Client) readContext(ctx context.Context, peer, path string, offset, length int64, want bool) (ReadChunk, error) {
	q := url.Values{}
	if want {
		q.Set("want_file_sha256", "true")
	}
	q.Set("path", path)
	q.Set("offset", strconv.FormatInt(offset, 10))
	if length != 0 {
		q.Set("length", strconv.FormatInt(length, 10))
	}
	var chunk ReadChunk
	err := c.roundTripWith(ctx, c.transfer, http.MethodGet,
		"/v1/peers/"+url.PathEscape(peer)+"/read?"+q.Encode(), nil, &chunk)
	if err != nil {
		return ReadChunk{}, err
	}
	return decodeReadChunk(chunk, path, peer)
}

func decodeReadChunk(chunk ReadChunk, path, peer string) (ReadChunk, error) {
	switch chunk.Encoding {
	case "", "utf-8":
		chunk.Data = []byte(chunk.Content)
	case "base64":
		data, err := base64.StdEncoding.DecodeString(chunk.Content)
		if err != nil {
			return ReadChunk{}, fmt.Errorf("decode %s from %s: %w", path, peer, err)
		}
		chunk.Data = data
	default:
		return ReadChunk{}, fmt.Errorf("daemon sent unknown content encoding %q", chunk.Encoding)
	}
	if int64(len(chunk.Data)) != chunk.Length {
		return ReadChunk{}, fmt.Errorf("daemon sent %d bytes but reported %d", len(chunk.Data), chunk.Length)
	}
	return chunk, nil
}
