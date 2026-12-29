package bench

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCreateProfileIsolation(t *testing.T) {
	root := t.TempDir()
	p1, err := createProfile(root, "node-a")
	if err != nil {
		t.Fatalf("createProfile: %v", err)
	}
	p2, err := createProfile(root, "node-b")
	if err != nil {
		t.Fatalf("createProfile second: %v", err)
	}
	if p1.Token == p2.Token || len(p1.Token) != 32 {
		t.Fatalf("tokens not unique 32-hex: %q / %q", p1.Token, p2.Token)
	}
	for _, dir := range []string{p1.Root, p1.DataDir, filepath.Dir(p1.ConfigPath), p1.Home, p1.AppData, p1.LocalAppData, p1.XDGConfig, p1.XDGData, p1.XDGCache, p1.Temp, p1.WorkDir, filepath.Dir(p1.LogPath)} {
		if !pathWithinRoot(dir, root) {
			t.Fatalf("profile directory %s escapes root %s", dir, root)
		}
		info, err := os.Stat(dir)
		if err != nil || !info.IsDir() {
			t.Fatalf("profile directory %s missing: info=%v err=%v", dir, info, err)
		}
	}
}

func TestBuildDaemonArgs(t *testing.T) {
	p, err := createProfile(t.TempDir(), "node")
	if err != nil {
		t.Fatalf("createProfile: %v", err)
	}
	args := buildDaemonArgs(p, nodeSpec{
		Name:         "server",
		DeviceName:   "bench-device",
		SharedDirs:   []string{"/tmp/a", "/tmp/b"},
		WritableDirs: []string{"/tmp/w"},
		AllowWrites:  true,
		Peers:        []string{"/ip4/127.0.0.1/tcp/1/p2p/peer-a", "/ip4/127.0.0.1/tcp/2/p2p/peer-b"},
	})
	if len(args) < 2 || args[0] != "daemon" {
		t.Fatalf("args = %v, want daemon subcommand", args)
	}
	checks := map[string]string{
		"--config":        p.ConfigPath,
		"--data-dir":      p.DataDir,
		"--addr":          "127.0.0.1:0",
		"--p2p-port":      "0",
		"--bootstrap":     "none",
		"--device-name":   "bench-device",
		"--token":         p.Token,
		"--shared-dirs":   "/tmp/a,/tmp/b",
		"--writable-dirs": "/tmp/w",
		"--peer":          "/ip4/127.0.0.1/tcp/1/p2p/peer-a,/ip4/127.0.0.1/tcp/2/p2p/peer-b",
	}
	for flag, want := range checks {
		if got := argValue(args, flag); got != want {
			t.Errorf("args %s = %q, want %q", flag, got, want)
		}
	}
	foundLan := false
	foundAllowWrites := false
	for _, arg := range args {
		if arg == "--lan=true" {
			foundLan = true
		}
		if arg == "--allow-writes" {
			foundAllowWrites = true
		}
	}
	if !foundLan || !foundAllowWrites {
		t.Fatalf("missing --lan=true or --allow-writes in %v", args)
	}

	// Defaults omit optional flags and fall back to the node name.
	minimal := buildDaemonArgs(p, nodeSpec{Name: "just-name"})
	if got := argValue(minimal, "--device-name"); got != "just-name" {
		t.Fatalf("default device name = %q", got)
	}
	for _, flag := range []string{"--shared-dirs", "--writable-dirs", "--peer"} {
		if got := argValue(minimal, flag); got != "" {
			t.Fatalf("minimal args unexpectedly contain %s=%q", flag, got)
		}
	}
	for _, arg := range minimal {
		if arg == "--allow-writes" {
			t.Fatal("minimal args unexpectedly contain --allow-writes")
		}
	}
}

