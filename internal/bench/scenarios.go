package bench

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/fnv"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/shx-dow/lantern-go/internal/download"
	"github.com/shx-dow/lantern-go/internal/storage"
	"github.com/shx-dow/lantern-go/pkg/lanternclient"
)

const (
	recoveryPollInterval     = 2 * time.Millisecond
	recoveryRetryBackoff     = 10 * time.Millisecond
	recoveryGrace            = 50 * time.Millisecond
	maxRecoveryRetryAttempts = 50
)

func deriveSeed(base uint64, parts ...string) uint64 {
	h := fnv.New64a()
	var buf [8]byte
	binary.LittleEndian.PutUint64(buf[:], base)
	_, _ = h.Write(buf[:])
	for _, part := range parts {
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(part))
	}
	return h.Sum64()
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func wrapStage(ctx context.Context, stage, kind string, err error) error {
	if err == nil {
		return nil
	}
	return classifyError(ctx, stage, kind, err)
}

func makeFixture(path string, size int64, seed uint64) (string, error) {
	digest, err := createDeterministicFile(path, size, seed)
	if err != nil {
		return "", fail("setup", FailSetup, "create fixture %s: %v", path, err)
	}
	return digest, nil
}

func ensureDir(path, stage string) error {
	if err := os.MkdirAll(path, 0o755); err != nil {
		return fail(stage, FailSetup, "create directory %s: %v", path, err)
	}
	return nil
}

func pathWithinRoot(child, root string) bool {
	rel, err := filepath.Rel(root, child)
	if err != nil {
		return false
	}
	rel = filepath.Clean(rel)
	return rel != ".." &&
		!strings.HasPrefix(rel, ".."+string(filepath.Separator)) &&
		!filepath.IsAbs(rel)
}

func withTimeout(parent context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	if timeout <= 0 {
		return context.WithCancel(parent)
	}
	return context.WithTimeout(parent, timeout)
}

func timeoutFailure(ctx, waitCtx context.Context, stage, format string, args ...any) error {
	kind := FailTimeout
	if errors.Is(ctx.Err(), context.Canceled) && !errors.Is(ctx.Err(), context.DeadlineExceeded) {
		kind = FailError
	}
	if waitCtx != nil && errors.Is(waitCtx.Err(), context.Canceled) && ctx.Err() == nil {
		kind = FailError
	}
	return fail(stage, kind, format, args...)
}

func addTrust(ctx context.Context, node *daemonNode, peerID, alias, tier string) error {
	entry, err := node.api.TrustAdd(ctx, peerID, alias, tier)
	if err != nil {
		return wrapStage(ctx, "trust", FailError, fmt.Errorf("add trust for %s on %s: %w", peerID, node.name, err))
	}
	if entry.PeerID != "" && entry.PeerID != peerID {
		return fail("trust", FailVerification, "daemon %s recorded trust for %q, want %q", node.name, entry.PeerID, peerID)
	}
	if tier != "" && entry.Tier != "" && entry.Tier != tier {
		return fail("trust", FailVerification, "daemon %s recorded tier %q for %s, want %q", node.name, entry.Tier, peerID, tier)
	}
	return nil
}

func requireTrusted(ctx context.Context, node *daemonNode, peerID, wantTier string) error {
	entries, err := node.api.TrustList(ctx)
	if err != nil {
		return wrapStage(ctx, "trust", FailError, fmt.Errorf("list trust on %s: %w", node.name, err))
	}
	for _, entry := range entries {
		if entry.PeerID != peerID {
			continue
		}
		if wantTier != "" && entry.Tier != wantTier {
			return fail("trust", FailVerification, "daemon %s trusts %s at tier %q, want %q", node.name, peerID, entry.Tier, wantTier)
		}
		return nil
	}
	return fail("trust", FailVerification, "daemon %s has no trust entry for %s", node.name, peerID)
}

type staticPair struct {
	server   *daemonNode
	client   *daemonNode
	peerAddr string
}

func startStaticPair(ctx context.Context, env *scenarioEnv, serverSpec, clientSpec nodeSpec, serverGrantsClientTier, clientGrantsServerTier string) (*staticPair, error) {
	if serverSpec.Name == "" {
		serverSpec.Name = "server"
	}
	if serverSpec.DeviceName == "" {
		serverSpec.DeviceName = "bench-server"
	}
	if clientSpec.Name == "" {
		clientSpec.Name = "client"
	}
	if clientSpec.DeviceName == "" {
		clientSpec.DeviceName = "bench-client"
	}
	server, err := env.startNode(ctx, serverSpec)
	if err != nil {
		return nil, err
	}
	peerAddr, err := staticPeerMultiaddr(server.status)
	if err != nil {
		return nil, fail("setup", FailSetup, "build static peer address for %s: %v", server.name, err)
	}
	clientSpec.Peers = append(append([]string(nil), clientSpec.Peers...), peerAddr)
	client, err := env.startNode(ctx, clientSpec)
	if err != nil {
		return nil, err
	}
	if err := addTrust(ctx, client, server.status.PeerID, "bench-server", clientGrantsServerTier); err != nil {
		return nil, err
	}
	if err := addTrust(ctx, server, client.status.PeerID, "bench-client", serverGrantsClientTier); err != nil {
		return nil, err
	}
	if err := requireTrusted(ctx, client, server.status.PeerID, clientGrantsServerTier); err != nil {
		return nil, err
	}
	if err := requireTrusted(ctx, server, client.status.PeerID, serverGrantsClientTier); err != nil {
		return nil, err
	}
	return &staticPair{server: server, client: client, peerAddr: peerAddr}, nil
}

func requireNoResiduals(dir, stage string) error {
	residuals, err := lanternResiduals(dir)
	if err != nil {
		return fail(stage, FailVerification, "scan residuals in %s: %v", dir, err)
	}
	if len(residuals) > 0 {
		return fail(stage, FailVerification, "residual files remain in %s: %s", dir, strings.Join(residuals, ", "))
	}
	return nil
}

func downloadVerified(ctx context.Context, clientNode, serverNode *daemonNode, remotePath, destDir, wantDigest string, wantSize int64, checkResiduals bool) (download.Result, time.Duration, error) {
	if err := ensureDir(destDir, "setup"); err != nil {
		return download.Result{}, 0, err
	}
	lc := lanternclient.New(clientNode.api.base, clientNode.profile.Token)
	start := time.Now()
	res, err := download.File(ctx, lc, serverNode.status.PeerID, remotePath, destDir)
	dur := time.Since(start)
	if err != nil {
		return download.Result{}, dur, wrapStage(ctx, "transfer", FailError, fmt.Errorf("download %s: %w", remotePath, err))
	}
	if res.Bytes != wantSize {
		return download.Result{}, dur, fail("verification", FailVerification, "download %s reported %d bytes, want %d", remotePath, res.Bytes, wantSize)
	}
	expectedPath := filepath.Join(destDir, filepath.Base(remotePath))
	if !samePath(res.Path, expectedPath) {
		return download.Result{}, dur, fail("verification", FailVerification, "download %s landed at %s, want %s", remotePath, res.Path, expectedPath)
	}
	if err := verifyFile(res.Path, wantDigest, wantSize); err != nil {
		return download.Result{}, dur, fail("verification", FailVerification, "download %s: %v", remotePath, err)
	}
	if checkResiduals {
		if err := requireNoResiduals(destDir, "verification"); err != nil {
			return download.Result{}, dur, err
		}
	}
	return res, dur, nil
}

