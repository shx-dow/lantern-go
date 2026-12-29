package mcpserver

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/shx-dow/lantern-go/internal/filesearch"
	"github.com/shx-dow/lantern-go/pkg/lanternclient"
)

func TestFindTool(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("dir") != "/docs" {
			t.Errorf("unexpected scope %s", r.URL)
		}
		_, _ = io.WriteString(w, `{"files":[{"name":"a.log","size":1},{"name":"b.log","size":2}]}`)
	}))
	defer srv.Close()
	c := lanternclient.New(srv.URL, "")
	args := map[string]any{"device": "desktop", "dir": "/docs", "pattern": "*.log", "min_bytes": float64(2)}
	result, err := callTool(t.Context(), c, "find", args)
	got, ok := result.(filesearch.Result)
	if err != nil || !ok || len(got.Files) != 1 || got.Files[0].Path != "/docs/b.log" {
		t.Fatalf("%+v %v", result, err)
	}
	for k, v := range map[string]any{"directory": "other", "dir": nil, "limit": 1.5, "min_bytes": -1} {
		invalid := map[string]any{"device": "desktop", "pattern": "*"}
		invalid[k] = v
		if _, err := callTool(t.Context(), c, "find", invalid); err == nil {
			t.Errorf("accepted %v", invalid)
		}
	}
}
