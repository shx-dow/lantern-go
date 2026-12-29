package lanternclient

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func fakeDaemon() *httptest.Server {
	mux := http.NewServeMux()
	write := func(w http.ResponseWriter, v any) {
		_ = json.NewEncoder(w).Encode(v)
	}
	mux.HandleFunc("POST /v1/shares", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusCreated)
		write(w, Record{ID: "c1", Kind: "share", Code: "c1", FileName: "a.bin", FileSize: 3, Total: 3, State: "running"})
	})
	mux.HandleFunc("GET /v1/status", func(w http.ResponseWriter, _ *http.Request) {
		write(w, Status{PeerID: "p1", DeviceName: "laptop", LANOnly: true})
	})
	mux.HandleFunc("GET /v1/peers", func(w http.ResponseWriter, _ *http.Request) {
		write(w, map[string]any{"peers": []PeerInfo{{ID: "p9", Connected: true, ObservedPaths: []string{"direct-tcp"}}}})
	})
	mux.HandleFunc("GET /v1/trust", func(w http.ResponseWriter, _ *http.Request) {
		write(w, map[string]any{"trusted": []TrustEntry{{PeerID: "p9", Alias: "desk"}}})
	})
	mux.HandleFunc("GET /v1/files", func(w http.ResponseWriter, _ *http.Request) {
		write(w, map[string]any{"files": []FileEntry{{Name: "a.txt", Size: 1}}})
	})
	mux.HandleFunc("DELETE /v1/transfers/missing", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		write(w, map[string]string{"error": "transfer not found"})
	})
	mux.HandleFunc("DELETE /v1/transfers/c1", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	return httptest.NewServer(mux)
}

// Push bodies map one-to-one onto the daemon's request fields; an omitted
// remote path or a false overwrite must not be sent as a misleading zero.
func TestPushSendsTheTargetAndSource(t *testing.T) {
	for _, tc := range []struct {
		name      string
		remote    string
		overwrite bool
		want      map[string]any
	}{
		{
			name:   "remote path and no overwrite",
			remote: "notes.md",
			want:   map[string]any{"to": "desk", "path": "/tmp/notes.md", "remote_path": "notes.md"},
		},
		{
			name:      "overwrite and default remote path",
			overwrite: true,
			want:      map[string]any{"to": "desk", "path": "/tmp/notes.md", "overwrite": true},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got map[string]any
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.Path != "/v1/pushes" {
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
					return
				}
				if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
					t.Errorf("decode request body: %v", err)
				}
				_ = json.NewEncoder(w).Encode(PushResult{
					Device: "p9", RemotePath: "notes.md", Bytes: 3,
					SHA256: "aa", LocalSHA256: "aa",
					Entry: &FileEntry{Name: "notes.md", Size: 3},
				})
			}))
			defer srv.Close()

			res, err := New(srv.URL, "token").Push("desk", "/tmp/notes.md", tc.remote, tc.overwrite)
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != len(tc.want) {
				t.Fatalf("request body has %d fields, want %d: %v", len(got), len(tc.want), got)
			}
			for key, want := range tc.want {
				if got[key] != want {
					t.Errorf("body[%q] = %v, want %v", key, got[key], want)
				}
			}
			if res.Device != "p9" || res.RemotePath != "notes.md" || res.Bytes != 3 {
				t.Errorf("bad push result: %+v", res)
			}
			if res.Entry == nil || res.Entry.Name != "notes.md" {
				t.Errorf("push result lost the stored entry: %+v", res)
			}
		})
	}
}

func TestClientRoundTrip(t *testing.T) {
	srv := fakeDaemon()
	defer srv.Close()
	c := New(srv.URL, "")

	rec, err := c.Share("/tmp/a.bin", 0)
	if err != nil {
		t.Fatal(err)
	}
	if rec.Code != "c1" {
		t.Fatalf("bad record: %+v", rec)
	}
	st, peers, err := c.Discover()
	if err != nil {
		t.Fatal(err)
	}
	if st.DeviceName != "laptop" || len(peers) != 1 || peers[0].ID != "p9" || len(peers[0].ObservedPaths) != 1 || peers[0].ObservedPaths[0] != "direct-tcp" {
		t.Fatalf("bad discover: %+v %+v", st, peers)
	}
	trusted, err := c.TrustList()
	if err != nil || len(trusted) != 1 || trusted[0].Alias != "desk" {
		t.Fatalf("bad trust: %+v %v", trusted, err)
	}
	files, err := c.Files("")
	if err != nil || len(files) != 1 || files[0].Name != "a.txt" {
		t.Fatalf("bad files: %+v %v", files, err)
	}
	if err := c.Cancel("c1"); err != nil {
		t.Fatal(err)
	}
	if err := c.Cancel("missing"); err == nil {
		t.Fatal("expected not-found error")
	}
}