func recordTransferMetrics(out *scenarioOutcome, prefix string, bytes int64, d time.Duration) {
	key := func(name string) string {
		if prefix == "" {
			return name
		}
		return prefix + "_" + name
	}
	out.metric(key("bytes"), float64(bytes))
	out.metric(key("bytes_per_second"), bytesPerSecond(bytes, d))
	out.metric(key("mib_per_second"), mibPerSecond(bytes, d))
}

func runStartupScenario(ctx context.Context, env *scenarioEnv) (scenarioOutcome, error) {
	out := newOutcomeWithMethod("daemon_startup_status_ready")
	shared := filepath.Join(env.dir, "shared")
	if err := ensureDir(shared, "setup"); err != nil {
		return out, err
	}
	node, err := env.startNode(ctx, nodeSpec{
		Name:       "node",
		DeviceName: "bench-startup",
		SharedDirs: []string{shared},
	})
	if err != nil {
		return out, err
	}
	st := node.status
	if strings.TrimSpace(st.PeerID) == "" {
		return out, fail("startup", FailVerification, "ready daemon reported an empty peer ID")
	}
	if st.DeviceName != "bench-startup" {
		return out, fail("startup", FailVerification, "daemon device name = %q, want %q", st.DeviceName, "bench-startup")
	}
	logAddr := parseListeningAddr(node.logs())
	if logAddr == "" {
		return out, fail("startup", FailVerification, "daemon log did not include a listening HTTP address")
	}
	if st.HTTPAddr != logAddr {
		return out, fail("startup", FailVerification, "status http_addr = %q, want the logged listener %q", st.HTTPAddr, logAddr)
	}
	if !samePath(st.StateDir, node.profile.DataDir) {
		return out, fail("startup", FailVerification, "status state_dir = %q, want profile data dir %q", st.StateDir, node.profile.DataDir)
	}
	if len(st.SharedDirs) != 1 || !samePath(st.SharedDirs[0], shared) {
		return out, fail("startup", FailVerification, "status shared_dirs = %v, want [%s]", st.SharedDirs, shared)
	}
	if !st.LANOnly {
		return out, fail("startup", FailVerification, "status lan_only = false, want true")
	}
	if st.P2PPort != 0 {
		return out, fail("startup", FailVerification, "status p2p_port = %d, want 0 (random)", st.P2PPort)
	}
	if len(st.Addrs) == 0 {
		return out, fail("startup", FailVerification, "ready daemon reported no p2p listen addresses")
	}
	if node.profile.Token == "" || !pathWithinRoot(node.profile.Root, env.dir) {
		return out, fail("startup", FailVerification, "daemon profile %s is not isolated under scenario directory %s", node.profile.Root, env.dir)
	}
	for _, p := range []string{node.profile.ConfigPath, node.profile.DataDir, node.profile.LogPath, node.profile.WorkDir} {
		if !pathWithinRoot(p, env.dir) {
			return out, fail("startup", FailVerification, "daemon profile path %s is not isolated under scenario directory %s", p, env.dir)
		}
	}
	if node.exited() {
		return out, fail("startup", FailProcess, "daemon exited immediately after reporting ready: %v", node.waitErr)
	}
	out.timing("startup", node.startupDuration)
	out.metric("peer_addresses", float64(len(st.Addrs)))
	out.detail("readiness", "status_ready")
	out.detail("profile", "isolated_under_scenario")
	out.detail("isolation", "config+data+token+env+workdir")
	out.detail("http_addr", st.HTTPAddr)
	out.detail("lan_only", "true")
	out.detail("p2p_port", "0")
	return out, nil
}

func waitForKnownAddresses(ctx context.Context, node *daemonNode, peerID string, timeout, poll time.Duration, stage string) (Device, int, error) {
	return waitForKnownAddressesAbove(ctx, node, peerID, 0, timeout, poll, stage)
}

// waitForKnownAddressesAbove waits until the daemon reports more cached
// addresses for peerID than baseline. A changed restart reuses the same peer
// ID, so a count increase above the pre-restart baseline is only a proxy for
// learning addresses; it does not prove that stale addresses were retained or
// that the added addresses came from the restarted server.
func waitForKnownAddressesAbove(ctx context.Context, node *daemonNode, peerID string, baseline int, timeout, poll time.Duration, stage string) (Device, int, error) {
	if poll <= 0 {
		poll = 10 * time.Millisecond
	}
	waitCtx, cancel := withTimeout(ctx, timeout)
	defer cancel()
	attempts := 0
	lastCount := 0
	listed := false
	for {
		attempts++
		devices, err := node.api.Devices(waitCtx)
		if err != nil {
			if waitCtx.Err() != nil {
				return Device{}, attempts, timeoutFailure(ctx, waitCtx, stage, "daemon %s did not report known addresses for %s within %s (polls=%d, listed=%t, known_addresses=%d, baseline=%d): %v", node.name, peerID, timeout, attempts, listed, lastCount, baseline, err)
			}
			return Device{}, attempts, wrapStage(ctx, stage, FailError, fmt.Errorf("list devices on %s: %w", node.name, err))
		}
		for _, device := range devices {
			if device.PeerID != peerID {
				continue
			}
			listed = true
			lastCount = device.KnownAddressCount()
			if lastCount > baseline {
				return device, attempts, nil
			}
		}
		select {
		case <-waitCtx.Done():
			kind := FailTimeout
			if errors.Is(ctx.Err(), context.Canceled) && !errors.Is(ctx.Err(), context.DeadlineExceeded) {
				kind = FailError
			}
			return Device{}, attempts, fail(stage, kind, "daemon %s did not report known addresses for %s within %s (polls=%d, listed=%t, known_addresses=%d, baseline=%d)", node.name, peerID, timeout, attempts, listed, lastCount, baseline)
		case <-time.After(poll):
		}
	}
}

func requireImmediateKnownAddresses(ctx context.Context, node *daemonNode, peerID, stage string) (Device, error) {
	devices, err := node.api.Devices(ctx)
	if err != nil {
		return Device{}, wrapStage(ctx, stage, FailError, fmt.Errorf("list devices on %s: %w", node.name, err))
	}
	for _, device := range devices {
		if device.PeerID != peerID {
			continue
		}
		if device.KnownAddressCount() <= 0 {
			return Device{}, fail(stage, FailVerification, "daemon %s lists %s with known_addresses=0; static --peer address was not reflected immediately", node.name, peerID)
		}
		return device, nil
	}
	return Device{}, fail(stage, FailVerification, "daemon %s does not list trusted peer %s", node.name, peerID)
}

