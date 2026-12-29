package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/shx-dow/lantern-go/internal/mcpserver"
)

func TestClientEntryRoundTrip(t *testing.T) {
	entry := mcpserver.ServerEntry{Command: "/local/lantern", Args: []string{"mcp"}, Env: map[string]string{"TOKEN_FILE": "local path"}}
	for _, client := range []string{"claude", "cursor", "opencode", "codex"} {
		t.Run(client, func(t *testing.T) {
			original := []byte(`{"other":9007199254740993,"mcpServers":{"keep":{"command":"other"}},"mcp":{"keep":{"enabled":true}}}`)
			if client == "codex" {
				original = []byte("# keep\r\n[mcp_servers.keep]\r\ncommand = 'other'\r\n")
			}
			saved, err := editClient(client, original, entry, false)
			if err != nil || !bytes.Contains(saved, []byte("lantern")) {
				t.Fatalf("add: %s %v", saved, err)
			}
			if next, err := editClient(client, saved, entry, false); err != nil || next != nil {
				t.Fatalf("repeat: %s %v", next, err)
			}
			changed := entry
			changed.Command = "/different"
			if _, err := editClient(client, saved, changed, true); !errors.Is(err, errClientConflict) {
				t.Fatalf("removed different entry: %v", err)
			}
			removed, err := editClient(client, saved, entry, true)
			if err != nil || bytes.Contains(removed, []byte("lantern")) || !bytes.Contains(removed, []byte("keep")) {
				t.Fatalf("remove: %s %v", removed, err)
			}
			if client == "codex" {
				if !bytes.Equal(removed, original) {
					t.Fatalf("changed original TOML: %q", removed)
				}
			} else if !bytes.Contains(removed, []byte("9007199254740993")) {
				t.Fatal("lost unrelated integer precision")
			}
		})
	}
}

func TestClientRejectsDuplicateKeys(t *testing.T) {
	for _, data := range []string{
		`{"mcpServers":{},"mcpServers":{}}`,
		`{"mcpServers":{"lantern":{"command":"other","command":"lantern","args":["mcp"]}}}`,
	} {
		if _, err := editClient("claude", []byte(data), mcpserver.ServerEntry{Command: "lantern", Args: []string{"mcp"}}, true); err == nil {
			t.Fatalf("accepted %s", data)
		}
	}
}

func TestConnectPreviewAndConfirmation(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CODEX_HOME", dir)
	t.Setenv("LANTERND_URL", "")
	path := filepath.Join(dir, "config.toml")
	for _, tc := range []struct {
		dry   bool
		input string
	}{{true, "y\n"}, {false, "n\n"}, {false, ""}} {
		var out bytes.Buffer
		if err := manageClient(t.Context(), "codex", false, tc.dry, strings.NewReader(tc.input), &out); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("unexpected write: %v", err)
		}
	}
	var out bytes.Buffer
	if err := manageClient(t.Context(), "codex", false, false, strings.NewReader("y\n"), &out); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(path); err != nil || !bytes.Contains(data, []byte("[mcp_servers.lantern]")) {
		t.Fatalf("missing entry: %v", err)
	}
}
