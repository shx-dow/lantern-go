package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestDaemonPathsFromCaller(t *testing.T) {
	binary := lanternBinary(t)
	caller, service := t.TempDir(), t.TempDir()
	for dir, value := range map[string]string{caller: "from shell", service: "from service"} {
		if err := os.WriteFile(filepath.Join(dir, "notes.md"), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name, field, want string
		args              []string
	}{
		{"push", "path", "notes.md", []string{"push", "laptop:backup/notes.md", "./notes.md"}},
		{"send", "path", "notes.md", []string{"send", "./notes.md"}},
		{"receive", "out_dir", "inbox", []string{"receive", "fixture", "./inbox"}},
		{"flag", "out_dir", "inbox", []string{"receive", "fixture", "--out", "./inbox"}},
		{"default", "out_dir", ".", []string{"receive", "fixture"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v1/transfers/test" {
					w.Write([]byte(`{"id":"test","state":"done"}`))
					return
				}
				var body map[string]any
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
					http.Error(w, "invalid", 400)
					return
				}
				path, _ := body[tc.field].(string)
				if !filepath.IsAbs(path) {
					path = filepath.Join(service, path)
				}
				if want := filepath.Join(caller, tc.want); path != want {
					t.Errorf("daemon resolved %q, want %q", path, want)
				}
				if tc.field == "path" {
					data, err := os.ReadFile(path)
					if err != nil || string(data) != "from shell" {
						t.Errorf("daemon read %q, err %v", data, err)
					}
				}
				w.WriteHeader(http.StatusCreated)
				w.Write([]byte(`{"id":"test"}`))
			}))
			defer server.Close()
			args := append([]string{"--daemon-url", server.URL, "--daemon-token", "fixture"}, tc.args...)
			cmd := exec.Command(binary, args...)
			cmd.Dir = caller
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%v: %s", err, out)
			}
		})
	}
}

func TestRemoteDaemonPathsUnchanged(t *testing.T) {
	opts := cliOptions{daemonURL: "https://daemon.example"}
	for _, path := range []string{"./notes.md", "../inbox", ".", "/srv/data"} {
		if got := opts.daemonPath(path); got != path {
			t.Errorf("daemonPath(%q) = %q", path, got)
		}
	}
}

func TestDaemonPathPreservesEmptySources(t *testing.T) {
	opts := cliOptions{daemonURL: "http://127.0.0.1:43792"}
	for _, path := range []string{"", " ", "\t"} {
		if got := opts.daemonPath(path); got != path {
			t.Errorf("daemonPath(%q) = %q", path, got)
		}
	}
}