func runDiscoveryScenario(ctx context.Context, env *scenarioEnv) (scenarioOutcome, error) {
	out := newOutcomeWithMethod("fresh_observer_peer_id_trust")
	server, err := env.startNode(ctx, nodeSpec{Name: "server", DeviceName: "bench-discovery-server"})
	if err != nil {
		return out, err
	}
	observer, err := env.startNode(ctx, nodeSpec{Name: "observer", DeviceName: "bench-discovery-observer"})
	if err != nil {
		return out, err
	}
	if len(server.spec.Peers) != 0 || len(observer.spec.Peers) != 0 {
		return out, fail("setup", FailSetup, "discovery scenario must start without static peer addresses")
	}
	discoveryStart := time.Now()
	if err := addTrust(ctx, observer, server.status.PeerID, "", "read"); err != nil {
		return out, err
	}
	device, attempts, err := waitForKnownAddresses(ctx, observer, server.status.PeerID, env.cfg.DiscoveryTimeout, env.cfg.PollInterval, "discovery")
	if err != nil {
		return out, err
	}
	discoveryDur := time.Since(discoveryStart)
	if discoveryDur < 0 {
		discoveryDur = 0
	}
	out.timing("discovery", discoveryDur)
	out.metric("known_addresses", float64(device.KnownAddressCount()))
	out.metric("poll_attempts", float64(attempts))
	out.detail("evidence_endpoint", "/v1/devices")
	out.detail("probe", "false")
	out.detail("trust", "peer_id_only")
	out.detail("alias_supplied", "false")
	out.detail("static_peer_addresses", "none")
	out.detail("required_online", "false")
	out.detail("timing_window", "observer_ready_trust_add_to_known_addresses")
	return out, nil
}

func runStaticFallbackScenario(ctx context.Context, env *scenarioEnv) (scenarioOutcome, error) {
	out := newOutcomeWithMethod("paired_read_download")
	shared := filepath.Join(env.dir, "server-shared")
	if err := ensureDir(shared, "setup"); err != nil {
		return out, err
	}
	fixtureName := "static-fallback.bin"
	seed := deriveSeed(env.cfg.Seed, scenarioStaticFallback, fixtureName)
	digest, err := makeFixture(filepath.Join(shared, fixtureName), env.cfg.SmallBytes, seed)
	if err != nil {
		return out, err
	}
	pair, err := startStaticPair(ctx, env,
		nodeSpec{Name: "server", DeviceName: "bench-static-server", SharedDirs: []string{shared}},
		nodeSpec{Name: "client", DeviceName: "bench-static-client"},
		"read", "read")
	if err != nil {
		return out, err
	}
	evidenceStart := time.Now()
	device, err := requireImmediateKnownAddresses(ctx, pair.client, pair.server.status.PeerID, "evidence")
	if err != nil {
		return out, err
	}
	evidenceDur := time.Since(evidenceStart)
	destDir := filepath.Join(env.dir, "out", "fallback")
	_, downloadDur, err := downloadVerified(ctx, pair.client, pair.server, filepath.Join(shared, fixtureName), destDir, digest, env.cfg.SmallBytes, true)
	if err != nil {
		return out, err
	}
	out.timing("evidence", evidenceDur)
	out.timing("download", downloadDur)
	recordTransferMetrics(&out, "", env.cfg.SmallBytes, downloadDur)
	out.metric("known_addresses", float64(device.KnownAddressCount()))
	out.detail("source", "--peer")
	out.detail("evidence_endpoint", "/v1/devices")
	out.detail("probe", "false")
	out.detail("immediate", "true")
	out.detail("discovery_poll", "skipped")
	out.detail("verification", "sha256+chunks")
	out.detail("peer_id_trust", "mutual_read")
	return out, nil
}

func runPairingScenario(ctx context.Context, env *scenarioEnv) (scenarioOutcome, error) {
	out := newOutcomeWithMethod("invitation_direct_address")
	server, err := env.startNode(ctx, nodeSpec{Name: "server", DeviceName: "bench-pair-server"})
	if err != nil {
		return out, err
	}
	client, err := env.startNode(ctx, nodeSpec{Name: "client", DeviceName: "bench-pair-client"})
	if err != nil {
		return out, err
	}
	if len(server.spec.Peers) != 0 || len(client.spec.Peers) != 0 {
		return out, fail("setup", FailSetup, "pairing scenario must start without static peer addresses")
	}
	invitation, err := server.api.PairInvite(ctx)
	if err != nil {
		return out, wrapStage(ctx, "pairing", FailError, fmt.Errorf("mint invitation on %s: %w", server.name, err))
	}
	if strings.TrimSpace(invitation.Invitation) == "" {
		return out, fail("pairing", FailVerification, "daemon %s returned an empty invitation", server.name)
	}
	if len(server.status.Addrs) == 0 {
		return out, fail("pairing", FailVerification, "daemon %s reported no addresses to redeem against", server.name)
	}
	addrs := append([]string(nil), server.status.Addrs...)
	pairCtx, cancel := withTimeout(ctx, env.cfg.PairingTimeout)
	defer cancel()
	pairStart := time.Now()
	res, err := client.api.PairRedeemFromAddresses(pairCtx, invitation.Invitation, server.status.PeerID, addrs)
	pairDur := time.Since(pairStart)
	if err != nil {
		if pairCtx.Err() != nil && ctx.Err() == nil {
			return out, fail("pairing", FailTimeout, "redeem invitation within %s: %v", env.cfg.PairingTimeout, err)
		}
		return out, wrapStage(ctx, "pairing", FailError, fmt.Errorf("redeem invitation from direct addresses: %w", err))
	}
	if res.PeerID != server.status.PeerID {
		return out, fail("pairing", FailVerification, "pairing result peer_id = %q, want %q", res.PeerID, server.status.PeerID)
	}
	wantName := server.status.DeviceName
	if wantName == "" {
		wantName = "bench-pair-server"
	}
	if res.DeviceName != wantName {
		return out, fail("pairing", FailVerification, "pairing result device_name = %q, want %q", res.DeviceName, wantName)
	}
	if res.Tier != "read" {
		return out, fail("pairing", FailVerification, "pairing result tier = %q, want %q", res.Tier, "read")
	}
	if err := requireTrusted(ctx, client, server.status.PeerID, "read"); err != nil {
		return out, err
	}
	if err := requireTrusted(ctx, server, client.status.PeerID, "read"); err != nil {
		return out, err
	}
	out.timing("pairing", pairDur)
	out.metric("addresses_supplied", float64(len(addrs)))
	out.metric("client_trust_entries", 1)
	out.metric("server_trust_entries", 1)
	out.detail("route", "/v1/pairing/redeem-from/{peer_id}")
	out.detail("discovery", "none")
	out.detail("static_peer_addresses", "none")
	out.detail("trust", "mutual")
	out.detail("requested_tier", "read")
	out.detail("result_tier", res.Tier)
	out.detail("client_static_peers", "none")
	out.detail("server_static_peers", "none")
	return out, nil
}

