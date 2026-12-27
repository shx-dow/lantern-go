package bench

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// apiClient is a small context-bound client for the daemon's local v1 API.
// Every method takes a context so a scenario deadline bounds each request;
// no call silently falls back to an unbounded background context.
type apiClient struct {
	base  string
	token string
	http  *http.Client
}

func newAPI(base, token string) *apiClient {
	return &apiClient{
		base:  strings.TrimRight(base, "/"),
		token: token,
		http:  &http.Client{},
	}
}

type APIError struct {
	Method string
	Path   string
	Code   int
	Body   string
}

func (e *APIError) Error() string {
	body := strings.TrimSpace(e.Body)
	if len(body) > 300 {
		body = body[:300] + "..."
	}
	if body == "" {
		body = http.StatusText(e.Code)
	}
	return fmt.Sprintf("daemon %s %s: status %d: %s", e.Method, e.Path, e.Code, body)
}

func (c *apiClient) do(ctx context.Context, method, path string, body any, out any) error {
	var rdr io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("encode request for %s: %w", path, err)
		}
		rdr = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, rdr)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("daemon %s %s: %w", method, path, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return fmt.Errorf("read daemon %s %s: %w", method, path, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return &APIError{Method: method, Path: path, Code: resp.StatusCode, Body: string(raw)}
	}
	if out != nil && resp.StatusCode != http.StatusNoContent && len(bytes.TrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("decode daemon %s %s: %w", method, path, err)
		}
	}
	return nil
}

type Status struct {
	PeerID     string   `json:"peer_id"`
	DeviceName string   `json:"device_name"`
	Addrs      []string `json:"addrs"`
	LANOnly    bool     `json:"lan_only"`
	P2PPort    int      `json:"p2p_port"`
	HTTPAddr   string   `json:"http_addr"`
	StateDir   string   `json:"state_dir"`
	SharedDirs []string `json:"shared_dirs"`
}

func (c *apiClient) Status(ctx context.Context) (Status, error) {
	var st Status
	return st, c.do(ctx, http.MethodGet, "/v1/status", nil, &st)
}

type TrustEntry struct {
	PeerID        string   `json:"peer_id"`
	Alias         string   `json:"alias,omitempty"`
	AddedAt       string   `json:"added_at,omitempty"`
	Tier          string   `json:"tier,omitempty"`
	WritableRoots []string `json:"writable_roots,omitempty"`
}

func (c *apiClient) TrustAdd(ctx context.Context, peerID, alias, tier string) (TrustEntry, error) {
	body := map[string]any{"peer_id": peerID}
	if alias != "" {
		body["alias"] = alias
	}
	if tier != "" {
		body["tier"] = tier
	}
	var e TrustEntry
	err := c.do(ctx, http.MethodPost, "/v1/trust", body, &e)
	return e, err
}

func (c *apiClient) TrustList(ctx context.Context) ([]TrustEntry, error) {
	var out struct {
		Trusted []TrustEntry `json:"trusted"`
	}
	err := c.do(ctx, http.MethodGet, "/v1/trust", nil, &out)
	return out.Trusted, err
}

type Device struct {
	PeerID string `json:"peer_id"`
	Alias  string `json:"alias,omitempty"`
	Tier   string `json:"tier,omitempty"`
	Online bool   `json:"online"`
	// The daemon currently serializes this count as "known_addresses"; some
	// older daemons and clients use "addresses". Accept both so the harness
	// measures the daemon it was pointed at without guessing its version.
	Addresses      int    `json:"addresses"`
	KnownAddresses int    `json:"known_addresses"`
	Reachable      *bool  `json:"reachable,omitempty"`
	Error          string `json:"error,omitempty"`
}

// KnownAddressCount returns the number of cached addresses for the device.
func (d Device) KnownAddressCount() int {
	if d.KnownAddresses > d.Addresses {
		return d.KnownAddresses
	}
	return d.Addresses
}

// Devices lists paired devices without probing. The route deliberately has
// no ?probe=1 query: discovery evidence must not come from a dial.
func (c *apiClient) Devices(ctx context.Context) ([]Device, error) {
	var out struct {
		Devices []Device `json:"devices"`
	}
	err := c.do(ctx, http.MethodGet, "/v1/devices", nil, &out)
	return out.Devices, err
}