func TestNewFromEnv(t *testing.T) {
	t.Setenv("LANTERND_URL", "http://example:1")
	c := NewFromEnv()
	if c.base != "http://example:1" {
		t.Fatalf("bad base: %q", c.base)
	}
}

// isolateTokenEnv points every platform's per-user data directory at a temp
// root and clears the token sources, so a token file written by a test is the
// only one a client can find.
func isolateTokenEnv(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	t.Setenv("XDG_DATA_HOME", filepath.Join(root, "xdg"))
	t.Setenv("HOME", filepath.Join(root, "home"))
	t.Setenv("USERPROFILE", filepath.Join(root, "home"))
	t.Setenv("LOCALAPPDATA", filepath.Join(root, "localappdata"))
	t.Setenv("LANTERN_DAEMON_TOKEN", "")
	t.Setenv("LANTERND_TOKEN", "")
	t.Setenv("LANTERN_DAEMON_TOKEN_FILE", "")
	return TokenPath()
}

func writeToken(t *testing.T, path, token string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(token+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// The token file is a convenience for the default local setup, not a secret to
// spray at whatever URL happens to be configured. Reading it is gated on a
// loopback URL; an explicit token always wins.
func TestResolveTokenReadsFileOnlyForLoopback(t *testing.T) {
	path := isolateTokenEnv(t)
	writeToken(t, path, "file-token")

	cases := []struct {
		name     string
		base     string
		explicit string
		file     string
		want     string
		wantErr  bool
	}{
		{name: "default file on ipv4 loopback", base: "http://127.0.0.1:43782", want: "file-token"},
		{name: "default file on localhost", base: "http://localhost:43782", want: "file-token"},
		{name: "default file on ipv6 loopback", base: "http://[::1]:43782", want: "file-token"},
		{name: "explicit token beats the file", base: "http://127.0.0.1:43782", explicit: "explicit", want: "explicit"},
		// The control for the leak this gate exists for: a non-loopback URL
		// must not pick up the local token, even though the file exists.
		{name: "remote url ignores default file", base: "http://192.0.2.10:43782", want: ""},
		// Naming a local file for a remote daemon is refused rather than
		// quietly sending that file's contents across the network.
		{name: "remote url refuses named file", base: "http://192.0.2.10:43782", file: path, wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ResolveToken(tc.base, tc.explicit, tc.file)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("ResolveToken(%q, %q, %q) = %q, want an error", tc.base, tc.explicit, tc.file, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("ResolveToken(%q, %q, %q): %v", tc.base, tc.explicit, tc.file, err)
			}
			if got != tc.want {
				t.Errorf("ResolveToken(%q, %q, %q) = %q, want %q", tc.base, tc.explicit, tc.file, got, tc.want)
			}
		})
	}
}

// A missing default file is not an error: the client simply has no token, and
// the daemon's 401 is the place to explain that. A file the caller named is
// different -- silently ignoring it would hide a typo.
func TestResolveTokenMissingFiles(t *testing.T) {
	path := isolateTokenEnv(t)

	got, err := ResolveToken("http://127.0.0.1:43782", "", "")
	if err != nil || got != "" {
		t.Fatalf("missing default file: token = %q, err = %v; want empty and no error", got, err)
	}
	if _, err := ResolveToken("http://127.0.0.1:43782", "", path); err == nil {
		t.Fatal("a named token file that does not exist should be reported")
	}
}

// NewFromEnv is the MCP shim's entry point, so the same precedence and the
// same loopback gate have to apply there.
func TestNewFromEnvReadsLoopbackTokenFile(t *testing.T) {
	path := isolateTokenEnv(t)
	writeToken(t, path, "file-token")

	t.Setenv("LANTERND_URL", "http://127.0.0.1:43782")
	if c := NewFromEnv(); c.token != "file-token" {
		t.Errorf("loopback URL: token = %q, want the token file's value", c.token)
	}

	t.Setenv("LANTERND_URL", "http://192.0.2.10:43782")
	if c := NewFromEnv(); c.token != "" {
		t.Errorf("non-loopback URL: token = %q, want no local token", c.token)
	}

	t.Setenv("LANTERND_URL", "http://127.0.0.1:43782")
	t.Setenv("LANTERN_DAEMON_TOKEN", "env-token")
	if c := NewFromEnv(); c.token != "env-token" {
		t.Errorf("env token must beat the file: token = %q", c.token)
	}
}

func TestNewFromEnvHonorsTokenFileOverride(t *testing.T) {
	isolateTokenEnv(t)
	custom := filepath.Join(t.TempDir(), "other-token")
	writeToken(t, custom, "custom-token")

	t.Setenv("LANTERN_DAEMON_TOKEN_FILE", custom)
	t.Setenv("LANTERND_URL", "http://127.0.0.1:43782")
	if c := NewFromEnv(); c.token != "custom-token" {
		t.Errorf("token = %q, want the file named by LANTERN_DAEMON_TOKEN_FILE", c.token)
	}
}

// NewFromEnv has no error channel, so it must keep working when a named token
// file is unreadable: callers immediately invoke methods on the result.
//
// Control: the version that returned the error's nil client panics on the
// BaseURL call below.
func TestNewFromEnvNeverReturnsNil(t *testing.T) {
	isolateTokenEnv(t)
	t.Setenv("LANTERND_URL", "http://127.0.0.1:43782")
	t.Setenv("LANTERN_DAEMON_TOKEN_FILE", filepath.Join(t.TempDir(), "missing-token"))

	c := NewFromEnv()
	if c == nil {
		t.Fatal("NewFromEnv returned nil; its callers cannot handle that")
	}
	if got := c.BaseURL(); got != "http://127.0.0.1:43782" {
		t.Errorf("BaseURL() = %q, want the configured URL", got)
	}
	if c.token != "" {
		t.Errorf("an unreadable file must leave no token, got %q", c.token)
	}
}

// IsUnavailable is how a caller with something to show treats a listing the
// daemon does not have. It must not swallow a real refusal: a wrong token or
// a broken daemon still has to stop the caller.
func TestIsUnavailableOnlyCoversAMissingListing(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"no trust store", &APIError{Code: http.StatusServiceUnavailable, Message: "pairing is not configured"}, true},
		{"older daemon", &APIError{Code: http.StatusNotFound, Message: "no route"}, true},
		{"wrong token", &APIError{Code: http.StatusUnauthorized, Message: "bad token"}, false},
		{"daemon error", &APIError{Code: http.StatusInternalServerError, Message: "boom"}, false},
		{"not an API error", os.ErrNotExist, false},
		{"no error", nil, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := IsUnavailable(c.err); got != c.want {
				t.Errorf("IsUnavailable(%v) = %v, want %v", c.err, got, c.want)
			}
		})
	}
}