func runFirstRetrievalScenario(ctx context.Context, env *scenarioEnv) (scenarioOutcome, error) {
	out := newOutcomeWithMethod("paired_read_download")
	shared := filepath.Join(env.dir, "server-shared")
	if err := ensureDir(shared, "setup"); err != nil {
		return out, err
	}
	fixtureName := "first-retrieval.bin"
	seed := deriveSeed(env.cfg.Seed, scenarioFirstRetrieval, fixtureName)
	digest, err := makeFixture(filepath.Join(shared, fixtureName), env.cfg.SmallBytes, seed)
	if err != nil {
		return out, err
	}
	pair, err := startStaticPair(ctx, env,
		nodeSpec{Name: "server", DeviceName: "bench-first-server", SharedDirs: []string{shared}},
		nodeSpec{Name: "client", DeviceName: "bench-first-client"},
		"read", "read")
	if err != nil {
		return out, err
	}
	destDir := filepath.Join(env.dir, "out", "first")
	_, retrievalDur, err := downloadVerified(ctx, pair.client, pair.server, filepath.Join(shared, fixtureName), destDir, digest, env.cfg.SmallBytes, true)
	if err != nil {
		return out, err
	}
	out.timing("retrieval", retrievalDur)
	recordTransferMetrics(&out, "", env.cfg.SmallBytes, retrievalDur)
	out.detail("source", "--peer")
	out.detail("source_kind", "static_peer")
	out.detail("verification", "sha256+chunks")
	out.detail("size_class", "small")
	out.detail("peer_id_trust", "mutual_read")
	return out, nil
}

func runThroughputScenario(name string, large bool) scenarioFunc {
	return func(ctx context.Context, env *scenarioEnv) (scenarioOutcome, error) {
		return runThroughput(ctx, env, name, large)
	}
}

func runThroughput(ctx context.Context, env *scenarioEnv, name string, large bool) (scenarioOutcome, error) {
	out := newOutcomeWithMethod("paired_read_download")
	shared := filepath.Join(env.dir, "server-shared")
	if err := ensureDir(shared, "setup"); err != nil {
		return out, err
	}
	payloadSize := env.cfg.SmallBytes
	sizeClass := "small"
	payloadName := "payload-small.bin"
	if large {
		payloadSize = env.cfg.LargeBytes
		sizeClass = "large"
		payloadName = "payload-large.bin"
	}
	warmupSize := env.cfg.SmallBytes
	if warmupSize > 1<<20 {
		warmupSize = 1 << 20
	}
	if warmupSize <= 0 {
		return out, fail("setup", FailSetup, "warmup fixture size must be positive")
	}
	warmupName := "warmup.bin"
	warmupDigest, err := makeFixture(filepath.Join(shared, warmupName), warmupSize, deriveSeed(env.cfg.Seed, "throughput", "warmup", warmupName))
	if err != nil {
		return out, err
	}
	payloadDigest, err := makeFixture(filepath.Join(shared, payloadName), payloadSize, deriveSeed(env.cfg.Seed, name, payloadName))
	if err != nil {
		return out, err
	}
	pair, err := startStaticPair(ctx, env,
		nodeSpec{Name: "server", DeviceName: "bench-throughput-server", SharedDirs: []string{shared}},
		nodeSpec{Name: "client", DeviceName: "bench-throughput-client"},
		"read", "read")
	if err != nil {
		return out, err
	}
	warmupDest := filepath.Join(env.dir, "out", "warmup")
	_, warmupDur, err := downloadVerified(ctx, pair.client, pair.server, filepath.Join(shared, warmupName), warmupDest, warmupDigest, warmupSize, true)
	if err != nil {
		return out, err
	}
	payloadDest := filepath.Join(env.dir, "out", "payload")
	_, transferDur, err := downloadVerified(ctx, pair.client, pair.server, filepath.Join(shared, payloadName), payloadDest, payloadDigest, payloadSize, true)
	if err != nil {
		return out, err
	}
	out.timing("warmup", warmupDur)
	out.timing("transfer", transferDur)
	recordTransferMetrics(&out, "warmup", warmupSize, warmupDur)
	recordTransferMetrics(&out, "", payloadSize, transferDur)
	out.detail("source", "--peer")
	out.detail("size_class", sizeClass)
	out.detail("warmup", "verified_download")
	out.detail("verification", "sha256+chunks")
	out.detail("peer_id_trust", "mutual_read")
	return out, nil
}

func runDirectoryTransferScenario(ctx context.Context, env *scenarioEnv) (scenarioOutcome, error) {
	out := newOutcomeWithMethod("directory_push_verified")
	sourceRoot := filepath.Join(env.dir, "source-tree")
	want, err := createDeterministicTree(sourceRoot, env.cfg.DirectoryBytes, env.cfg.DirectoryFiles, deriveSeed(env.cfg.Seed, scenarioDirectoryTransfer, "source-tree"))
	if err != nil {
		return out, fail("setup", FailSetup, "create directory fixture: %v", err)
	}
	writableRoot := filepath.Join(env.dir, "server-writable")
	if err := ensureDir(writableRoot, "setup"); err != nil {
		return out, err
	}
	pair, err := startStaticPair(ctx, env,
		nodeSpec{
			Name:         "server",
			DeviceName:   "bench-directory-server",
			SharedDirs:   []string{writableRoot},
			WritableDirs: []string{writableRoot},
			AllowWrites:  true,
		},
		nodeSpec{Name: "client", DeviceName: "bench-directory-client"},
		"read-write", "read")
	if err != nil {
		return out, err
	}
	remoteDest := filepath.Join(writableRoot, "received-tree")
	lc := lanternclient.New(pair.client.api.base, pair.client.profile.Token)
	pushStart := time.Now()
	res, err := lc.PushContext(ctx, pair.server.status.PeerID, sourceRoot, remoteDest, false)
	pushDur := time.Since(pushStart)
	if err != nil {
		return out, wrapStage(ctx, "push", FailError, fmt.Errorf("push directory to %s: %w", pair.server.status.PeerID, err))
	}
	if res.SHA256 == "" || res.LocalSHA256 == "" {
		return out, fail("verification", FailVerification, "directory push returned incomplete digests: sha256=%q local_sha256=%q", res.SHA256, res.LocalSHA256)
	}
	if res.SHA256 != res.LocalSHA256 {
		return out, fail("verification", FailVerification, "directory push digest mismatch: sender=%q receiver=%q", res.LocalSHA256, res.SHA256)
	}
	if res.Bytes <= 0 {
		return out, fail("verification", FailVerification, "directory push reported archive bytes = %d", res.Bytes)
	}
	if res.RemotePath == "" || !samePath(res.RemotePath, remoteDest) {
		return out, fail("verification", FailVerification, "directory push remote_path = %q, want %q", res.RemotePath, remoteDest)
	}
	if res.Truncated {
		return out, fail("verification", FailVerification, "directory push receipt was truncated")
	}
	if len(res.Entries) < env.cfg.DirectoryFiles {
		return out, fail("verification", FailVerification, "directory push returned %d entries, want at least %d files", len(res.Entries), env.cfg.DirectoryFiles)
	}
	if err := verifyTree(remoteDest, want); err != nil {
		return out, fail("verification", FailVerification, "receiver tree: %v", err)
	}
	if err := verifyTree(sourceRoot, want); err != nil {
		return out, fail("verification", FailVerification, "source tree changed after push: %v", err)
	}
	if err := requireNoResiduals(writableRoot, "verification"); err != nil {
		return out, err
	}
	out.timing("push", pushDur)
	out.metric("files", float64(env.cfg.DirectoryFiles))
	out.metric("payload_bytes", float64(env.cfg.DirectoryBytes))
	out.metric("archive_bytes", float64(res.Bytes))
	out.metric("payload_bytes_per_second", bytesPerSecond(env.cfg.DirectoryBytes, pushDur))
	out.metric("payload_mib_per_second", mibPerSecond(env.cfg.DirectoryBytes, pushDur))
	out.metric("archive_bytes_per_second", bytesPerSecond(res.Bytes, pushDur))
	out.metric("archive_mib_per_second", mibPerSecond(res.Bytes, pushDur))
	out.detail("direction", "client_to_server")
	out.detail("overwrite", "false")
	out.detail("source_tree_intact", "true")
	out.detail("receiver_tree_verified", "true")
	out.detail("verification", "archive_sha256+tree_sha256")
	out.detail("transport", "directory_push")
	out.detail("server_writable_root", "isolated_under_scenario")
	return out, nil
}

