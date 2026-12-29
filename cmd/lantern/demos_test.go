package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/shx-dow/lantern-go/pkg/lanternclient"
)

// Exercise the landing page's sample outputs through the daemon-backed CLI.
// Supply arguments explicitly so the fixture can't invoke arbitrary commands.
func TestLandingDemos(t *testing.T) {
	raw, err := os.ReadFile("../../web/demos.json")
	if err != nil {
		t.Fatal(err)
	}
	var demos []struct {
		Steps []struct{ Command, Output string }
	}
	if err := json.Unmarshal(raw, &demos); err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	const note = "Demo starts at 3 PM."
	log := strings.Repeat("building\n", 41) + "ERROR No space left on device\n"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var response any
		switch r.URL.Path {
		case "/v1/peers/desktop/files":
			response = map[string]any{"files": []lanternclient.FileEntry{{Name: "sales-april.pdf"}, {Name: "sales-march.pdf"}}}
		case "/v1/peers/workstation/files":
			response = map[string]any{"files": []lanternclient.FileEntry{{Name: "build.log", Size: int64(len(log))}}}
		case "/v1/peers/workstation/read", "/v1/peers/laptop/read":
			content := map[string]string{"/logs/build.log": log, "notes.md": note}[r.URL.Query().Get("path")]
			size := int64(len(content))
			response = lanternclient.ReadChunk{Content: content, Length: size, Total: size, EOF: true, Entry: &lanternclient.FileEntry{Size: size}, SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(content)))}
		default:
			t.Errorf("unexpected request %s", r.URL)
			http.NotFound(w, r)
			return
		}
		if err := json.NewEncoder(w).Encode(response); err != nil {
			t.Error(err)
		}
	}))
	defer srv.Close()
	d := &fakeDaemon{Server: srv}
	examples := map[string][]string{
		`lantern find desktop:/reports "*april*.pdf"`: {"find", "desktop:/reports", "*april*.pdf"},
		`lantern grep workstation:/logs "ERROR"`:      {"grep", "workstation:/logs", "ERROR"},
		"lantern read laptop:notes.md --head 3":       {"read", "laptop:notes.md", "--head", "3"},
		"lantern get laptop:notes.md":                 {"get", "laptop:notes.md"},
	}
	for _, demo := range demos {
		for _, step := range demo.Steps {
			args, ok := examples[step.Command]
			if !ok {
				t.Fatalf("no fixture for %q", step.Command)
			}
			stdout, stderr, code := drive(t, d, args...)
			if code != 0 || stderr != "" || strings.TrimSpace(stdout) != step.Output {
				t.Errorf("%s: got %q, stderr %q, exit %d; page shows %q", step.Command, stdout, stderr, code, step.Output)
			}
			delete(examples, step.Command)
		}
	}
	if len(examples) > 0 {
		t.Errorf("missing demos: %v", examples)
	}
}