func TestBuildDaemonEnvIsolation(t *testing.T) {
	root := t.TempDir()
	p, err := createProfile(root, "node")
	if err != nil {
		t.Fatalf("createProfile: %v", err)
	}
	t.Setenv("LANTERN_TOKEN", "host-secret-token")
	t.Setenv("LANTERND_STATE_DIR", "/host/state")
	t.Setenv("HOME", "/host/home")
	t.Setenv("USERPROFILE", "/host/profile")
	t.Setenv("APPDATA", "/host/appdata")
	t.Setenv("LOCALAPPDATA", "/host/localappdata")
	t.Setenv("TMP", "/host/tmp")
	t.Setenv("TEMP", "/host/temp")
	t.Setenv("TMPDIR", "/host/tmpdir")
	t.Setenv("XDG_CONFIG_HOME", "/host/xdg-config")
	t.Setenv("XDG_DATA_HOME", "/host/xdg-data")
	t.Setenv("XDG_CACHE_HOME", "/host/xdg-cache")
	t.Setenv("BENCH_TEST_SENTINEL", "keep-me")

	env := buildDaemonEnv(p)
	got := envMap(env)
	if got["BENCH_TEST_SENTINEL"] != "keep-me" {
		t.Fatalf("unrelated host env was not preserved: %q", got["BENCH_TEST_SENTINEL"])
	}
	for _, key := range []string{"LANTERN_TOKEN", "LANTERND_STATE_DIR"} {
		if _, ok := got[key]; ok {
			t.Fatalf("host env leaked %s", key)
		}
	}
	wants := map[string]string{
		"HOME":            p.Home,
		"USERPROFILE":     p.Home,
		"APPDATA":         p.AppData,
		"LOCALAPPDATA":    p.LocalAppData,
		"XDG_CONFIG_HOME": p.XDGConfig,
		"XDG_DATA_HOME":   p.XDGData,
		"XDG_CACHE_HOME":  p.XDGCache,
		"TMP":             p.Temp,
		"TEMP":            p.Temp,
		"TMPDIR":          p.Temp,
	}
	for key, want := range wants {
		if got[key] != want {
			t.Errorf("env %s = %q, want %q", key, got[key], want)
		}
	}
	// No duplicate keys after case-insensitive replacement.
	seen := make(map[string]int)
	for _, kv := range env {
		key, _, ok := strings.Cut(kv, "=")
		if !ok {
			t.Fatalf("malformed env entry %q", kv)
		}
		seen[strings.ToUpper(key)]++
	}
	for key, count := range seen {
		if count != 1 {
			t.Errorf("env key %s appears %d times", key, count)
		}
	}
}