func samplerLabel(sampler ResourceSampler) string {
	switch sampler.(type) {
	case platformSampler, *platformSampler:
		return "platform"
	default:
		return "injected"
	}
}

func recordIdleStats(out *scenarioOutcome, prefix string, stats idleStats) {
	out.metric(prefix+"_cpu_percent", stats.CPUPercent)
	out.metric(prefix+"_rss_bytes", float64(stats.RSSBytes))
	out.metric(prefix+"_rss_max_bytes", float64(stats.RSSMaxBytes))
	out.metric(prefix+"_rss_avg_bytes", float64(stats.RSSAvgBytes))
	out.metric(prefix+"_cpu_time_ms", stats.CPUTimeMS)
	out.metric(prefix+"_elapsed_ms", stats.ElapsedMS)
	out.metric(prefix+"_samples", float64(stats.Samples))
}

func runIdleResourcesScenario(ctx context.Context, env *scenarioEnv) (scenarioOutcome, error) {
	out := newOutcomeWithMethod("paired_idle_process_sampling")
	shared := filepath.Join(env.dir, "server-shared")
	if err := ensureDir(shared, "setup"); err != nil {
		return out, err
	}
	warmupSize := env.cfg.SmallBytes
	if warmupSize > 1<<20 {
		warmupSize = 1 << 20
	}
	warmupName := "idle-warmup.bin"
	digest, err := makeFixture(filepath.Join(shared, warmupName), warmupSize, deriveSeed(env.cfg.Seed, scenarioIdleResources, warmupName))
	if err != nil {
		return out, err
	}
	pair, err := startStaticPair(ctx, env,
		nodeSpec{Name: "server", DeviceName: "bench-idle-server", SharedDirs: []string{shared}},
		nodeSpec{Name: "client", DeviceName: "bench-idle-client"},
		"read", "read")
	if err != nil {
		return out, err
	}
	warmupDest := filepath.Join(env.dir, "out", "warmup")
	if _, _, err := downloadVerified(ctx, pair.client, pair.server, filepath.Join(shared, warmupName), warmupDest, digest, warmupSize, true); err != nil {
		return out, err
	}
	settle := 200 * time.Millisecond
	if quarter := env.cfg.IdleWindow / 4; quarter < settle {
		settle = quarter
	}
	if err := sleepCtx(ctx, settle); err != nil {
		return out, wrapStage(ctx, "idle", FailError, fmt.Errorf("settle before idle sampling: %w", err))
	}
	sampler := env.sampler
	if sampler == nil {
		sampler = platformSampler{}
	}
	measureOne := func(label string, node *daemonNode) (time.Duration, idleStats, error) {
		pid := node.PID()
		if pid <= 0 {
			return 0, idleStats{}, fail("idle", FailVerification, "daemon %s reported invalid PID %d", node.name, pid)
		}
		start := time.Now()
		stats, err := measureIdle(ctx, sampler, pid, env.cfg.IdleWindow)
		dur := time.Since(start)
		if err != nil {
			return dur, stats, wrapStage(ctx, "idle", FailError, fmt.Errorf("sample %s idle resources: %w", label, err))
		}
		return dur, stats, nil
	}
	serverDur, serverStats, err := measureOne("server", pair.server)
	if err != nil {
		return out, err
	}
	clientDur, clientStats, err := measureOne("client", pair.client)
	if err != nil {
		return out, err
	}
	out.timing("server_idle", serverDur)
	out.timing("client_idle", clientDur)
	recordIdleStats(&out, "server", serverStats)
	recordIdleStats(&out, "client", clientStats)
	out.detail("sampler", samplerLabel(sampler))
	out.detail("warmup", "verified_download")
	out.detail("idle_window_ms", fmt.Sprintf("%.3f", roundMS(env.cfg.IdleWindow)))
	out.detail("settle_ms", fmt.Sprintf("%.3f", roundMS(settle)))
	out.detail("order", "server_then_client")
	out.detail("target", "process_resources")
	return out, nil
}

type concurrentDownloadResult struct {
	result   download.Result
	duration time.Duration
	err      error
}

