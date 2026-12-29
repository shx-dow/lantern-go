package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/shx-dow/lantern-go/internal/filesearch"
)

func TestFindCommand(t *testing.T) {
	d := newFakeDaemon(t)
	stdout, stderr, code := drive(t, d, "find", "desktop:/docs", "*.md", "--min-bytes", "12", "--limit", "1", "--json")
	var got filesearch.Result
	if code != 0 || json.Unmarshal([]byte(stdout), &got) != nil || len(got.Files) != 1 || got.Files[0].Path != "/docs/notes.md" || got.Truncated {
		t.Fatalf("%d: %s %s", code, stdout, stderr)
	}
	stdout, stderr, code = drive(t, d, "find", "--max-bytes", "0", "desktop:/docs", "*")
	if code != 0 || stdout != "" {
		t.Fatalf("%d: %s %s", code, stdout, stderr)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"files":[{"name":"a"},{"name":"b"}]}`)
	}))
	defer srv.Close()
	d = &fakeDaemon{Server: srv}
	stdout, stderr, code = drive(t, d, "find", "desktop:/docs", "*", "--limit", "1")
	if code != 0 || strings.TrimSpace(stdout) != "desktop:/docs/a" || !strings.Contains(stderr, "incomplete") {
		t.Fatalf("%d: %s %s", code, stdout, stderr)
	}
}
