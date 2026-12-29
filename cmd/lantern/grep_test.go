package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/shx-dow/lantern-go/internal/filesearch"
	"github.com/shx-dow/lantern-go/pkg/lanternclient"
)

func TestGrepCLI(t *testing.T) {
	const content = "first\nTodo\nTODO"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/peers/desktop/files":
			_, _ = fmt.Fprint(w, `{"files":[{"name":"main.go","size":15}]}`)
		case "/v1/peers/desktop/read":
			if r.URL.Query().Get("path") != "/src/main.go" {
				t.Errorf("unexpected path %s", r.URL)
			}
			if err := json.NewEncoder(w).Encode(lanternclient.ReadChunk{Content: content, Length: int64(len(content)), Total: int64(len(content)), SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(content)))}); err != nil {
				t.Error(err)
			}
		default:
			t.Errorf("unexpected %s", r.URL)
		}
	}))
	defer srv.Close()
	d := &fakeDaemon{Server: srv}
	stdout, stderr, code := drive(t, d, "grep", "desktop:/src", "TODO", "--ignore-case", "--glob", "*.go", "--limit", "1")
	if code != 0 || strings.TrimSpace(stdout) != "desktop:/src/main.go:2:Todo" || !strings.Contains(stderr, "incomplete") {
		t.Fatalf("%d %q %q", code, stdout, stderr)
	}
	stdout, stderr, code = drive(t, d, "grep", "desktop:/src", "TODO", "--json")
	var result filesearch.GrepResult
	if code != 0 || json.Unmarshal([]byte(stdout), &result) != nil || len(result.Matches) != 1 || result.Matches[0].Line != 3 || result.Truncated {
		t.Fatalf("%d %q %q", code, stdout, stderr)
	}
}
