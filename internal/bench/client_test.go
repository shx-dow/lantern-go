package bench

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/shx-dow/lantern-go/pkg/lanternclient"
)

type capturedRequest struct {
	Method string
	Path   string
	Query  string
	Auth   string
	Body   string
}

type captureServer struct {
	mu   sync.Mutex
	reqs []capturedRequest
	srv  *httptest.Server
}

func newCaptureServer(t *testing.T, handler func(w http.ResponseWriter, r *http.Request, body []byte)) *captureServer {
	t.Helper()
	cs := &captureServer{}
	cs.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		cs.mu.Lock()
		cs.reqs = append(cs.reqs, capturedRequest{
			Method: r.Method,
			Path:   r.URL.Path,
			Query:  r.URL.RawQuery,
			Auth:   r.Header.Get("Authorization"),
			Body:   string(body),
		})
		cs.mu.Unlock()
		handler(w, r, body)
	}))
	t.Cleanup(cs.srv.Close)
	return cs
}

func (c *captureServer) requests() []capturedRequest {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]capturedRequest(nil), c.reqs...)
}

func TestDeviceKnownAddressCount(t *testing.T) {
	cases := []struct {
		name string
		dev  Device
		want int
	}{
		{"known only", Device{KnownAddresses: 3}, 3},
		{"addresses only", Device{Addresses: 2}, 2},
		{"both prefers larger", Device{KnownAddresses: 1, Addresses: 4}, 4},
		{"both known wins", Device{KnownAddresses: 5, Addresses: 4}, 5},
		{"zero", Device{}, 0},
	}
	for _, tc := range cases {
		if got := tc.dev.KnownAddressCount(); got != tc.want {
			t.Errorf("%s: KnownAddressCount = %d, want %d", tc.name, got, tc.want)
		}
	}
}