type PairInvitation struct {
	Invitation string `json:"invitation"`
	ExpiresAt  string `json:"expires_at"`
}

func (c *apiClient) PairInvite(ctx context.Context) (PairInvitation, error) {
	var inv PairInvitation
	err := c.do(ctx, http.MethodPost, "/v1/pairing/invitations", map[string]any{}, &inv)
	return inv, err
}

type PairResult struct {
	PeerID     string `json:"peer_id"`
	DeviceName string `json:"device_name"`
	Tier       string `json:"tier"`
}

func (c *apiClient) PairRedeem(ctx context.Context, invitation string) (PairResult, error) {
	var res PairResult
	err := c.do(ctx, http.MethodPost, "/v1/pairing/redeem", map[string]any{"invitation": invitation}, &res)
	return res, err
}

// PairRedeemFromAddresses redeems an invitation against an expected peer,
// supplying direct multiaddresses so pairing does not depend on discovery.
func (c *apiClient) PairRedeemFromAddresses(ctx context.Context, invitation, peerID string, addrs []string) (PairResult, error) {
	if strings.TrimSpace(peerID) == "" {
		return PairResult{}, fmt.Errorf("expected peer ID is required")
	}
	body := struct {
		Invitation string   `json:"invitation"`
		Addrs      []string `json:"addrs,omitempty"`
	}{Invitation: invitation, Addrs: addrs}
	var res PairResult
	path := "/v1/pairing/redeem-from/" + url.PathEscape(peerID)
	err := c.do(ctx, http.MethodPost, path, body, &res)
	return res, err
}

type transferRecord struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	Code     string `json:"code"`
	FileName string `json:"file_name"`
	FileSize int64  `json:"file_size"`
	Bytes    int64  `json:"bytes"`
	Total    int64  `json:"total"`
	State    string `json:"state"`
	Error    string `json:"error,omitempty"`
	PeerID   string `json:"peer_id,omitempty"`
	OutDir   string `json:"out_dir,omitempty"`
	OutPath  string `json:"out_path,omitempty"`
}

func (c *apiClient) Share(ctx context.Context, path string, ttlSeconds int64) (transferRecord, error) {
	body := map[string]any{"path": path}
	if ttlSeconds != 0 {
		body["ttl_seconds"] = ttlSeconds
	}
	var rec transferRecord
	err := c.do(ctx, http.MethodPost, "/v1/shares", body, &rec)
	return rec, err
}

func (c *apiClient) Fetch(ctx context.Context, code, outDir string) (transferRecord, error) {
	body := map[string]any{"code": code, "out_dir": outDir}
	var rec transferRecord
	err := c.do(ctx, http.MethodPost, "/v1/fetches", body, &rec)
	return rec, err
}

func (c *apiClient) GetTransfer(ctx context.Context, id string) (transferRecord, error) {
	var rec transferRecord
	err := c.do(ctx, http.MethodGet, "/v1/transfers/"+url.PathEscape(id), nil, &rec)
	return rec, err
}

func (c *apiClient) CancelTransfer(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/v1/transfers/"+url.PathEscape(id), nil, nil)
}

type fileEntry struct {
	Name    string `json:"name"`
	Size    int64  `json:"size"`
	ModTime string `json:"mod_time,omitempty"`
	IsDir   bool   `json:"is_dir,omitempty"`
}

type pushResult struct {
	Device      string      `json:"device"`
	RemotePath  string      `json:"remote_path"`
	Bytes       int64       `json:"bytes"`
	SHA256      string      `json:"sha256"`
	LocalSHA256 string      `json:"local_sha256"`
	Entry       *fileEntry  `json:"entry,omitempty"`
	Entries     []fileEntry `json:"entries,omitempty"`
	Truncated   bool        `json:"truncated,omitempty"`
}

func (c *apiClient) Push(ctx context.Context, to, path, remotePath string, overwrite bool) (pushResult, error) {
	body := map[string]any{"to": to, "path": path}
	if remotePath != "" {
		body["remote_path"] = remotePath
	}
	if overwrite {
		body["overwrite"] = true
	}
	var res pushResult
	err := c.do(ctx, http.MethodPost, "/v1/pushes", body, &res)
	return res, err
}
