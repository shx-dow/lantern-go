package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/shx-dow/lantern-go/internal/daemon"
	"github.com/shx-dow/lantern-go/pkg/lanternclient"
)

func loadSetupConfig(t *testing.T, path string) daemon.ConfigFile {
	t.Helper()
	cfg, err := daemon.LoadConfigFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func setHome(t *testing.T, home string) {
	t.Helper()
	// USERPROFILE is what os.UserHomeDir reads on Windows.
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
}

func TestSetupWritesConfigFromFlags(t *testing.T) {
	share := filepath.Join(t.TempDir(), "share")
	path := filepath.Join(t.TempDir(), "config", "lanternd.json")

	var out bytes.Buffer
	err := runSetupContext(t.Context(), []string{
		"--config-only",
		"--config", path,
		"--device-name", "laptop",
		"--shared-dirs", share,
	}, strings.NewReader(""), &out)
	if err != nil {
		t.Fatal(err)
	}

	cfg := loadSetupConfig(t, path)
	if cfg.DeviceName != "laptop" {
		t.Errorf("device_name = %q", cfg.DeviceName)
	}
	if !slices.Equal(cfg.SharedDirs, []string{share}) {
		t.Errorf("shared_dirs = %v, want [%s]", cfg.SharedDirs, share)
	}
	if _, err := os.Stat(share); err != nil {
		t.Errorf("shared directory was not created: %v", err)
	}
	// The point of the file is that the daemon reads it: resolve it the way
	// the daemon will and check the values survive.
	resolved := daemon.Resolve(cfg, daemon.Flags{P2PPort: -1, DefaultTTL: -1, LAN: true})
	if resolved.DeviceName != "laptop" || !slices.Equal(resolved.SharedDirs, []string{share}) {
		t.Errorf("daemon would resolve %+v, want name laptop and share %s", resolved, share)
	}
	if want := "wrote " + path; !strings.Contains(out.String(), want) {
		t.Errorf("output does not say where the config went:\n%s", out.String())
	}
	// A custom path has to appear in the command that reads it back.
	for _, command := range []string{"lantern service install --config ", "lantern daemon --config "} {
		if !strings.Contains(out.String(), command) {
			t.Errorf("output is missing %q:\n%s", command, out.String())
		}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, unset := range []string{`"addr"`, `"p2p_port"`, `"data_dir"`} {
		if strings.Contains(string(data), unset) {
			t.Errorf("written config has an unset field %s:\n%s", unset, data)
		}
	}
	for _, want := range []string{"lantern service install", "lantern daemon", "lantern doctor", "--allow-writes"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output is missing %q:\n%s", want, out.String())
		}
	}
}

func TestSetupPromptsForMissingValues(t *testing.T) {
	share := filepath.Join(t.TempDir(), "notes")
	path := filepath.Join(t.TempDir(), "lanternd.json")

	var out bytes.Buffer
	if err := runSetupContext(t.Context(), []string{"--config-only", "--config", path}, strings.NewReader("desk\n"+share+"\n"), &out); err != nil {
		t.Fatal(err)
	}

	cfg := loadSetupConfig(t, path)
	if cfg.DeviceName != "desk" {
		t.Errorf("device_name = %q, want the typed name", cfg.DeviceName)
	}
	if !slices.Equal(cfg.SharedDirs, []string{share}) {
		t.Errorf("shared_dirs = %v", cfg.SharedDirs)
	}
	if !strings.Contains(out.String(), "Device name [") || !strings.Contains(out.String(), "Shared directories [") {
		t.Errorf("the prompts were not shown:\n%s", out.String())
	}
}

func TestSetupAcceptsTheDefaults(t *testing.T) {
	home := t.TempDir()
	setHome(t, home)
	path := filepath.Join(t.TempDir(), "lanternd.json")

	var out bytes.Buffer
	if err := runSetupContext(t.Context(), []string{"--config-only", "--config", path}, strings.NewReader("\n\n"), &out); err != nil {
		t.Fatal(err)
	}

	cfg := loadSetupConfig(t, path)
	hostname, _ := os.Hostname()
	if cfg.DeviceName != hostname {
		t.Errorf("device_name = %q, want the hostname %q", cfg.DeviceName, hostname)
	}
	wantDir := filepath.Join(home, "Share")
	if !slices.Equal(cfg.SharedDirs, []string{wantDir}) {
		t.Errorf("shared_dirs = %v, want [%s]", cfg.SharedDirs, wantDir)
	}
	if _, err := os.Stat(wantDir); err != nil {
		t.Errorf("the default shared directory was not created: %v", err)
	}
}

func TestSetupExpandsHomeAndDropsDuplicates(t *testing.T) {
	home := t.TempDir()
	setHome(t, home)
	path := filepath.Join(t.TempDir(), "lanternd.json")

	if err := runSetupContext(t.Context(), []string{
		"--config-only",
		"--config", path,
		"--device-name", "laptop",
		"--shared-dirs", "~/Docs,~/Music,~/Docs",
	}, strings.NewReader(""), io.Discard); err != nil {
		t.Fatal(err)
	}

	cfg := loadSetupConfig(t, path)
	want := []string{filepath.Join(home, "Docs"), filepath.Join(home, "Music")}
	if !slices.Equal(cfg.SharedDirs, want) {
		t.Errorf("shared_dirs = %v, want %v", cfg.SharedDirs, want)
	}
	for _, dir := range want {
		if _, err := os.Stat(dir); err != nil {
			t.Errorf("%s was not created: %v", dir, err)
		}
	}
}

func TestSetupRefusesToReplaceConfigWithoutForce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lanternd.json")
	original := []byte(`{"device_name":"keep"}`)
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}

	err := runSetupContext(t.Context(), []string{
		"--config-only",
		"--config", path,
		"--device-name", "replacement",
		"--shared-dirs", t.TempDir(),
	}, strings.NewReader(""), io.Discard)
	if err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("err = %v, want a refusal naming the existing file", err)
	}
	data, readErr := os.ReadFile(path)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if !bytes.Equal(data, original) {
		t.Errorf("refused setup changed the file:\n%s", data)
	}
}

func TestSetupForceReplacesTheConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lanternd.json")
	if err := os.WriteFile(path, []byte(`{"device_name":"old"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	share := t.TempDir()

	if err := runSetupContext(t.Context(), []string{
		"--config-only",
		"--config", path,
		"--force",
		"--device-name", "new",
		"--shared-dirs", share,
	}, strings.NewReader(""), io.Discard); err != nil {
		t.Fatal(err)
	}

	cfg := loadSetupConfig(t, path)
	if cfg.DeviceName != "new" || !slices.Equal(cfg.SharedDirs, []string{share}) {
		t.Errorf("config was not replaced: %+v", cfg)
	}
}

func TestSetupForceKeepsOtherSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lanternd.json")
	share := filepath.Join(t.TempDir(), "shared, archive")
	lanOnly := false
	existing := daemon.ConfigFile{
		DeviceName:        "keep",
		SharedDirs:        []string{share},
		P2PPort:           41002,
		LANOnly:           &lanOnly,
		BootstrapPeers:    []string{"/ip4/9.9.9.9/tcp/4001/p2p/QmZ"},
		PeerAddrs:         []string{"/ip4/10.0.0.2/tcp/41002/p2p/QmY"},
		DefaultTTLSeconds: 3600,
	}
	if err := daemon.WriteConfigFile(path, existing); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if err := runSetupContext(t.Context(), []string{"--config-only", "--config", path, "--force"}, strings.NewReader("\n\n"), &out); err != nil {
		t.Fatal(err)
	}

	// The prompts offer the stored values, not the host defaults.
	if !strings.Contains(out.String(), "Device name [keep]") {
		t.Errorf("the device name prompt did not offer the stored name:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "Shared directories ["+share+"]") {
		t.Errorf("the shared-dir prompt did not offer the stored directories:\n%s", out.String())
	}

	cfg := loadSetupConfig(t, path)
	if cfg.DeviceName != "keep" || !slices.Equal(cfg.SharedDirs, []string{share}) {
		t.Errorf("setup changed the values it was only asked to confirm: %+v", cfg)
	}
	if cfg.P2PPort != existing.P2PPort {
		t.Errorf("p2p_port = %d after a rerun, want %d", cfg.P2PPort, existing.P2PPort)
	}
	if cfg.LANOnly == nil || *cfg.LANOnly != lanOnly {
		t.Errorf("lan_only = %v after a rerun, want %v", cfg.LANOnly, lanOnly)
	}
	if !slices.Equal(cfg.BootstrapPeers, existing.BootstrapPeers) {
		t.Errorf("bootstrap_peers = %v after a rerun", cfg.BootstrapPeers)
	}
	if !slices.Equal(cfg.PeerAddrs, existing.PeerAddrs) {
		t.Errorf("peer_addrs = %v after a rerun", cfg.PeerAddrs)
	}
	if cfg.DefaultTTLSeconds != existing.DefaultTTLSeconds {
		t.Errorf("default_ttl_seconds = %d after a rerun", cfg.DefaultTTLSeconds)
	}
}

func TestSetupForceRefusesMalformedConfigAndPreservesIt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lanternd.json")
	original := []byte("{nope")
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}

	err := runSetupContext(t.Context(), []string{
		"--config-only",
		"--config", path,
		"--force",
		"--device-name", "replacement",
		"--shared-dirs", t.TempDir(),
	}, strings.NewReader(""), io.Discard)
	if err == nil {
		t.Fatal("setup --force accepted a malformed config")
	}
	want := "Back up " + path + " privately, repair the JSON in the original file, then rerun setup"
	if !strings.Contains(err.Error(), want) {
		t.Errorf("err = %q, want recovery advice %q", err, want)
	}
	data, readErr := os.ReadFile(path)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if !bytes.Equal(data, original) {
		t.Errorf("failed forced setup changed the file from %q to %q", original, data)
	}
}

func TestSetupUsesTheDefaultConfigPath(t *testing.T) {
	home := t.TempDir()
	setHome(t, home)
	// The path is platform-specific; set each root so the test writes into the
	// temp directory rather than the real user profile.
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	t.Setenv("APPDATA", filepath.Join(home, "appdata"))

	var out bytes.Buffer
	if err := runSetupContext(t.Context(), []string{
		"--config-only",
		"--device-name", "laptop",
		"--shared-dirs", filepath.Join(home, "share"),
	}, strings.NewReader(""), &out); err != nil {
		t.Fatal(err)
	}

	path := daemon.DefaultConfigPath()
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("config was not written to the default path %s: %v", path, err)
	}
	// The default path needs no --config on the daemon command.
	if strings.Contains(out.String(), "--config") {
		t.Errorf("default-path output asks for --config:\n%s", out.String())
	}
}

func TestSetupRejectsArgumentsItCannotUse(t *testing.T) {
	for _, args := range [][]string{
		{"extra"},
		{"--config", filepath.Join(t.TempDir(), "c.json"), "--device-name", "n", "--shared-dirs", ","},
		{"--not-a-flag"},
	} {
		if err := runSetupContext(t.Context(), append([]string{"--config-only"}, args...), strings.NewReader(""), io.Discard); err == nil {
			t.Errorf("setup(%v) accepted arguments it should refuse", args)
		}
	}
}

func TestSetupDefaultsToCheckingTheRunningDaemon(t *testing.T) {
	root := t.TempDir()
	setHome(t, root)
	t.Setenv("XDG_CONFIG_HOME", root)
	t.Setenv("APPDATA", root)
	config := filepath.Join(root, "lanternd.json")
	const token = "setup-test-token"
	if err := os.WriteFile(daemon.TokenPath(root), []byte(token), 0o600); err != nil {
		t.Fatal(err)
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/status" || r.Header.Get("Authorization") != "Bearer "+token {
			http.Error(w, "expected authenticated status request", http.StatusUnauthorized)
			return
		}
		if err := json.NewEncoder(w).Encode(lanternclient.Status{PeerID: "running-peer", StateDir: root}); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()
	if err := daemon.WriteConfigFile(config, daemon.ConfigFile{
		Addr: strings.TrimPrefix(server.URL, "http://"), DataDir: root, P2PPort: 41501,
	}); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(config)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		var out bytes.Buffer
		if err := runSetupContext(t.Context(), []string{"--config", config, "--json"}, strings.NewReader(""), &out); err != nil {
			t.Fatalf("setup: %v; output: %s", err, &out)
		}
		var result struct {
			Ready  bool                 `json:"daemon_ready"`
			Daemon lanternclient.Status `json:"daemon"`
		}
		if err := json.Unmarshal(out.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if !result.Ready || result.Daemon.PeerID != "running-peer" {
			t.Fatalf("unexpected setup result: %s", &out)
		}
	}
	after, err := os.ReadFile(config)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("setup rewrote the existing daemon config")
	}
}
