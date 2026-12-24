package bench

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/multiformats/go-multiaddr"
)

func logLanStage(t *testing.T, stage string, d time.Duration) {
	t.Helper()
	t.Logf("stage=%s duration=%s", stage, d.Round(time.Millisecond))
}

func statusP2PPort(t *testing.T, node *daemonNode) int {
	t.Helper()
	ports := make(map[int]bool)
	for _, raw := range node.status.Addrs {
		addr, err := multiaddr.NewMultiaddr(raw)
		if err != nil {
			t.Fatalf("daemon %s status address %q is not a multiaddr: %v", node.name, raw, err)
		}
		for _, code := range []int{multiaddr.P_TCP, multiaddr.P_UDP} {
			value, err := addr.ValueForProtocol(code)
			if err != nil {
				continue
			}
			port, err := strconv.Atoi(value)
			if err != nil || port <= 0 {
				t.Fatalf("daemon %s status address %q has invalid port %q", node.name, raw, value)
			}
			ports[port] = true
		}
	}
	if len(ports) != 1 {
		t.Fatalf("daemon %s status addresses report ports %v, want one P2P port", node.name, ports)
	}
	for port := range ports {
		return port
	}
	return 0
}

func freeP2PPort(t *testing.T, avoid ...int) int {
	t.Helper()
	skip := make(map[int]bool, len(avoid))
	for _, port := range avoid {
		skip[port] = true
	}
	for attempt := 0; attempt < 32; attempt++ {
		tcpListener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("probe free loopback TCP port: %v", err)
		}
		port := tcpListener.Addr().(*net.TCPAddr).Port
		if skip[port] {
			_ = tcpListener.Close()
			continue
		}
		udpConn, err := net.ListenPacket("udp", fmt.Sprintf("127.0.0.1:%d", port))
		if err != nil {
			_ = tcpListener.Close()
			continue
		}
		_ = tcpListener.Close()
		_ = udpConn.Close()
		if !skip[port] {
			return port
		}
	}
	t.Fatal("could not find a free loopback port for both TCP and UDP")
	return 0
}

func trustAlias(t *testing.T, ctx context.Context, node *daemonNode, peerID string) string {
	t.Helper()
	entries, err := node.api.TrustList(ctx)
	if err != nil {
		t.Fatalf("list trust on %s: %v", node.name, err)
	}
	for _, entry := range entries {
		if entry.PeerID == peerID {
			return entry.Alias
		}
	}
	t.Fatalf("daemon %s has no trust entry for %s", node.name, peerID)
	return ""
}

