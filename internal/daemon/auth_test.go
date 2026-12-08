package daemon

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestRequireAuth(t *testing.T) {
	ok := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	h := RequireAuth(ok, "secret")

	unauthorized := []string{"", "Bearer wrong", "Basic secret"}
	for _, header := range unauthorized {
		req := httptest.NewRequest(http.MethodGet, "/v1/status", nil)
		if header != "" {
			req.Header.Set("Authorization", header)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("header %q: got %d, want 401", header, rec.Code)
		}
	}

	req := httptest.NewRequest(http.MethodGet, "/v1/status", nil)
	req.Header.Set("Authorization", "Bearer secret")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("valid token: got %d, want 200", rec.Code)
	}
}

func TestBearerParsing(t *testing.T) {
	if got := bearer("Bearer abc123"); got != "abc123" {
		t.Fatalf("got %q", got)
	}
	if got := bearer("Basic abc"); got != "" {
		t.Fatalf("non-bearer accepted: %q", got)
	}
}

func TestGenerateTokenEntropy(t *testing.T) {
	a, err := GenerateToken()
	if err != nil {
		t.Fatal(err)
	}
	b, err := GenerateToken()
	if err != nil {
		t.Fatal(err)
	}
	if len(a) != 64 || a == b {
		t.Fatalf("weak tokens: %q %q", a, b)
	}
}

func TestLoadOrCreateTokenRoundTrip(t *testing.T) {
	dir := t.TempDir()
	a, err := LoadOrCreateToken(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	b, err := LoadOrCreateToken(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	if a != b {
		t.Fatal("token not stable across loads")
	}
	if got, _ := LoadOrCreateToken(dir, "explicit"); got != "explicit" {
		t.Fatalf("explicit token ignored: %q", got)
	}
}

// A token file left readable by other accounts is a leaked credential. The
// daemon narrows it on load, so an install from before this check is repaired
// rather than left exposed.
func TestLoadOrCreateTokenNarrowsAnOpenFile(t *testing.T) {
	// Windows has no POSIX mode to narrow; the load still runs, but the
	// assertion would be about a bit that does not exist there.
	posixOnly(t)
	dir := t.TempDir()
	if err := os.WriteFile(TokenPath(dir), []byte("known-token\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tok, err := LoadOrCreateToken(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	if tok != "known-token" {
		t.Fatalf("token = %q, want known-token", tok)
	}
	fi, err := os.Stat(TokenPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	if perm := fi.Mode().Perm(); perm&0o077 != 0 {
		t.Fatalf("token file is still %04o after load", perm)
	}
}

// A symlink at the token path would make the permission fix land on whatever it
// points at, so the daemon refuses it instead.
func TestLoadOrCreateTokenRefusesALink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(t.TempDir(), "real-token")
	if err := os.WriteFile(target, []byte("elsewhere\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, TokenPath(dir)); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if _, err := LoadOrCreateToken(dir, ""); err == nil {
		t.Fatal("a token file that is a symlink must be refused")
	}
}
