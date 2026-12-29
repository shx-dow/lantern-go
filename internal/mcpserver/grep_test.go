package mcpserver

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/shx-dow/lantern-go/internal/filesearch"
	"github.com/shx-dow/lantern-go/pkg/lanternclient"
)

func TestGrepTool(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/read") {
			_, _ = fmt.Fprint(w, `{"content":"x","length":1,"total":1,"sha256":"wrong"}`)
			return
		}
		_, _ = fmt.Fprint(w, `{"files":[{"name":"file.txt","size":1}]}`)
	}))
	defer srv.Close()
	c := lanternclient.New(srv.URL, "")
	args := map[string]any{"device": "desktop", "dir": "/src", "query": "x", "glob": "*.go"}
	out, err := callTool(t.Context(), c, "grep", args)
	got, ok := out.(filesearch.GrepResult)
	if err != nil || !ok || len(got.Matches) != 0 || got.Truncated {
		t.Fatalf("%v %v", out, err)
	}
	delete(args, "glob")
	if _, err := callTool(t.Context(), c, "grep", args); err == nil || !strings.Contains(err.Error(), "digest mismatch") {
		t.Fatalf("corrupt response: %v", err)
	}
	for key, value := range map[string]any{"ignore_case": "false", "limit": 1.5, "dir": nil, "directory": "/other"} {
		invalid := map[string]any{"device": "desktop", "query": "x", "glob": "*.go", "dir": "/src"}
		invalid[key] = value
		if _, err := callTool(t.Context(), c, "grep", invalid); err == nil {
			t.Errorf("accepted %v", invalid)
		}
	}
}