// TestLANRegressionRealDaemon is an opt-in regression check against a real
// daemon binary. It runs two isolated profiles with no static peers:
// a late-joining client redeems an invitation without addresses,
// verifies a read, then the server departs and returns with the same identity
// on a new P2P port while the client retains its cached addresses. Only the
// HTTP API uses loopback; P2P listens on and discovers over the LAN interfaces.
func TestLANRegressionRealDaemon(t *testing.T) {
	binary := strings.TrimSpace(os.Getenv("LANTERN_BENCH_BINARY"))
	if binary == "" {
		t.Skip("set LANTERN_BENCH_BINARY to a lantern executable to run the real-daemon LAN regression")
	}
	absBinary, err := filepath.Abs(binary)
	if err != nil {
		t.Fatalf("resolve LANTERN_BENCH_BINARY: %v", err)
	}
	info, err := os.Stat(absBinary)
	if err != nil {
		t.Fatalf("stat LANTERN_BENCH_BINARY: %v", err)
	}
	if info.IsDir() {
		t.Fatalf("LANTERN_BENCH_BINARY is a directory, want an executable")
	}

	var idle time.Duration
	if raw := strings.TrimSpace(os.Getenv("LANTERN_BENCH_IDLE")); raw != "" {
		idle, err = time.ParseDuration(raw)
		if err != nil || idle < 0 {
			t.Fatalf("LANTERN_BENCH_IDLE must be a non-negative duration, got %q", raw)
		}
	}

	cfg := DefaultConfig()
	cfg.LanternBinary = absBinary
	cfg, err = normalizeConfig(cfg)
	if err != nil {
		t.Fatalf("normalize benchmark config: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), cfg.ScenarioTimeout+idle)
	defer cancel()

	workRoot := t.TempDir()
	env, err := newScenarioEnv(ctx, cfg, "lan_regression", workRoot, execLauncher{}, nil)
	if err != nil {
		t.Fatalf("create isolated scenario: %v", err)
	}
	t.Cleanup(func() {
		start := time.Now()
		if err := env.cleanup(); err != nil {
			t.Errorf("cleanup isolated profiles: %v", err)
		}
		logLanStage(t, "cleanup", time.Since(start))
	})

	shared := filepath.Join(env.dir, "server-shared")
	if err := ensureDir(shared, "setup"); err != nil {
		t.Fatal(err)
	}
	fixtureName := "lan-regression.bin"
	digest, err := makeFixture(filepath.Join(shared, fixtureName), cfg.SmallBytes, deriveSeed(cfg.Seed, "lan_regression", fixtureName))
	if err != nil {
		t.Fatal(err)
	}

	start := time.Now()
	server, err := env.startNode(ctx, nodeSpec{
		Name:       "server",
		DeviceName: "node-10",
		SharedDirs: []string{shared},
		P2PPort:    freeP2PPort(t),
	})
	if err != nil {
		t.Fatal(err)
	}
	logLanStage(t, "server_start", time.Since(start))

	start = time.Now()
	client, err := env.startNode(ctx, nodeSpec{Name: "client", DeviceName: "node-1"})
	if err != nil {
		t.Fatal(err)
	}
	logLanStage(t, "client_start", time.Since(start))

	if len(server.spec.Peers) != 0 || len(client.spec.Peers) != 0 {
		t.Fatal("LAN regression must start without static peer addresses")
	}
	oldServerID := server.status.PeerID
	if err := addTrust(ctx, client, oldServerID, "", "read"); err != nil {
		t.Fatal(err)
	}
	start = time.Now()
	discovered, _, err := waitForKnownAddresses(ctx, client, oldServerID, cfg.DiscoveryTimeout, cfg.PollInterval, "discovery")
	if err != nil {
		t.Fatal(err)
	}
	if discovered.KnownAddressCount() <= 0 {
		t.Fatal("late-joining client reported no learned addresses for the server")
	}
	logLanStage(t, "discovery", time.Since(start))

	pairStart := time.Now()
	pairCtx, pairCancel := withTimeout(ctx, cfg.PairingTimeout)
	invitation, err := server.api.PairInvite(pairCtx)
	if err != nil {
		pairCancel()
		t.Fatalf("mint invitation on server: %v", err)
	}
	if strings.TrimSpace(invitation.Invitation) == "" {
		pairCancel()
		t.Fatal("server returned an empty invitation")
	}
	res, err := client.api.PairRedeem(pairCtx, invitation.Invitation)
	pairCancel()
	if err != nil {
		t.Fatalf("redeem invitation without addresses: %v", err)
	}
	logLanStage(t, "pairing", time.Since(pairStart))
	if res.PeerID != oldServerID {
		t.Fatalf("pairing result peer_id = %q, want %q", res.PeerID, oldServerID)
	}
	if res.DeviceName != "node-10" {
		t.Fatalf("pairing result device_name = %q, want %q", res.DeviceName, "node-10")
	}
	if res.Tier != "read" {
		t.Fatalf("pairing result tier = %q, want %q", res.Tier, "read")
	}
	if err := requireTrusted(ctx, client, oldServerID, "read"); err != nil {
		t.Fatal(err)
	}
	if err := requireTrusted(ctx, server, client.status.PeerID, "read"); err != nil {
		t.Fatal(err)
	}
	if alias := trustAlias(t, ctx, client, oldServerID); alias != "node-10" {
		t.Fatalf("client alias for server = %q, want %q", alias, "node-10")
	}
	if alias := trustAlias(t, ctx, server, client.status.PeerID); alias != "node-1" {
		t.Fatalf("server alias for client = %q, want %q", alias, "node-1")
	}

	start = time.Now()
	downloadCtx, downloadCancel := withTimeout(ctx, cfg.DiscoveryTimeout)
	_, _, err = downloadVerified(downloadCtx, client, server, filepath.Join(shared, fixtureName), filepath.Join(env.dir, "out", "before"), digest, cfg.SmallBytes, true)
	downloadCancel()
	if err != nil {
		t.Fatal(err)
	}
	logLanStage(t, "download_before", time.Since(start))

	preRestart, _, err := waitForKnownAddresses(ctx, client, oldServerID, cfg.DiscoveryTimeout, cfg.PollInterval, "discovery")
	if err != nil {
		t.Fatal(err)
	}
	preRestartBaseline := preRestart.KnownAddressCount()
	if preRestartBaseline <= 0 {
		t.Fatal("client reported no cached addresses before restart")
	}
	oldPort := statusP2PPort(t, server)
	oldProfile := server.profile
	newPort := freeP2PPort(t, oldPort)
	if newPort == oldPort {
		t.Fatalf("selected P2P port %d equals the old port", newPort)
	}

	start = time.Now()
	restarted, err := env.restartNode(ctx, server, nodeSpec{
		Name:       "server",
		DeviceName: "node-10",
		SharedDirs: []string{shared},
		P2PPort:    newPort,
	})
	if err != nil {
		t.Fatal(err)
	}
	logLanStage(t, "restart", time.Since(start))
	if !server.exited() {
		t.Fatal("old server process still running after restart")
	}
	if restarted.profile != oldProfile {
		t.Fatal("restart did not reuse the original isolated profile")
	}
	if restarted.profile.Token != oldProfile.Token ||
		!samePath(restarted.profile.DataDir, oldProfile.DataDir) ||
		!samePath(restarted.profile.ConfigPath, oldProfile.ConfigPath) ||
		!samePath(restarted.profile.WorkDir, oldProfile.WorkDir) {
		t.Fatal("restart changed profile paths or token")
	}
	if restarted.status.PeerID != oldServerID {
		t.Fatalf("restarted server peer_id = %q, want %q", restarted.status.PeerID, oldServerID)
	}
	if restarted.status.DeviceName != "node-10" {
		t.Fatalf("restarted server device_name = %q, want %q", restarted.status.DeviceName, "node-10")
	}
	if !samePath(restarted.status.StateDir, oldProfile.DataDir) {
		t.Fatalf("restarted state_dir = %q, want %q", restarted.status.StateDir, oldProfile.DataDir)
	}
	if len(restarted.status.SharedDirs) != 1 || !samePath(restarted.status.SharedDirs[0], shared) {
		t.Fatalf("restarted shared_dirs = %v, want [%s]", restarted.status.SharedDirs, shared)
	}
	if restarted.status.P2PPort != newPort {
		t.Fatalf("restarted status p2p_port = %d, want %d", restarted.status.P2PPort, newPort)
	}
	if got := statusP2PPort(t, restarted); got != newPort {
		t.Fatalf("restarted listen port = %d, want %d", got, newPort)
	}

	start = time.Now()
	fresh, _, err := waitForKnownAddressesAbove(ctx, client, oldServerID, preRestartBaseline, cfg.DiscoveryTimeout, cfg.PollInterval, "discovery")
	if err != nil {
		t.Fatal(err)
	}
	if fresh.KnownAddressCount() <= preRestartBaseline {
		t.Fatalf("client known addresses = %d, want more than pre-restart %d", fresh.KnownAddressCount(), preRestartBaseline)
	}
	logLanStage(t, "restart_discovery", time.Since(start))

	if idle > 0 {
		start = time.Now()
		if err := sleepCtx(ctx, idle); err != nil {
			t.Fatalf("idle wait: %v", err)
		}
		logLanStage(t, "idle", time.Since(start))

		start = time.Now()
		devices, err := client.api.Devices(ctx)
		if err != nil {
			t.Fatalf("list devices after idle: %v", err)
		}
		listed := false
		for _, device := range devices {
			if device.PeerID != oldServerID {
				continue
			}
			listed = true
			if device.KnownAddressCount() <= 0 {
				t.Fatal("client reported no known addresses for restarted server after idle")
			}
		}
		if !listed {
			t.Fatal("client no longer lists the paired server after idle")
		}
		logLanStage(t, "post_idle_devices", time.Since(start))
	}

	start = time.Now()
	downloadCtx, downloadCancel = withTimeout(ctx, cfg.DiscoveryTimeout)
	_, _, err = downloadVerified(downloadCtx, client, restarted, filepath.Join(shared, fixtureName), filepath.Join(env.dir, "out", "after"), digest, cfg.SmallBytes, true)
	downloadCancel()
	if err != nil {
		t.Fatal(err)
	}
	logLanStage(t, "download_after", time.Since(start))
	if restarted.status.PeerID != oldServerID {
		t.Fatal("server identity changed during regression run")
	}
}

func TestRestartNodeReusesProfile(t *testing.T) {
	launcher := newFakeLauncher()
	t.Cleanup(launcher.Close)
	cfg := newTestConfig(launcher)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	env, err := newScenarioEnv(ctx, cfg, "restart", t.TempDir(), launcher, nil)
	if err != nil {
		t.Fatalf("newScenarioEnv: %v", err)
	}
	t.Cleanup(func() {
		if err := env.cleanup(); err != nil {
			t.Errorf("cleanup: %v", err)
		}
	})

	shared := filepath.Join(env.dir, "shared")
	if err := os.MkdirAll(shared, 0o755); err != nil {
		t.Fatal(err)
	}
	old, err := env.startNode(ctx, nodeSpec{Name: "server", DeviceName: "node-10", SharedDirs: []string{shared}})
	if err != nil {
		t.Fatalf("startNode: %v", err)
	}
	oldPort := statusP2PPort(t, old)
	if oldPort <= 0 {
		t.Fatalf("old listen port = %d", oldPort)
	}
	oldNodes := launcher.Nodes()
	if len(oldNodes) != 1 {
		t.Fatalf("launcher nodes = %d, want 1", len(oldNodes))
	}
	oldFake := oldNodes[0]
	newPort := freeP2PPort(t, oldPort)

	restarted, err := env.restartNode(ctx, old, nodeSpec{
		Name:       "server",
		DeviceName: "node-10",
		SharedDirs: []string{shared},
		P2PPort:    newPort,
	})
	if err != nil {
		t.Fatalf("restartNode: %v", err)
	}
	if !old.exited() {
		t.Fatal("old fake process still running after restart")
	}
	if restarted.profile != old.profile {
		t.Fatal("restart did not reuse the original profile pointer")
	}
	if restarted.profile.Token != oldFake.token ||
		restarted.profile.DataDir != oldFake.dataDir ||
		restarted.profile.ConfigPath != oldFake.configPath ||
		restarted.profile.WorkDir != old.profile.WorkDir {
		t.Fatal("restart changed profile identity, config, or work directory")
	}
	if restarted.status.PeerID != old.status.PeerID {
		t.Fatalf("restarted peer_id = %q, want %q", restarted.status.PeerID, old.status.PeerID)
	}
	if restarted.status.P2PPort != newPort || statusP2PPort(t, restarted) != newPort {
		t.Fatalf("restarted ports: status=%d addrs=%d, want %d", restarted.status.P2PPort, statusP2PPort(t, restarted), newPort)
	}

	nodes := launcher.Nodes()
	if len(nodes) != 2 {
		t.Fatalf("launcher nodes = %d, want 2", len(nodes))
	}
	newFake := nodes[1]
	if newFake.peerID != oldFake.peerID {
		t.Fatalf("restart changed fake peer ID: %q -> %q", oldFake.peerID, newFake.peerID)
	}
	if newFake.token != oldFake.token || newFake.configPath != oldFake.configPath || newFake.dataDir != oldFake.dataDir {
		t.Fatal("restart changed fake token, config, or data directory")
	}
	if newFake.deviceName != "node-10" || newFake.p2pPort != newPort {
		t.Fatalf("restarted fake node name=%q port=%d, want node-10/%d", newFake.deviceName, newFake.p2pPort, newPort)
	}
	if newFake.p2pAddr != fmt.Sprintf("/ip4/127.0.0.1/tcp/%d", newPort) {
		t.Fatalf("restarted fake p2pAddr = %q", newFake.p2pAddr)
	}
	if !slices.Equal(newFake.sharedDirs, []string{shared}) {
		t.Fatalf("restarted fake sharedDirs = %v, want [%s]", newFake.sharedDirs, shared)
	}

	specs := launcher.Specs()
	if len(specs) != 2 {
		t.Fatalf("launcher specs = %d, want 2", len(specs))
	}
	parsed, err := parseFakeArgs(specs[1].Args)
	if err != nil {
		t.Fatalf("parse restart args: %v", err)
	}
	if parsed.p2pPort != strconv.Itoa(newPort) ||
		parsed.token != oldFake.token ||
		parsed.configPath != oldFake.configPath ||
		parsed.dataDir != oldFake.dataDir ||
		parsed.deviceName != "node-10" ||
		!slices.Equal(parsed.sharedDirs, []string{shared}) ||
		parsed.addr != "127.0.0.1:0" ||
		parsed.lan != "true" ||
		parsed.bootstrap != "none" {
		t.Fatalf("restart args not preserved: port=%q device=%q shared=%v addr=%q lan=%q bootstrap=%q",
			parsed.p2pPort, parsed.deviceName, parsed.sharedDirs, parsed.addr, parsed.lan, parsed.bootstrap)
	}
	if specs[1].Dir != old.profile.WorkDir {
		t.Fatalf("restart working directory = %q, want %q", specs[1].Dir, old.profile.WorkDir)
	}

	procs := launcher.Processes()
	if len(procs) != 2 {
		t.Fatalf("launcher processes = %d, want 2", len(procs))
	}
	if procs[0].pid == procs[1].pid {
		t.Fatalf("restart reused process PID %d", procs[0].pid)
	}
	if err := env.cleanup(); err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	if _, err := os.Stat(env.dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("scenario directory remains after cleanup: err=%v", err)
	}
}

func TestWaitForKnownAddressesAboveBaselineTimesOut(t *testing.T) {
	launcher := newFakeLauncher()
	t.Cleanup(launcher.Close)
	cfg := newTestConfig(launcher)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	env, err := newScenarioEnv(ctx, cfg, "baseline", t.TempDir(), launcher, nil)
	if err != nil {
		t.Fatalf("newScenarioEnv: %v", err)
	}
	t.Cleanup(func() {
		if err := env.cleanup(); err != nil {
			t.Errorf("cleanup: %v", err)
		}
	})
	node, err := env.startNode(ctx, nodeSpec{Name: "observer", DeviceName: "observer"})
	if err != nil {
		t.Fatalf("startNode: %v", err)
	}
	const peerID = "12D3KooWBaselineFake001"
	if err := addTrust(ctx, node, peerID, "", "read"); err != nil {
		t.Fatalf("addTrust: %v", err)
	}
	_, _, err = waitForKnownAddressesAbove(ctx, node, peerID, 1, 80*time.Millisecond, 5*time.Millisecond, "discovery")
	if err == nil {
		t.Fatal("baseline wait succeeded with the same address count")
	}
	var se *scenarioError
	if !errors.As(err, &se) || se.Kind != FailTimeout {
		t.Fatalf("baseline wait error = %v, want timeout", err)
	}
	for _, want := range []string{"known addresses", "polls=", "known_addresses=1", "baseline=1"} {
		if !strings.Contains(se.Message, want) {
			t.Fatalf("baseline wait error %q missing %q", se.Message, want)
		}
	}
}