func runConcurrentTransfersScenario(ctx context.Context, env *scenarioEnv) (scenarioOutcome, error) {
	out := newOutcomeWithMethod("paired_read_download_concurrent")
	shared := filepath.Join(env.dir, "server-shared")
	if err := ensureDir(shared, "setup"); err != nil {
		return out, err
	}
	count := env.cfg.ConcurrentFiles
	if count < 1 {
		return out, fail("setup", FailSetup, "concurrent file count must be at least 1")
	}
	type fixture struct {
		name   string
		path   string
		digest string
		outDir string
		key    string
	}
	fixtures := make([]fixture, count)
	for i := 0; i < count; i++ {
		name := fmt.Sprintf("concurrent-%02d.bin", i)
		path := filepath.Join(shared, name)
		digest, err := makeFixture(path, env.cfg.ConcurrentBytes, deriveSeed(env.cfg.Seed, scenarioConcurrentTransfers, name))
		if err != nil {
			return out, err
		}
		outDir := filepath.Join(env.dir, "out", fmt.Sprintf("file-%02d", i))
		if err := ensureDir(outDir, "setup"); err != nil {
			return out, err
		}
		fixtures[i] = fixture{
			name:   name,
			path:   path,
			digest: digest,
			outDir: outDir,
			key:    fmt.Sprintf("file_%02d", i),
		}
	}
	pair, err := startStaticPair(ctx, env,
		nodeSpec{Name: "server", DeviceName: "bench-concurrent-server", SharedDirs: []string{shared}},
		nodeSpec{Name: "client", DeviceName: "bench-concurrent-client"},
		"read", "read")
	if err != nil {
		return out, err
	}
	results := make([]concurrentDownloadResult, count)
	startCh := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < count; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-startCh
			lc := lanternclient.New(pair.client.api.base, pair.client.profile.Token)
			start := time.Now()
			res, err := download.File(ctx, lc, pair.server.status.PeerID, fixtures[i].path, fixtures[i].outDir)
			results[i] = concurrentDownloadResult{result: res, duration: time.Since(start), err: err}
		}(i)
	}
	wallStart := time.Now()
	close(startCh)
	wg.Wait()
	wallDur := time.Since(wallStart)

	for i := 0; i < count; i++ {
		result := results[i]
		if result.err != nil {
			return out, wrapStage(ctx, "transfer", FailError, fmt.Errorf("concurrent download %s: %w", fixtures[i].name, result.err))
		}
		if result.result.Bytes != env.cfg.ConcurrentBytes {
			return out, fail("verification", FailVerification, "concurrent download %s reported %d bytes, want %d", fixtures[i].name, result.result.Bytes, env.cfg.ConcurrentBytes)
		}
		expectedPath := filepath.Join(fixtures[i].outDir, fixtures[i].name)
		if !samePath(result.result.Path, expectedPath) {
			return out, fail("verification", FailVerification, "concurrent download %s landed at %s, want %s", fixtures[i].name, result.result.Path, expectedPath)
		}
		if err := verifyFile(result.result.Path, fixtures[i].digest, env.cfg.ConcurrentBytes); err != nil {
			return out, fail("verification", FailVerification, "concurrent download %s: %v", fixtures[i].name, err)
		}
	}
	for i := 0; i < count; i++ {
		if err := requireNoResiduals(fixtures[i].outDir, "verification"); err != nil {
			return out, err
		}
	}
	out.timing("wall", wallDur)
	totalBytes := int64(count) * env.cfg.ConcurrentBytes
	out.metric("files", float64(count))
	out.metric("bytes_per_file", float64(env.cfg.ConcurrentBytes))
	out.metric("total_bytes", float64(totalBytes))
	out.metric("wall_bytes_per_second", bytesPerSecond(totalBytes, wallDur))
	out.metric("wall_mib_per_second", mibPerSecond(totalBytes, wallDur))
	for i := 0; i < count; i++ {
		key := fixtures[i].key
		dur := results[i].duration
		out.timing(key, dur)
		out.metric(key+"_bytes_per_second", bytesPerSecond(env.cfg.ConcurrentBytes, dur))
		out.metric(key+"_mib_per_second", mibPerSecond(env.cfg.ConcurrentBytes, dur))
	}
	out.detail("concurrency", fmt.Sprintf("%d", count))
	out.detail("bytes_per_file", fmt.Sprintf("%d", env.cfg.ConcurrentBytes))
	out.detail("verification", "sha256+chunks")
	out.detail("residual_scan", "after_all_finished")
	out.detail("source", "--peer")
	out.detail("peer_id_trust", "mutual_read")
	return out, nil
}

func isTransientClaimError(message string) bool {
	text := strings.ToLower(message)
	return strings.Contains(text, "already in progress") || strings.Contains(text, "already running")
}

func waitForPartialTransfer(ctx context.Context, api *apiClient, id string) (transferRecord, int, error) {
	attempts := 0
	for {
		attempts++
		rec, err := api.GetTransfer(ctx, id)
		if err != nil {
			return transferRecord{}, attempts, wrapStage(ctx, "interrupt", FailError, fmt.Errorf("get fetch %s: %w", id, err))
		}
		if rec.State == "running" {
			if rec.Bytes > 0 && rec.Total > 0 && rec.Bytes < rec.Total {
				return rec, attempts, nil
			}
		} else {
			return rec, attempts, fail("interrupt", FailVerification, "fetch %s reached terminal state %q before a partial transfer could be cancelled (bytes=%d, total=%d, error=%q); increase the interrupt fixture size", id, rec.State, rec.Bytes, rec.Total, rec.Error)
		}
		if err := sleepCtx(ctx, recoveryPollInterval); err != nil {
			return transferRecord{}, attempts, wrapStage(ctx, "interrupt", FailError, fmt.Errorf("wait for partial fetch %s: %w", id, err))
		}
	}
}

func waitForTerminalTransfer(ctx context.Context, api *apiClient, id, stage string) (transferRecord, int, error) {
	attempts := 0
	for {
		attempts++
		rec, err := api.GetTransfer(ctx, id)
		if err != nil {
			return transferRecord{}, attempts, wrapStage(ctx, stage, FailError, fmt.Errorf("get transfer %s: %w", id, err))
		}
		if rec.State != "running" {
			return rec, attempts, nil
		}
		if err := sleepCtx(ctx, recoveryPollInterval); err != nil {
			return transferRecord{}, attempts, wrapStage(ctx, stage, FailError, fmt.Errorf("wait for transfer %s to finish: %w", id, err))
		}
	}
}

// windowsSharingViolation is Windows ERROR_SHARING_VIOLATION, which can appear
// wrapped in an *os.PathError while the daemon atomically replaces a checkpoint.
const windowsSharingViolation = syscall.Errno(32)

func isResumeSharingViolation(err error) bool {
	var errno syscall.Errno
	return errors.As(err, &errno) && errno == windowsSharingViolation
}

func waitForResumeCheckpoint(ctx context.Context, outDir, code string) (storage.ResumeState, time.Time, int, error) {
	return waitForResumeCheckpointWith(ctx, outDir, code, recoveryPollInterval, storage.LoadResume)
}