func TestParseListeningAddr(t *testing.T) {
	cases := []struct {
		name string
		logs string
		want string
	}{
		{"valid", "noise\nlantern daemon listening on http://127.0.0.1:43782\nmore\n", "127.0.0.1:43782"},
		{"valid with spaces", "lantern daemon listening on http://127.0.0.1:5555 rest", "127.0.0.1:5555"},
		{"alpha.8", "lantern daemon listening on http://127.0.0.1:5555/ui (lan_only=true)", "127.0.0.1:5555"},
		{"missing marker", "lantern daemon starting\n", ""},
		{"no port", "lantern daemon listening on http://127.0.0.1\n", ""},
		{"empty addr", "lantern daemon listening on http:// rest", ""},
		{"marker at end", "lantern daemon listening on http://", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := parseListeningAddr(tc.logs); got != tc.want {
				t.Fatalf("parseListeningAddr = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestStaticPeerMultiaddr(t *testing.T) {
	st := Status{
		PeerID: "peer-1",
		Addrs: []string{
			"/ip4/192.168.1.9/tcp/4001",
			"/ip4/127.0.0.1/tcp/4002",
		},
	}
	got, err := staticPeerMultiaddr(st)
	if err != nil {
		t.Fatalf("staticPeerMultiaddr: %v", err)
	}
	if got != "/ip4/127.0.0.1/tcp/4002/p2p/peer-1" {
		t.Fatalf("multiaddr = %q, want loopback preferred", got)
	}
	st.Addrs = []string{
		"/ip4/10.0.0.2/tcp/4003/p2p-circuit",
		"/ip4/10.0.0.2/tcp/4001/",
	}
	got, err = staticPeerMultiaddr(st)
	if err != nil {
		t.Fatalf("staticPeerMultiaddr fallback: %v", err)
	}
	if got != "/ip4/10.0.0.2/tcp/4001/p2p/peer-1" {
		t.Fatalf("fallback multiaddr = %q", got)
	}
	st.Addrs = []string{"/ip4/10.0.0.2/udp/4001/quic"}
	got, err = staticPeerMultiaddr(st)
	if err != nil || got != "/ip4/10.0.0.2/udp/4001/quic/p2p/peer-1" {
		t.Fatalf("last-resort multiaddr = %q, err=%v", got, err)
	}
	if _, err := staticPeerMultiaddr(Status{Addrs: []string{"/ip4/127.0.0.1/tcp/1"}}); err == nil {
		t.Fatal("missing peer ID should fail")
	}
	if _, err := staticPeerMultiaddr(Status{PeerID: "peer-1"}); err == nil {
		t.Fatal("missing addresses should fail")
	}
}

func TestLogSinkAndTailString(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "daemon.log")
	sink, err := newLogSink(logPath)
	if err != nil {
		t.Fatalf("newLogSink: %v", err)
	}
	if _, err := sink.Write([]byte("first line\n")); err != nil {
		t.Fatalf("sink write: %v", err)
	}
	if _, err := sink.Write([]byte("second line\n")); err != nil {
		t.Fatalf("sink second write: %v", err)
	}
	if sink.String() != "first line\nsecond line\n" {
		t.Fatalf("sink memory = %q", sink.String())
	}
	if err := sink.Close(); err != nil {
		t.Fatalf("sink close: %v", err)
	}
	if err := sink.Close(); err != nil {
		t.Fatalf("sink second close: %v", err)
	}
	raw, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read log file: %v", err)
	}
	if string(raw) != "first line\nsecond line\n" {
		t.Fatalf("log file = %q", raw)
	}
	if _, err := newLogSink(filepath.Join(dir, "missing", "daemon.log")); err == nil {
		t.Fatal("newLogSink in missing directory should fail")
	}

	if got := tailString("abcdef", 3); got != "def" {
		t.Fatalf("tailString = %q", got)
	}
	if got := tailString("abc", 10); got != "abc" {
		t.Fatalf("tailString short = %q", got)
	}
	if got := tailString("", 10); got != "" {
		t.Fatalf("tailString empty = %q", got)
	}
}

func TestStartNodeSetupValidation(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	env := &scenarioEnv{
		ctx:      ctx,
		cfg:      DefaultConfig(),
		name:     "setup",
		dir:      dir,
		launcher: newFakeLauncher(),
	}
	if _, err := env.startNode(ctx, nodeSpec{}); err == nil {
		t.Fatal("empty node name should fail")
	} else {
		var se *scenarioError
		if !errors.As(err, &se) || se.Stage != "setup" || se.Kind != FailSetup {
			t.Fatalf("startNode empty name error = %+v", se)
		}
	}
}

func TestLogSinkFlood(t *testing.T) {
	path := filepath.Join(t.TempDir(), "daemon.log")
	s, err := newLogSink(path)
	if err != nil {
		t.Fatal(err)
	}
	flood := strings.Repeat("0123456789", 5000)
	stream := flood + "\n" + listeningMarker + "127.0.0.1:43782 (lan_only=true)\n" + flood
	for _, chunk := range []string{stream, "last message\n"} {
		if n, err := s.Write([]byte(chunk)); err != nil || n != len(chunk) {
			t.Fatalf("Write = %d, %v", n, err)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	want := stream + "last message\n"
	if got := s.String(); got != tailString(want, 16<<10) {
		t.Fatalf("incorrect log tail (%d bytes)", len(got))
	}
	if got := s.listeningAddr(); got != "127.0.0.1:43782" {
		t.Fatalf("listener = %q", got)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != want {
		t.Fatalf("disk log = %d bytes, %v", len(data), err)
	}
}

func TestLogSinkSplitListener(t *testing.T) {
	line := listeningMarker + "127.0.0.1:43782\n"
	flood := strings.Repeat("x", 32<<10)
	for i := 1; i < len(line); i++ {
		var s logSink
		s.Write([]byte(flood + line[:i]))
		if got := s.listeningAddr(); got != "" {
			t.Fatalf("split %d captured incomplete listener %q", i, got)
		}
		s.Write([]byte(line[i:] + flood))
		if got := s.listeningAddr(); got != "127.0.0.1:43782" {
			t.Fatalf("split %d listener = %q", i, got)
		}
	}
}