func TestAPIClientLoopbackRoutes(t *testing.T) {
	cs := newCaptureServer(t, func(w http.ResponseWriter, r *http.Request, body []byte) {
		if r.Header.Get("Authorization") != "Bearer test-token" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/status":
			writeFakeJSON(w, http.StatusOK, map[string]any{
				"peer_id":     "self-peer",
				"device_name": "bench-loopback",
				"addrs":       []string{"/ip4/127.0.0.1/tcp/4001"},
				"lan_only":    true,
				"p2p_port":    0,
				"http_addr":   r.Host,
				"state_dir":   "/tmp/state",
				"shared_dirs": []string{"/tmp/shared"},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/devices":
			writeFakeJSON(w, http.StatusOK, map[string]any{
				"devices": []map[string]any{
					{"peer_id": "p1", "known_addresses": 3, "online": false},
					{"peer_id": "p2", "addresses": 2, "known_addresses": 1, "online": true},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/trust":
			var req map[string]any
			_ = json.Unmarshal(body, &req)
			if req["peer_id"] == "bad-peer" {
				http.Error(w, strings.Repeat("x", 400), http.StatusInternalServerError)
				return
			}
			tier, _ := req["tier"].(string)
			if tier == "" {
				tier = "read"
			}
			alias, _ := req["alias"].(string)
			writeFakeJSON(w, http.StatusCreated, map[string]any{
				"peer_id": req["peer_id"],
				"alias":   alias,
				"tier":    tier,
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/trust":
			writeFakeJSON(w, http.StatusOK, map[string]any{
				"trusted": []map[string]any{{"peer_id": "p1", "alias": "server", "tier": "read"}},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/pairing/invitations":
			writeFakeJSON(w, http.StatusOK, map[string]any{
				"invitation": "invite-123",
				"expires_at": "2030-01-01T00:00:00Z",
			})
		case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/v1/pairing/redeem-from/"):
			var req map[string]any
			_ = json.Unmarshal(body, &req)
			writeFakeJSON(w, http.StatusOK, map[string]any{
				"peer_id":     "p1",
				"device_name": "server",
				"tier":        "read",
				"invitation":  req["invitation"],
				"addrs":       req["addrs"],
			})
		default:
			http.Error(w, "unexpected route "+r.Method+" "+r.URL.Path, http.StatusNotFound)
		}
	})
	api := newAPI(cs.srv.URL+"/", "test-token")
	if api.base != cs.srv.URL {
		t.Fatalf("newAPI base = %q, want %q", api.base, cs.srv.URL)
	}

	ctx := context.Background()
	status, err := api.Status(ctx)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if status.PeerID != "self-peer" || status.DeviceName != "bench-loopback" || !status.LANOnly ||
		status.P2PPort != 0 || status.HTTPAddr != strings.TrimPrefix(cs.srv.URL, "http://") ||
		status.StateDir != "/tmp/state" || len(status.SharedDirs) != 1 {
		t.Fatalf("status = %+v", status)
	}

	devices, err := api.Devices(ctx)
	if err != nil {
		t.Fatalf("Devices: %v", err)
	}
	if len(devices) != 2 || devices[0].KnownAddressCount() != 3 || devices[1].KnownAddressCount() != 2 {
		t.Fatalf("devices = %+v", devices)
	}

	entry, err := api.TrustAdd(ctx, "p1", "", "")
	if err != nil {
		t.Fatalf("TrustAdd default: %v", err)
	}
	if entry.PeerID != "p1" || entry.Tier != "read" || entry.Alias != "" {
		t.Fatalf("trust entry default = %+v", entry)
	}
	entry, err = api.TrustAdd(ctx, "p2", "alias", "read-write")
	if err != nil {
		t.Fatalf("TrustAdd explicit: %v", err)
	}
	if entry.PeerID != "p2" || entry.Alias != "alias" || entry.Tier != "read-write" {
		t.Fatalf("trust entry explicit = %+v", entry)
	}
	trusted, err := api.TrustList(ctx)
	if err != nil {
		t.Fatalf("TrustList: %v", err)
	}
	if len(trusted) != 1 || trusted[0].PeerID != "p1" || trusted[0].Tier != "read" {
		t.Fatalf("trusted = %+v", trusted)
	}

	inv, err := api.PairInvite(ctx)
	if err != nil {
		t.Fatalf("PairInvite: %v", err)
	}
	if inv.Invitation != "invite-123" || inv.ExpiresAt == "" {
		t.Fatalf("invitation = %+v", inv)
	}
	res, err := api.PairRedeemFromAddresses(ctx, inv.Invitation, "peer/one", []string{"/ip4/127.0.0.1/tcp/1"})
	if err != nil {
		t.Fatalf("PairRedeemFromAddresses: %v", err)
	}
	if res.PeerID != "p1" || res.DeviceName != "server" || res.Tier != "read" {
		t.Fatalf("pair result = %+v", res)
	}
	if _, err := api.PairRedeemFromAddresses(ctx, inv.Invitation, "", nil); err == nil {
		t.Fatal("empty expected peer ID should fail without a request")
	}

	// Error paths: non-2xx becomes APIError with a bounded message.
	_, err = api.TrustAdd(ctx, "bad-peer", "", "")
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Code != http.StatusInternalServerError || apiErr.Path != "/v1/trust" {
		t.Fatalf("TrustAdd error = %v (apiErr=%+v)", err, apiErr)
	}
	if !strings.Contains(err.Error(), "status 500") || !strings.Contains(err.Error(), "...") {
		t.Fatalf("APIError message = %q, want status and truncation", err.Error())
	}
	if len(apiErr.Body) != 401 { // 400 x's plus trailing newline from http.Error
		t.Fatalf("APIError raw body length = %d, want 401", len(apiErr.Body))
	}
	// Wrong token surfaces as 401 from the fake server.
	badAPI := newAPI(cs.srv.URL, "wrong-token")
	_, err = badAPI.Status(ctx)
	if !errors.As(err, &apiErr) || apiErr.Code != http.StatusUnauthorized {
		t.Fatalf("unauthorized status error = %v", err)
	}

	reqs := cs.requests()
	var devicesReq *capturedRequest
	for i := range reqs {
		req := &reqs[i]
		if req.Auth != "Bearer test-token" && req.Auth != "Bearer wrong-token" {
			t.Fatalf("request %s %s missing bearer auth: %q", req.Method, req.Path, req.Auth)
		}
		if req.Method == http.MethodGet && req.Path == "/v1/devices" {
			devicesReq = req
		}
		if req.Method == http.MethodPost && req.Path == "/v1/trust" {
			var body map[string]any
			if err := json.Unmarshal([]byte(req.Body), &body); err != nil {
				t.Fatalf("decode trust body %q: %v", req.Body, err)
			}
			if body["peer_id"] == "p1" {
				if _, ok := body["alias"]; ok {
					t.Fatalf("empty alias should be omitted: %s", req.Body)
				}
				if _, ok := body["tier"]; ok {
					t.Fatalf("empty tier should be omitted: %s", req.Body)
				}
			}
		}
		if req.Method == http.MethodPost && strings.HasPrefix(req.Path, "/v1/pairing/redeem-from/") {
			var body struct {
				Invitation string   `json:"invitation"`
				Addrs      []string `json:"addrs"`
			}
			if err := json.Unmarshal([]byte(req.Body), &body); err != nil {
				t.Fatalf("decode redeem body %q: %v", req.Body, err)
			}
			if body.Invitation != "invite-123" || len(body.Addrs) != 1 {
				t.Fatalf("redeem body = %+v", body)
			}
		}
	}
	if devicesReq == nil {
		t.Fatal("no /v1/devices request captured")
	}
	if devicesReq.Query != "" {
		t.Fatalf("Devices request had query %q, want no probe", devicesReq.Query)
	}
	redeemRequests := 0
	for _, req := range reqs {
		if strings.HasPrefix(req.Path, "/v1/pairing/redeem-from/") {
			redeemRequests++
		}
	}
	if redeemRequests != 1 {
		t.Fatalf("redeem requests = %d, want 1 (empty peer must not dial)", redeemRequests)
	}
}

func TestAPIClientShareFetchTransferPushRoutes(t *testing.T) {
	cs := newCaptureServer(t, func(w http.ResponseWriter, r *http.Request, body []byte) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/shares":
			writeFakeJSON(w, http.StatusCreated, map[string]any{
				"id": "code-1", "kind": "share", "code": "code-1", "file_name": "f.bin", "file_size": 123,
			})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/fetches":
			writeFakeJSON(w, http.StatusOK, map[string]any{
				"id": "code-1", "kind": "fetch", "code": "code-1", "state": "running",
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/transfers/code-1":
			writeFakeJSON(w, http.StatusOK, map[string]any{
				"id": "code-1", "kind": "fetch", "state": "done", "bytes": 123, "total": 123,
				"out_dir": "/tmp/out", "out_path": "/tmp/out/f.bin",
			})
		case r.Method == http.MethodDelete && r.URL.Path == "/v1/transfers/code-1":
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/pushes":
			writeFakeJSON(w, http.StatusOK, map[string]any{
				"device": "server", "remote_path": "/tmp/remote", "bytes": 456,
				"sha256": "abc", "local_sha256": "abc",
				"entries": []map[string]any{{"name": "a.txt", "size": 456}},
			})
		default:
			http.Error(w, "unexpected route "+r.Method+" "+r.URL.Path, http.StatusNotFound)
		}
	})
	api := newAPI(cs.srv.URL, "tok")
	ctx := context.Background()

	share, err := api.Share(ctx, "/tmp/shared/f.bin", 0)
	if err != nil {
		t.Fatalf("Share: %v", err)
	}
	if share.ID != "code-1" || share.Code != "code-1" || share.FileName != "f.bin" || share.FileSize != 123 {
		t.Fatalf("share = %+v", share)
	}
	started, err := api.Fetch(ctx, "code-1", "/tmp/out")
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if started.ID != "code-1" || started.State != "running" {
		t.Fatalf("fetch = %+v", started)
	}
	rec, err := api.GetTransfer(ctx, "code-1")
	if err != nil {
		t.Fatalf("GetTransfer: %v", err)
	}
	if rec.State != "done" || rec.Bytes != 123 || rec.OutPath != "/tmp/out/f.bin" {
		t.Fatalf("transfer record = %+v", rec)
	}
	if err := api.CancelTransfer(ctx, "code-1"); err != nil {
		t.Fatalf("CancelTransfer: %v", err)
	}
	res, err := lanternclient.New(cs.srv.URL, "tok").PushContext(ctx, "server-peer", "/tmp/source", "/tmp/remote", true)
	if err != nil {
		t.Fatalf("Push: %v", err)
	}
	if res.RemotePath != "/tmp/remote" || res.Bytes != 456 || res.SHA256 != "abc" ||
		res.LocalSHA256 != "abc" || len(res.Entries) != 1 || res.Truncated {
		t.Fatalf("push = %+v", res)
	}

	reqs := cs.requests()
	if len(reqs) != 5 {
		t.Fatalf("captured %d requests, want 5", len(reqs))
	}
	sharesBody := reqs[0].Body
	if !strings.Contains(sharesBody, `"path":"/tmp/shared/f.bin"`) || strings.Contains(sharesBody, "ttl_seconds") {
		t.Fatalf("share request body = %s", sharesBody)
	}
	fetchBody := reqs[1].Body
	if !strings.Contains(fetchBody, `"code":"code-1"`) || !strings.Contains(fetchBody, `"out_dir":"/tmp/out"`) {
		t.Fatalf("fetch request body = %s", fetchBody)
	}
	pushBody := reqs[4].Body
	if !strings.Contains(pushBody, `"to":"server-peer"`) ||
		!strings.Contains(pushBody, `"remote_path":"/tmp/remote"`) ||
		!strings.Contains(pushBody, `"overwrite":true`) {
		t.Fatalf("push request body = %s", pushBody)
	}
	if reqs[3].Method != http.MethodDelete || reqs[3].Path != "/v1/transfers/code-1" {
		t.Fatalf("cancel request = %+v", reqs[3])
	}
}
