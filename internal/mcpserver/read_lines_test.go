package mcpserver

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/shx-dow/lantern-go/internal/lineread"
	"github.com/shx-dow/lantern-go/pkg/lanternclient"
)

func TestReadLineSelectors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		const data = "one\ntwo"
		sum := fmt.Sprintf("%x", sha256.Sum256([]byte(data)))
		if r.URL.Query().Get("path") == "broken" {
			sum = "bad"
		}
		if err := json.NewEncoder(w).Encode(lanternclient.ReadChunk{Content: data, Length: 7, Total: 7, EOF: true, SHA256: sum, Entry: &lanternclient.FileEntry{Size: 7}}); err != nil {
			t.Error(err)
		}
	}))
	defer srv.Close()
	c := lanternclient.New(srv.URL, "")
	for mode, value := range map[string]any{"head": float64(1), "tail": 1, "lines": "2-2"} {
		args := map[string]any{"device": "desktop", "path": "file", mode: value}
		out, err := callTool(t.Context(), c, "read", args)
		got, ok := out.(lineread.Result)
		want := "two"
		if mode == "head" {
			want = "one\n"
		}
		if err != nil || !ok || got.Content != want {
			t.Fatalf("%s: %+v %v", mode, out, err)
		}
		args["offset"] = 0
		if _, err := callTool(t.Context(), c, "read", args); err == nil {
			t.Fatal("mixed byte and line selectors accepted")
		}
	}
	for _, args := range []map[string]any{
		{"device": "desktop", "path": "file", "line": "3-5"},
		{"device": "desktop", "path": "file", "head": 1.5},
		{"device": "desktop", "path": "file", "tail": nil},
		{"device": "desktop", "path": "broken", "head": 1},
	} {
		if _, err := callTool(t.Context(), c, "read", args); err == nil {
			t.Fatalf("accepted %v", args)
		}
	}
}