// blockingDaemon serves one route that reports when it is entered and then
// waits for release. It lets a test hold a response past a client deadline
// without sleeping in the handler blindly.
func blockingDaemon(t *testing.T, method, path string, body any) (srv *httptest.Server, started <-chan struct{}, release chan<- struct{}) {
	t.Helper()
	entered := make(chan struct{})
	gate := make(chan struct{})
	var once sync.Once
	mux := http.NewServeMux()
	mux.HandleFunc(method+" "+path, func(w http.ResponseWriter, r *http.Request) {
		once.Do(func() { close(entered) })
		select {
		case <-gate:
		case <-r.Context().Done():
			return
		}
		_ = json.NewEncoder(w).Encode(body)
	})
	srv = httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, entered, gate
}

// A redeem is slow on the daemon's side on purpose: it discovers the other
// device and then dials it under its own 30 second budget. The caller has to
// wait for that, not for DefaultTimeout, or it reports a timeout while the
// daemon is still pairing and the retry finds the invitation spent.
func TestPairRedeemWaitsPastTheAPITimeout(t *testing.T) {
	srv, started, release := blockingDaemon(t, http.MethodPost, "/v1/pairing/redeem",
		PairResult{PeerID: "p1", DeviceName: "desktop", Tier: "read"})
	c := New(srv.URL, "")
	// The deadline an ordinary call gets. A redeem that used it would fail.
	c.api.Timeout = 50 * time.Millisecond

	type call struct {
		res PairResult
		err error
	}
	done := make(chan call, 1)
	go func() {
		res, err := c.PairRedeem("invitation")
		done <- call{res, err}
	}()

	<-started
	// Well past the api deadline, so a redeem still bounded by it has failed.
	time.Sleep(200 * time.Millisecond)
	close(release)

	select {
	case got := <-done:
		if got.err != nil {
			t.Fatalf("PairRedeem gave up before the daemon answered: %v", got.err)
		}
		if got.res.PeerID != "p1" {
			t.Fatalf("PairRedeem returned %+v, want peer p1", got.res)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("PairRedeem did not return")
	}
}

// The test above must not pass because every call now waits two minutes: an
// ordinary call still stops at the api deadline.
func TestAnOrdinaryCallStillUsesTheAPITimeout(t *testing.T) {
	srv, started, release := blockingDaemon(t, http.MethodGet, "/v1/status", Status{PeerID: "p1"})
	defer close(release)
	c := New(srv.URL, "")
	c.api.Timeout = 50 * time.Millisecond

	done := make(chan error, 1)
	go func() {
		_, err := c.Status()
		done <- err
	}()

	<-started
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("Status error = %v, want a deadline", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Status did not stop at the api deadline")
	}
}

func TestReadContextCancelsAnInFlightRequest(t *testing.T) {
	started := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, err := New(srv.URL, "").ReadContext(ctx, "laptop", "notes.txt", 0, 0)
		result <- err
	}()

	select {
	case <-started:
		cancel()
	case <-ctx.Done():
		t.Fatal("read request did not reach the handler")
	}
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("read returned %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("read did not return after cancellation")
	}
}