func waitForResumeCheckpointWith(ctx context.Context, outDir, code string, pollInterval time.Duration, load func(string, string) (storage.ResumeState, bool, error)) (storage.ResumeState, time.Time, int, error) {
	attempts := 0
	for {
		attempts++
		state, ok, err := load(outDir, code)
		if err != nil {
			if !isResumeSharingViolation(err) {
				return storage.ResumeState{}, time.Time{}, attempts, fail("resume", FailError, "load resume checkpoint in %s: %v", outDir, err)
			}
			if err := sleepCtx(ctx, pollInterval); err != nil {
				return storage.ResumeState{}, time.Time{}, attempts, wrapStage(ctx, "resume", FailError, fmt.Errorf("wait for resume checkpoint in %s: %w", outDir, err))
			}
			continue
		}
		if ok && state.Offset > 0 {
			return state, time.Now(), attempts, nil
		}
		if err := sleepCtx(ctx, pollInterval); err != nil {
			return storage.ResumeState{}, time.Time{}, attempts, wrapStage(ctx, "resume", FailError, fmt.Errorf("wait for resume checkpoint in %s: %w", outDir, err))
		}
	}
}

func runRecoveryInterruptionScenario(ctx context.Context, env *scenarioEnv) (scenarioOutcome, error) {
	out := newOutcomeWithMethod("share_code_fetch_cancel_resume")
	shared := filepath.Join(env.dir, "server-shared")
	if err := ensureDir(shared, "setup"); err != nil {
		return out, err
	}
	fixtureName := "recovery-interrupt.bin"
	seed := deriveSeed(env.cfg.Seed, scenarioRecoveryInterruption, fixtureName)
	digest, err := makeFixture(filepath.Join(shared, fixtureName), env.cfg.InterruptBytes, seed)
	if err != nil {
		return out, err
	}
	server, err := env.startNode(ctx, nodeSpec{Name: "server", DeviceName: "bench-recovery-server", SharedDirs: []string{shared}})
	if err != nil {
		return out, err
	}
	client, err := env.startNode(ctx, nodeSpec{Name: "client", DeviceName: "bench-recovery-client"})
	if err != nil {
		return out, err
	}
	if len(server.spec.Peers) != 0 || len(client.spec.Peers) != 0 {
		return out, fail("setup", FailSetup, "recovery scenario must start without static peer addresses")
	}
	if err := addTrust(ctx, client, server.status.PeerID, "bench-server", "read"); err != nil {
		return out, err
	}
	if err := addTrust(ctx, server, client.status.PeerID, "bench-client", "read"); err != nil {
		return out, err
	}
	if err := requireTrusted(ctx, client, server.status.PeerID, "read"); err != nil {
		return out, err
	}
	if err := requireTrusted(ctx, server, client.status.PeerID, "read"); err != nil {
		return out, err
	}
	discoveryDevice, discoveryPolls, err := waitForKnownAddresses(ctx, client, server.status.PeerID, env.cfg.DiscoveryTimeout, env.cfg.PollInterval, "discovery")
	if err != nil {
		return out, err
	}
	share, err := server.api.Share(ctx, filepath.Join(shared, fixtureName), 0)
	if err != nil {
		return out, wrapStage(ctx, "share", FailError, fmt.Errorf("share fixture on %s: %w", server.name, err))
	}
	code := share.ID
	if code == "" {
		code = share.Code
	}
	if code == "" {
		return out, fail("share", FailVerification, "share response carried no id/code")
	}
	if share.ID != "" && share.Code != "" && share.ID != share.Code {
		return out, fail("share", FailVerification, "share record id %q does not equal code %q", share.ID, share.Code)
	}
	if share.FileName != "" && share.FileName != fixtureName {
		return out, fail("share", FailVerification, "share record file_name = %q, want %q", share.FileName, fixtureName)
	}
	if share.FileSize > 0 && share.FileSize != env.cfg.InterruptBytes {
		return out, fail("share", FailVerification, "share record file_size = %d, want %d", share.FileSize, env.cfg.InterruptBytes)
	}
	outDir := filepath.Join(env.dir, "out", "fetch")
	if err := ensureDir(outDir, "setup"); err != nil {
		return out, err
	}
	fetchStart := time.Now()
	started, err := client.api.Fetch(ctx, code, outDir)
	if err != nil {
		return out, wrapStage(ctx, "interrupt", FailError, fmt.Errorf("start fetch %s: %w", code, err))
	}
	if started.ID == "" {
		return out, fail("interrupt", FailVerification, "fetch response carried an empty transfer id")
	}
	if started.ID != code {
		return out, fail("interrupt", FailVerification, "fetch record id = %q, want share code %q", started.ID, code)
	}
	id := started.ID
	partial, partialPolls, err := waitForPartialTransfer(ctx, client.api, id)
	if err != nil {
		return out, err
	}
	if partial.Bytes <= 0 || partial.Total <= 0 || partial.Bytes >= partial.Total {
		return out, fail("interrupt", FailVerification, "fetch progressed to %d/%d bytes, not a partial state", partial.Bytes, partial.Total)
	}
	if partial.Total != env.cfg.InterruptBytes {
		return out, fail("interrupt", FailVerification, "fetch total = %d, want fixture size %d", partial.Total, env.cfg.InterruptBytes)
	}
	partialBytes := partial.Bytes
	if err := client.api.CancelTransfer(ctx, id); err != nil {
		return out, wrapStage(ctx, "interrupt", FailError, fmt.Errorf("cancel fetch %s: %w", id, err))
	}
	cancelDone := time.Now()
	interruptDur := cancelDone.Sub(fetchStart)
	terminal, cancelPolls, err := waitForTerminalTransfer(ctx, client.api, id, "interrupt")
	if err != nil {
		return out, err
	}
	if terminal.State != "canceled" {
		return out, fail("interrupt", FailVerification, "canceled fetch ended in state %q (error=%q), want %q", terminal.State, terminal.Error, "canceled")
	}
	finalPath := filepath.Join(outDir, fixtureName)
	if _, statErr := os.Lstat(finalPath); statErr == nil {
		return out, fail("interrupt", FailVerification, "final file %s exists after canceled fetch", finalPath)
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return out, fail("interrupt", FailVerification, "stat final file %s after cancel: %v", finalPath, statErr)
	}
	resume, checkpointAt, checkpointPolls, err := waitForResumeCheckpoint(ctx, outDir, code)
	if err != nil {
		return out, err
	}
	if resume.Code != code {
		return out, fail("resume", FailVerification, "checkpoint code = %q, want %q", resume.Code, code)
	}
	if resume.FileName != fixtureName {
		return out, fail("resume", FailVerification, "checkpoint file_name = %q, want %q", resume.FileName, fixtureName)
	}
	if resume.FileSize != env.cfg.InterruptBytes {
		return out, fail("resume", FailVerification, "checkpoint file_size = %d, want %d", resume.FileSize, env.cfg.InterruptBytes)
	}
	if resume.Offset <= 0 || resume.Offset > env.cfg.InterruptBytes {
		return out, fail("resume", FailVerification, "checkpoint offset = %d, want within (0, %d]", resume.Offset, env.cfg.InterruptBytes)
	}
	partialPath, err := storage.PartialPath(outDir, code, fixtureName)
	if err != nil {
		return out, fail("resume", FailVerification, "derive partial path: %v", err)
	}
	partialInfo, err := os.Stat(partialPath)
	if err != nil {
		return out, fail("resume", FailVerification, "stat partial file %s: %v", partialPath, err)
	}
	if !partialInfo.Mode().IsRegular() || partialInfo.Size() < resume.Offset {
		return out, fail("resume", FailVerification, "partial file %s has size %d/mode %s, want regular file of at least %d bytes", partialPath, partialInfo.Size(), partialInfo.Mode(), resume.Offset)
	}
	cancelToCheckpoint := checkpointAt.Sub(cancelDone)
	if cancelToCheckpoint < 0 {
		cancelToCheckpoint = 0
	}
	if err := sleepCtx(ctx, recoveryGrace); err != nil {
		return out, wrapStage(ctx, "retry", FailError, fmt.Errorf("grace after cancel: %w", err))
	}
	retryStart := time.Now()
	retryAttempts := 0
	transientClaimErrors := 0
	var done transferRecord
	for {
		if err := ctx.Err(); err != nil {
			return out, wrapStage(ctx, "retry", FailError, fmt.Errorf("retry fetch %s: %w", code, err))
		}
		retryAttempts++
		fetched, fetchErr := client.api.Fetch(ctx, code, outDir)
		if fetchErr != nil {
			if isTransientClaimError(fetchErr.Error()) && retryAttempts < maxRecoveryRetryAttempts {
				transientClaimErrors++
				if err := sleepCtx(ctx, recoveryRetryBackoff); err != nil {
					return out, wrapStage(ctx, "retry", FailError, fmt.Errorf("backoff before retrying fetch %s: %w", code, err))
				}
				continue
			}
			return out, wrapStage(ctx, "retry", FailError, fmt.Errorf("retry fetch %s attempt %d: %w", code, retryAttempts, fetchErr))
		}
		if fetched.ID == "" {
			return out, fail("retry", FailVerification, "retry fetch response carried an empty transfer id")
		}
		if fetched.ID != code {
			return out, fail("retry", FailVerification, "retry fetch record id = %q, want share code %q", fetched.ID, code)
		}
		terminal, _, err := waitForTerminalTransfer(ctx, client.api, fetched.ID, "retry")
		if err != nil {
			return out, err
		}
		switch terminal.State {
		case "done":
			done = terminal
		case "failed":
			if isTransientClaimError(terminal.Error) && retryAttempts < maxRecoveryRetryAttempts {
				transientClaimErrors++
				if err := sleepCtx(ctx, recoveryRetryBackoff); err != nil {
					return out, wrapStage(ctx, "retry", FailError, fmt.Errorf("backoff before retrying fetch %s: %w", code, err))
				}
				continue
			}
			return out, fail("retry", FailVerification, "retry fetch %s attempt %d ended failed: %s", code, retryAttempts, terminal.Error)
		default:
			return out, fail("retry", FailVerification, "retry fetch %s attempt %d ended in state %q: %s", code, retryAttempts, terminal.State, terminal.Error)
		}
		break
	}
	retryDur := time.Since(retryStart)

	if done.Error != "" {
		return out, fail("verification", FailVerification, "completed fetch reported error %q", done.Error)
	}
	if done.FileName != fixtureName {
		return out, fail("verification", FailVerification, "completed fetch file_name = %q, want %q", done.FileName, fixtureName)
	}
	if done.Bytes != env.cfg.InterruptBytes {
		return out, fail("verification", FailVerification, "completed fetch received %d bytes, want %d", done.Bytes, env.cfg.InterruptBytes)
	}
	if done.Total != 0 && done.Total != env.cfg.InterruptBytes {
		return out, fail("verification", FailVerification, "completed fetch total = %d, want %d", done.Total, env.cfg.InterruptBytes)
	}
	if done.OutPath == "" || !samePath(done.OutPath, finalPath) {
		return out, fail("verification", FailVerification, "completed fetch out_path = %q, want %q", done.OutPath, finalPath)
	}
	if done.OutDir != "" && !samePath(done.OutDir, outDir) {
		return out, fail("verification", FailVerification, "completed fetch out_dir = %q, want %q", done.OutDir, outDir)
	}
	if err := verifyFile(finalPath, digest, env.cfg.InterruptBytes); err != nil {
		return out, fail("verification", FailVerification, "final fetched file: %v", err)
	}
	if state, ok, err := storage.LoadResume(outDir, code); err != nil {
		return out, fail("verification", FailVerification, "check resume checkpoint after completion: %v", err)
	} else if ok {
		return out, fail("verification", FailVerification, "resume checkpoint remains after completion at offset %d", state.Offset)
	}
	if err := requireNoResiduals(outDir, "verification"); err != nil {
		return out, err
	}

	remainingBytes := env.cfg.InterruptBytes - resume.Offset
	if remainingBytes < 0 {
		remainingBytes = 0
	}
	out.timing("interrupt", interruptDur)
	out.timing("cancel_to_checkpoint", cancelToCheckpoint)
	out.timing("retry", retryDur)
	out.metric("fixture_bytes", float64(env.cfg.InterruptBytes))
	out.metric("resume_offset", float64(resume.Offset))
	out.metric("resume_remaining_bytes", float64(remainingBytes))
	out.metric("interrupt_progress_bytes", float64(partialBytes))
	out.metric("interrupt_bytes_per_second", bytesPerSecond(partialBytes, interruptDur))
	out.metric("retry_bytes_per_second", bytesPerSecond(remainingBytes, retryDur))
	out.metric("retry_mib_per_second", mibPerSecond(remainingBytes, retryDur))
	out.metric("retry_attempts", float64(retryAttempts))
	out.metric("retry_transient_claim_errors", float64(transientClaimErrors))
	out.metric("discovery_known_addresses", float64(discoveryDevice.KnownAddressCount()))
	out.metric("discovery_polls", float64(discoveryPolls))
	out.metric("partial_polls", float64(partialPolls))
	out.metric("cancel_polls", float64(cancelPolls))
	out.metric("checkpoint_polls", float64(checkpointPolls))
	out.detail("route", "/v1/fetches")
	out.detail("discovery", "mDNS+LAN_DHT")
	out.detail("discovery_evidence_endpoint", "/v1/devices")
	out.detail("discovery_probe", "false")
	out.detail("static_peer_addresses", "none")
	out.detail("trust", "mutual_read")
	out.detail("shared_fixture", "inside_server_shared_dir")
	out.detail("disruption", "DELETE /v1/transfers/{id}")
	out.detail("resume", "storage_checkpoint")
	out.detail("resume_verified", "offset_gt_zero")
	out.detail("final_verified", "sha256+size")
	out.detail("retry_attempts", fmt.Sprintf("%d", retryAttempts))
	out.detail("retry_transient_claim_errors", fmt.Sprintf("%d", transientClaimErrors))
	out.detail("grace_ms", fmt.Sprintf("%.3f", roundMS(recoveryGrace)))
	return out, nil
}