// A range that keeps arriving must outlive the API wall clock. The serving
// device bounds silence rather than total time, and the client now follows the
// same rule: an 8 MiB range on a link slower than about 270 KB/s used to hit
// DefaultTimeout, so every chunk failed and a working slow transfer could
// never finish.
func TestReadKeepsWorkingPastTheAPIWallClock(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(120 * time.Millisecond)
		_ = json.NewEncoder(w).Encode(ReadChunk{
			Offset: 0, Length: 1, Total: 1, EOF: true,
			Encoding: "base64", Content: "AA==", SHA256: "00",
		})
	}))
	defer srv.Close()

	c := New(srv.URL, "")
	c.api.Timeout = 40 * time.Millisecond // what a normal API call gets

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	chunk, err := c.ReadContext(ctx, "laptop", "notes.txt", 0, 1)
	if err != nil {
		t.Fatalf("a read that was still arriving was cut off: %v", err)
	}
	if len(chunk.Data) != 1 {
		t.Fatalf("read returned %d bytes, want 1", len(chunk.Data))
	}
}

// A push is one request that archives, dials, and sends before answering, so
// the same wall clock applies: it must be bounded by progress, not by
// DefaultTimeout.
func TestPushKeepsWorkingPastTheAPIWallClock(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(120 * time.Millisecond)
		_ = json.NewEncoder(w).Encode(PushResult{
			Device: "p9", RemotePath: "notes.md", Bytes: 3, SHA256: "aa", LocalSHA256: "aa",
		})
	}))
	defer srv.Close()

	c := New(srv.URL, "")
	c.api.Timeout = 40 * time.Millisecond

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if _, err := c.PushContext(ctx, "laptop", "/tmp/notes.md", "notes.md", false); err != nil {
		t.Fatalf("a push that was still running was cut off: %v", err)
	}
}

// A bearer token is a credential, and plaintext http to another host puts it on
// the wire for anyone between. Only a loopback URL, https, or an explicit
// opt-in may carry it.
func TestTokenIsNotSentOverCleartextToARemoteHost(t *testing.T) {
	for _, tc := range []struct {
		name      string
		base      string
		token     string
		insecure  bool
		wantError bool
	}{
		{name: "remote http", base: "http://192.0.2.10:43782", token: "secret", wantError: true},
		{name: "remote http without a token", base: "http://192.0.2.10:43782"},
		{name: "remote https", base: "https://daemon.example:43782", token: "secret"},
		{name: "loopback http", base: "http://127.0.0.1:43782", token: "secret"},
		{name: "remote http opted in", base: "http://192.0.2.10:43782", token: "secret", insecure: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(InsecureTokenEnv, "")
			if tc.insecure {
				t.Setenv(InsecureTokenEnv, "1")
			}
			err := New(tc.base, tc.token).checkAuthTransport()
			if tc.wantError && err == nil {
				t.Fatal("the token would have been sent over plaintext http")
			}
			if !tc.wantError && err != nil {
				t.Fatalf("checkAuthTransport = %v, want nil", err)
			}
		})
	}
}

// The guard has to run before a request is built, not after it fails.
func TestClientRefusesARemoteCleartextRequestBeforeSending(t *testing.T) {
	c := New("http://192.0.2.10:43782", "secret")
	err := c.roundTrip(http.MethodGet, "/v1/status", nil, nil)
	if err == nil || !strings.Contains(err.Error(), "plaintext") {
		t.Fatalf("roundTrip = %v, want a plaintext refusal", err)
	}
}

func TestDoTransferContextOutlastsControlTimeout(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(30 * time.Millisecond)
		json.NewEncoder(w).Encode(map[string]bool{"ok": true})
	}))
	defer ts.Close()
	c := New(ts.URL, "")
	c.api.Timeout = time.Millisecond
	if _, err := c.DoTransferContext(t.Context(), http.MethodPost, "/v1/pushes", nil); err != nil {
		t.Fatal(err)
	}
}
