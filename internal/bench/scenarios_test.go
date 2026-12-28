package bench

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func runFakeBench(t *testing.T, l *fakeLauncher, cfg Config, workRoot string) *Report {
	t.Helper()
	t.Cleanup(l.Close)
	sampler := &scriptedSampler{
		cpuStep: time.Millisecond,
		rssBase: 8 << 20,
		rssStep: 512 << 10,
	}
	opts := runOptions{launcher: l, sampler: sampler}
	if workRoot != "" {
		opts.workRoot = workRoot
	}
	report, err := run(context.Background(), cfg, opts)
	if err != nil {
		t.Fatalf("run returned setup error: %v", err)
	}
	return report
}

func nodesByDevice(l *fakeLauncher, deviceName string) []*fakeNode {
	var out []*fakeNode
	for _, node := range l.Nodes() {
		if node.deviceName == deviceName {
			out = append(out, node)
		}
	}
	return out
}

func argValue(args []string, flag string) string {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == flag {
			return args[i+1]
		}
	}
	return ""
}

func envMap(env []string) map[string]string {
	out := make(map[string]string, len(env))
	for _, kv := range env {
		key, value, ok := strings.Cut(kv, "=")
		if ok {
			out[strings.ToUpper(key)] = value
		}
	}
	return out
}

func requireProcessesStopped(t *testing.T, l *fakeLauncher) {
	t.Helper()
	for i, proc := range l.Processes() {
		if proc.early {
			continue
		}
		select {
		case <-proc.done:
		default:
			t.Fatalf("process %d (pid %d) was still running after the run finished", i, proc.pid)
		}
	}
}

func TestAllScenariosHermetic(t *testing.T) {
	launcher := newFakeLauncher()
	workRoot := t.TempDir()
	cfg := newTestConfig(launcher)
	report := runFakeBench(t, launcher, cfg, workRoot)
	requirePassReport(t, report)

	if report.SchemaVersion != SchemaVersion {
		t.Fatalf("schema_version = %q, want %q", report.SchemaVersion, SchemaVersion)
	}
	if report.Summary.Total != len(allScenarios) || report.Summary.Passed != len(allScenarios) {
		t.Fatalf("summary = %+v, want %d passed", report.Summary, len(allScenarios))
	}
	if report.Config.Seed != cfg.Seed {
		t.Fatalf("config seed = %d, want %d", report.Config.Seed, cfg.Seed)
	}
	if report.Host.GOOS == "" || report.Host.NumCPU < 1 {
		t.Fatalf("host info incomplete: %+v", report.Host)
	}
	for i, name := range allScenarios {
		if report.Scenarios[i].Name != name {
			t.Fatalf("scenario[%d] = %q, want %q", i, report.Scenarios[i].Name, name)
		}
		if report.Scenarios[i].Method == "" {
			t.Fatalf("scenario %s has empty method", name)
		}
	}

	expectedTimings := map[string][]string{
		scenarioStartup:              {"startup"},
		scenarioDiscovery:            {"discovery"},
		scenarioStaticFallback:       {"evidence", "download"},
		scenarioPairing:              {"pairing"},
		scenarioFirstRetrieval:       {"retrieval"},
		scenarioThroughputSmall:      {"warmup", "transfer"},
		scenarioThroughputLarge:      {"warmup", "transfer"},
		scenarioDirectoryTransfer:    {"push"},
		scenarioIdleResources:        {"server_idle", "client_idle"},
		scenarioConcurrentTransfers:  {"wall", "file_00", "file_01"},
		scenarioRecoveryInterruption: {"interrupt", "cancel_to_checkpoint", "retry"},
	}
	expectedMethods := map[string]string{
		scenarioStartup:              "daemon_startup_status_ready",
		scenarioDiscovery:            "fresh_observer_peer_id_trust",
		scenarioStaticFallback:       "paired_read_download",
		scenarioPairing:              "invitation_direct_address",
		scenarioFirstRetrieval:       "paired_read_download",
		scenarioThroughputSmall:      "paired_read_download",
		scenarioThroughputLarge:      "paired_read_download",
		scenarioDirectoryTransfer:    "directory_push_verified",
		scenarioIdleResources:        "paired_idle_process_sampling",
		scenarioConcurrentTransfers:  "paired_read_download_concurrent",
		scenarioRecoveryInterruption: "share_code_fetch_cancel_resume",
	}
	for _, result := range report.Scenarios {
		if got, want := result.Method, expectedMethods[result.Name]; got != want {
			t.Errorf("scenario %s method = %q, want %q", result.Name, got, want)
		}
		for _, key := range expectedTimings[result.Name] {
			if _, ok := result.TimingsMS[key]; !ok {
				t.Errorf("scenario %s missing timing %q (timings=%v)", result.Name, key, result.TimingsMS)
			}
		}
		if result.Status != StatusPass {
			t.Errorf("scenario %s status = %q: %+v", result.Name, result.Status, result.Failure)
		}
		if result.StartedAt.IsZero() || result.FinishedAt.IsZero() || result.DurationMS < 0 {
			t.Errorf("scenario %s has incomplete timestamps: %+v", result.Name, result)
		}
		if result.Name == scenarioIdleResources {
			sampled := result.TimingsMS["server_idle"] + result.TimingsMS["client_idle"]
			if result.DurationMS < sampled || report.DurationMS < result.DurationMS {
				t.Errorf("inconsistent elapsed times (ms): sampled=%f idle=%f total=%f", sampled, result.DurationMS, report.DurationMS)
			}
		}
	}

	// Machine-readable report shape round-trips through JSON.
	raw, err := json.Marshal(report)
	if err != nil {
		t.Fatalf("marshal report: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal report: %v", err)
	}
	if decoded["schema_version"] != SchemaVersion || decoded["status"] != StatusPass {
		t.Fatalf("decoded report header = %v / %v", decoded["schema_version"], decoded["status"])
	}
	failures, ok := decoded["failures"].([]any)
	if !ok || len(failures) != 0 {
		t.Fatalf("decoded failures = %#v, want empty JSON array", decoded["failures"])
	}

	// Scenario details that distinguish real discovery, static fallback,
	// pairing, directory transfer, resources, concurrency, and recovery.
	discovery := scenarioByName(t, report, scenarioDiscovery)
	if discovery.Metrics["poll_attempts"] != 2 || discovery.Metrics["known_addresses"] != 1 {
		t.Fatalf("discovery metrics = %v, want 2 polls and 1 known address", discovery.Metrics)
	}
	if discovery.Details["evidence_endpoint"] != "/v1/devices" ||
		discovery.Details["probe"] != "false" ||
		discovery.Details["trust"] != "peer_id_only" ||
		discovery.Details["alias_supplied"] != "false" ||
		discovery.Details["static_peer_addresses"] != "none" {
		t.Fatalf("discovery details = %v", discovery.Details)
	}
	staticFallback := scenarioByName(t, report, scenarioStaticFallback)
	if staticFallback.Metrics["known_addresses"] != 1 ||
		staticFallback.Details["source"] != "--peer" ||
		staticFallback.Details["immediate"] != "true" ||
		staticFallback.Details["discovery_poll"] != "skipped" {
		t.Fatalf("static fallback result = metrics %v details %v", staticFallback.Metrics, staticFallback.Details)
	}
	pairing := scenarioByName(t, report, scenarioPairing)
	if pairing.Details["route"] != "/v1/pairing/redeem-from/{peer_id}" ||
		pairing.Details["discovery"] != "none" ||
		pairing.Details["static_peer_addresses"] != "none" ||
		pairing.Details["trust"] != "mutual" {
		t.Fatalf("pairing details = %v", pairing.Details)
	}
	directory := scenarioByName(t, report, scenarioDirectoryTransfer)
	if directory.Metrics["files"] != float64(cfg.DirectoryFiles) ||
		directory.Metrics["payload_bytes"] != float64(cfg.DirectoryBytes) ||
		directory.Metrics["archive_bytes"] <= 0 ||
		directory.Details["receiver_tree_verified"] != "true" ||
		directory.Details["source_tree_intact"] != "true" {
		t.Fatalf("directory metrics/details = %v / %v", directory.Metrics, directory.Details)
	}
	idle := scenarioByName(t, report, scenarioIdleResources)
	if idle.Details["sampler"] != "injected" ||
		idle.Metrics["server_samples"] < 2 ||
		idle.Metrics["client_samples"] < 2 ||
		idle.Metrics["server_rss_max_bytes"] < idle.Metrics["server_rss_bytes"] {
		t.Fatalf("idle metrics/details = %v / %v", idle.Metrics, idle.Details)
	}
	concurrent := scenarioByName(t, report, scenarioConcurrentTransfers)
	if concurrent.Metrics["files"] != float64(cfg.ConcurrentFiles) ||
		concurrent.Metrics["total_bytes"] != float64(int64(cfg.ConcurrentFiles)*cfg.ConcurrentBytes) {
		t.Fatalf("concurrent metrics = %v", concurrent.Metrics)
	}
	recovery := scenarioByName(t, report, scenarioRecoveryInterruption)
	if recovery.Metrics["resume_offset"] <= 0 ||
		recovery.Metrics["retry_attempts"] != 2 ||
		recovery.Metrics["retry_transient_claim_errors"] != 1 ||
		recovery.Details["final_verified"] != "sha256+size" ||
		recovery.Details["resume_verified"] != "offset_gt_zero" {
		t.Fatalf("recovery metrics/details = %v / %v", recovery.Metrics, recovery.Details)
	}

	// Process isolation, unique disposable profiles, and cleanup.
	specs := launcher.Specs()
	if len(specs) != 21 {
		t.Fatalf("started %d fake daemons, want 21", len(specs))
	}
	tokens := make(map[string]bool)
	profiles := make(map[string]bool)
	overrideKeys := []string{
		"HOME", "USERPROFILE", "APPDATA", "LOCALAPPDATA",
		"XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME",
		"TMP", "TEMP", "TMPDIR",
	}
	for i, spec := range specs {
		parsed, err := parseFakeArgs(spec.Args)
		if err != nil {
			t.Fatalf("spec %d args invalid: %v", i, err)
		}
		if parsed.addr != "127.0.0.1:0" || parsed.lan != "true" || parsed.bootstrap != "none" || parsed.p2pPort != "0" {
			t.Fatalf("spec %d not hermetic: %+v", i, parsed)
		}
		if tokens[parsed.token] {
			t.Fatalf("spec %d reused token %q", i, parsed.token)
		}
		tokens[parsed.token] = true
		if profiles[parsed.dataDir] || profiles[parsed.configPath] {
			t.Fatalf("spec %d reused a profile path: data=%s config=%s", i, parsed.dataDir, parsed.configPath)
		}
		profiles[parsed.dataDir] = true
		profiles[parsed.configPath] = true
		for _, p := range []string{parsed.configPath, parsed.dataDir, spec.Dir} {
			if !pathWithinRoot(p, workRoot) {
				t.Fatalf("spec %d path %s is not inside scenario work root %s", i, p, workRoot)
			}
		}
		for _, p := range parsed.sharedDirs {
			if !pathWithinRoot(p, workRoot) {
				t.Fatalf("spec %d shared dir %s is outside work root %s", i, p, workRoot)
			}
		}
		env := envMap(spec.Env)
		for _, key := range overrideKeys {
			val, ok := env[key]
			if !ok {
				t.Fatalf("spec %d env missing isolated %s", i, key)
			}
			if !pathWithinRoot(val, workRoot) {
				t.Fatalf("spec %d env %s=%s escapes work root %s", i, key, val, workRoot)
			}
		}
		for key := range env {
			if strings.HasPrefix(key, "LANTERN_") || strings.HasPrefix(key, "LANTERND_") {
				t.Fatalf("spec %d env leaked host variable %s", i, key)
			}
		}
	}

	// Every request used the disposable profile token, and nothing probed.
	for _, node := range launcher.Nodes() {
		for _, req := range node.Requests() {
			if req.Auth != "Bearer "+node.token {
				t.Fatalf("node %s request %s %s used unexpected auth %q", node.peerID, req.Method, req.Path, req.Auth)
			}
			if strings.Contains(strings.ToLower(req.RawQuery), "probe=") {
				t.Fatalf("node %s issued a probe request: %s?%s", node.peerID, req.Path, req.RawQuery)
			}
		}
	}

	observers := nodesByDevice(launcher, "bench-discovery-observer")
	if len(observers) != 1 {
		t.Fatalf("found %d discovery observers, want 1", len(observers))
	}
	observer := observers[0]
	devicePolls := 0
	for _, req := range observer.Requests() {
		if strings.HasPrefix(req.Path, "/v1/peers") {
			t.Fatalf("discovery observer used peer endpoint %s", req.Path)
		}
		switch req.Path {
		case "/v1/status", "/v1/trust":
		case "/v1/devices":
			devicePolls++
			if req.Method != "GET" || req.RawQuery != "" {
				t.Fatalf("discovery observer device request = %s?%s, want plain GET", req.Method, req.RawQuery)
			}
		default:
			t.Fatalf("discovery observer requested unexpected path %s", req.Path)
		}
		if req.Method == "POST" && req.Path == "/v1/trust" {
			var body map[string]any
			if err := json.Unmarshal([]byte(req.Body), &body); err != nil {
				t.Fatalf("decode observer trust body: %v", err)
			}
			if _, hasAlias := body["alias"]; hasAlias {
				t.Fatalf("discovery trust add included alias: %s", req.Body)
			}
		}
	}
	if devicePolls != 2 {
		t.Fatalf("discovery observer made %d device polls, want 2", devicePolls)
	}

	staticClients := nodesByDevice(launcher, "bench-static-client")
	if len(staticClients) != 1 {
		t.Fatalf("found %d static clients, want 1", len(staticClients))
	}
	staticDeviceCalls := 0
	for _, req := range staticClients[0].Requests() {
		if req.Method == "GET" && req.Path == "/v1/devices" {
			staticDeviceCalls++
			if req.RawQuery != "" {
				t.Fatalf("static fallback device request had query %q", req.RawQuery)
			}
		}
	}
	if staticDeviceCalls != 1 {
		t.Fatalf("static fallback made %d device calls, want immediate single call", staticDeviceCalls)
	}

	for _, node := range launcher.Nodes() {
		if strings.HasPrefix(node.deviceName, "bench-pair-") {
			for _, req := range node.Requests() {
				if req.Path == "/v1/devices" || strings.HasPrefix(req.Path, "/v1/peers") {
					t.Fatalf("pairing node %s used discovery-dependent path %s", node.deviceName, req.Path)
				}
			}
		}
	}

	recoveryClients := nodesByDevice(launcher, "bench-recovery-client")
	if len(recoveryClients) != 1 {
		t.Fatalf("found %d recovery clients, want 1", len(recoveryClients))
	}
	fetchPosts := 0
	cancelDeletes := 0
	for _, req := range recoveryClients[0].Requests() {
		switch {
		case req.Method == "POST" && req.Path == "/v1/fetches":
			fetchPosts++
		case req.Method == "DELETE" && strings.HasPrefix(req.Path, "/v1/transfers/"):
			cancelDeletes++
		}
	}
	if fetchPosts != 3 || cancelDeletes != 1 {
		t.Fatalf("recovery client made %d fetch posts and %d cancels, want 3 and 1", fetchPosts, cancelDeletes)
	}

	requireProcessesStopped(t, launcher)
	entries, err := os.ReadDir(workRoot)
	if err != nil {
		t.Fatalf("read work root after run: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("scenario directories were not cleaned up: %v", entries)
	}
}

func TestDiscoveryVersusStaticFallbackEvidence(t *testing.T) {
	launcher := newFakeLauncher()
	workRoot := t.TempDir()
	cfg := newTestConfig(launcher, scenarioDiscovery, scenarioStaticFallback)
	report := runFakeBench(t, launcher, cfg, workRoot)
	requirePassReport(t, report)
	if report.Summary.Total != 2 || report.Summary.Passed != 2 {
		t.Fatalf("summary = %+v", report.Summary)
	}

	discovery := scenarioByName(t, report, scenarioDiscovery)
	if discovery.Metrics["poll_attempts"] != 2 || discovery.Metrics["known_addresses"] != 1 {
		t.Fatalf("discovery metrics = %v", discovery.Metrics)
	}
	if discovery.Details["evidence_endpoint"] != "/v1/devices" ||
		discovery.Details["probe"] != "false" ||
		discovery.Details["trust"] != "peer_id_only" ||
		discovery.Details["alias_supplied"] != "false" ||
		discovery.Details["static_peer_addresses"] != "none" ||
		discovery.Details["required_online"] != "false" {
		t.Fatalf("discovery details = %v", discovery.Details)
	}
	if discovery.TimingsMS["discovery"] <= 0 {
		t.Fatalf("discovery timing = %v, want positive", discovery.TimingsMS["discovery"])
	}

	staticFallback := scenarioByName(t, report, scenarioStaticFallback)
	if staticFallback.Metrics["known_addresses"] != 1 ||
		staticFallback.Details["source"] != "--peer" ||
		staticFallback.Details["evidence_endpoint"] != "/v1/devices" ||
		staticFallback.Details["probe"] != "false" ||
		staticFallback.Details["immediate"] != "true" ||
		staticFallback.Details["discovery_poll"] != "skipped" {
		t.Fatalf("static fallback = metrics %v details %v", staticFallback.Metrics, staticFallback.Details)
	}
	if _, ok := staticFallback.TimingsMS["evidence"]; !ok {
		t.Fatalf("static fallback missing evidence timing: %v", staticFallback.TimingsMS)
	}

	observer := nodesByDevice(launcher, "bench-discovery-observer")
	if len(observer) != 1 {
		t.Fatalf("discovery observers = %d, want 1", len(observer))
	}
	var devicesPaths []string
	for _, req := range observer[0].Requests() {
		if strings.HasPrefix(req.Path, "/v1/peers") {
			t.Fatalf("observer never discovered through /v1/peers: %s", req.Path)
		}
		if req.Path == "/v1/devices" {
			if req.RawQuery != "" {
				t.Fatalf("observer device poll had query %q", req.RawQuery)
			}
			devicesPaths = append(devicesPaths, req.Method)
			if req.Method == "GET" && len(devicesPaths) == 1 {
				// Two trusted devices should not appear before discovery.
				// Fake daemon returns known_addresses=0 on the first poll.
			}
		}
	}
	if len(devicesPaths) != 2 {
		t.Fatalf("observer device polls = %d, want 2", len(devicesPaths))
	}
	for _, spec := range launcher.Specs() {
		parsed, err := parseFakeArgs(spec.Args)
		if err != nil {
			t.Fatalf("parse spec: %v", err)
		}
		if parsed.deviceName == "bench-discovery-observer" || parsed.deviceName == "bench-discovery-server" {
			if len(parsed.peers) != 0 {
				t.Fatalf("discovery profile %s had static peers %v", parsed.deviceName, parsed.peers)
			}
		}
	}

	clients := nodesByDevice(launcher, "bench-static-client")
	if len(clients) != 1 {
		t.Fatalf("static clients = %d, want 1", len(clients))
	}
	deviceCalls := 0
	for _, req := range clients[0].Requests() {
		if req.Method == "GET" && req.Path == "/v1/devices" {
			deviceCalls++
			if req.RawQuery != "" {
				t.Fatalf("static fallback device query = %q", req.RawQuery)
			}
		}
	}
	if deviceCalls != 1 {
		t.Fatalf("static fallback device calls = %d, want immediate single call", deviceCalls)
	}
	servers := nodesByDevice(launcher, "bench-static-server")
	if len(servers) != 1 {
		t.Fatalf("static servers = %d, want 1", len(servers))
	}
	var staticClientPeers []string
	for _, spec := range launcher.Specs() {
		parsed, err := parseFakeArgs(spec.Args)
		if err != nil {
			t.Fatalf("parse spec: %v", err)
		}
		if parsed.deviceName == "bench-static-client" {
			staticClientPeers = parsed.peers
		}
	}
	if len(staticClientPeers) != 1 || !strings.Contains(staticClientPeers[0], "/ip4/127.0.0.1/tcp/") ||
		!strings.HasSuffix(staticClientPeers[0], "/p2p/"+servers[0].peerID) {
		t.Fatalf("static fallback peer args = %v, want loopback multiaddr for %s", staticClientPeers, servers[0].peerID)
	}
	requireProcessesStopped(t, launcher)
}

func TestPairingFailureIsolationAndFreshness(t *testing.T) {
	launcher := newFakeLauncher()
	launcher.world.failNextPairing = true
	workRoot := t.TempDir()
	cfg := newTestConfig(launcher, scenarioPairing, scenarioFirstRetrieval)
	report := runFakeBench(t, launcher, cfg, workRoot)

	if report.Status != StatusFail {
		t.Fatalf("report status = %q, want fail because pairing was forced to fail", report.Status)
	}
	if report.Summary.Total != 2 || report.Summary.Passed != 1 || report.Summary.Failed != 1 {
		t.Fatalf("summary = %+v, want 1 pass / 1 fail", report.Summary)
	}
	if len(report.Failures) != 1 {
		t.Fatalf("failures = %+v, want exactly 1", report.Failures)
	}
	failure := report.Failures[0]
	if failure.Scenario != scenarioPairing || failure.Stage != "pairing" || failure.Kind != FailError {
		t.Fatalf("failure = %+v, want pairing/error", failure)
	}
	if !strings.Contains(failure.Message, "simulated pairing failure") {
		t.Fatalf("failure message = %q", failure.Message)
	}
	first := report.Scenarios[0]
	if first.Status != StatusFail || first.Failure == nil {
		t.Fatalf("first pairing result = %+v", first)
	}
	if len(first.Failure.DaemonLogs) == 0 {
		t.Fatal("failed scenario did not attach daemon logs")
	}
	foundListeningLog := false
	for _, log := range first.Failure.DaemonLogs {
		if strings.Contains(log, "lantern daemon listening on http://") {
			foundListeningLog = true
		}
	}
	if !foundListeningLog {
		t.Fatalf("daemon logs missing readiness line: %+v", first.Failure.DaemonLogs)
	}
	if report.Scenarios[1].Status != StatusPass {
		t.Fatalf("first retrieval after pairing failure did not pass: %+v", report.Scenarios[1])
	}
	entries, err := os.ReadDir(workRoot)
	if err != nil {
		t.Fatalf("read work root: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("failed scenario left directories behind: %v", entries)
	}

	// A later, independent invocation with fresh profiles succeeds even though
	// the previous pairing failed, and neither run's identity leaks into the
	// other.
	cfg2 := newTestConfig(launcher, scenarioPairing)
	report2 := runFakeBench(t, launcher, cfg2, workRoot)
	requirePassReport(t, report2)
	if report2.Summary.Total != 1 || report2.Summary.Passed != 1 {
		t.Fatalf("second report summary = %+v", report2.Summary)
	}
	if report2.Scenarios[0].Method != "invitation_direct_address" {
		t.Fatalf("second pairing method = %q", report2.Scenarios[0].Method)
	}

	pairServers := nodesByDevice(launcher, "bench-pair-server")
	pairClients := nodesByDevice(launcher, "bench-pair-client")
	if len(pairServers) != 2 || len(pairClients) != 2 {
		t.Fatalf("pairing nodes = %d servers / %d clients, want 2 each", len(pairServers), len(pairClients))
	}
	seenTokens := make(map[string]bool)
	seenPeers := make(map[string]bool)
	for _, node := range append(append([]*fakeNode(nil), pairServers...), pairClients...) {
		if seenTokens[node.token] {
			t.Fatalf("pairing reused token %q", node.token)
		}
		if seenPeers[node.peerID] {
			t.Fatalf("pairing reused peer ID %q", node.peerID)
		}
		seenTokens[node.token] = true
		seenPeers[node.peerID] = true
		for _, req := range node.Requests() {
			if req.Path == "/v1/devices" || strings.HasPrefix(req.Path, "/v1/peers") {
				t.Fatalf("pairing node %s used discovery-dependent path %s", node.deviceName, req.Path)
			}
		}
	}
	// Neither run's pairing state leaked into the other run.
	if _, ok := pairClients[0].trustEntry(pairServers[1].peerID); ok {
		t.Fatal("failed pairing poisoned the later pairing profile with another peer")
	}
	if _, ok := pairClients[1].trustEntry(pairServers[0].peerID); ok {
		t.Fatal("later pairing profile carried trust from the failed pairing")
	}

	requireProcessesStopped(t, launcher)
	entries, err = os.ReadDir(workRoot)
	if err != nil {
		t.Fatalf("read work root: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("scenario directories were not cleaned up: %v", entries)
	}
}

func TestFailureReportTimeoutAndContinue(t *testing.T) {
	launcher := newFakeLauncher()
	launcher.world.discoveryBlocked = true
	workRoot := t.TempDir()
	cfg := newTestConfig(launcher, scenarioDiscovery, scenarioFirstRetrieval)
	cfg.DiscoveryTimeout = 40 * time.Millisecond
	cfg.PollInterval = 5 * time.Millisecond
	report := runFakeBench(t, launcher, cfg, workRoot)

	if report.Status != StatusFail {
		t.Fatalf("status = %q, want fail", report.Status)
	}
	if report.Summary.Total != 2 || report.Summary.Passed != 1 || report.Summary.Failed != 1 {
		t.Fatalf("summary = %+v", report.Summary)
	}
	if len(report.Failures) != 1 {
		t.Fatalf("failures = %+v", report.Failures)
	}
	failure := report.Failures[0]
	if failure.Scenario != scenarioDiscovery || failure.Stage != "discovery" || failure.Kind != FailTimeout {
		t.Fatalf("failure = %+v, want discovery timeout", failure)
	}
	if !strings.Contains(failure.Message, "known addresses") || !strings.Contains(failure.Message, "polls=") {
		t.Fatalf("timeout message missing diagnostic detail: %q", failure.Message)
	}
	failed := report.Scenarios[0]
	if failed.Name != scenarioDiscovery || failed.Status != StatusFail || failed.Method != "fresh_observer_peer_id_trust" {
		t.Fatalf("failed discovery result = %+v", failed)
	}
	if failed.Failure == nil || failed.Failure.Kind != FailTimeout {
		t.Fatalf("failed result failure = %+v", failed.Failure)
	}
	if len(failed.Failure.DaemonLogs) == 0 {
		t.Fatal("timed-out discovery did not attach daemon logs")
	}
	if report.Scenarios[1].Name != scenarioFirstRetrieval || report.Scenarios[1].Status != StatusPass {
		t.Fatalf("first retrieval after timeout did not pass: %+v", report.Scenarios[1])
	}

	raw, err := json.Marshal(report)
	if err != nil {
		t.Fatalf("marshal failing report: %v", err)
	}
	var decoded Report
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal failing report: %v", err)
	}
	if decoded.Status != StatusFail || len(decoded.Failures) != 1 {
		t.Fatalf("decoded report lost failure detail: %+v", decoded)
	}
	if decoded.Failures[0].Kind != FailTimeout || decoded.Scenarios[0].Failure == nil {
		t.Fatalf("decoded report kind/scenario failure = %+v / %+v", decoded.Failures[0], decoded.Scenarios[0].Failure)
	}

	requireProcessesStopped(t, launcher)
	entries, err := os.ReadDir(workRoot)
	if err != nil {
		t.Fatalf("read work root: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("failed scenario left directories behind: %v", entries)
	}
}

func TestLauncherAndStartupFailureKinds(t *testing.T) {
	t.Run("launcher error", func(t *testing.T) {
		launcher := newFakeLauncher()
		launcher.startErr = errors.New("spawn refused")
		workRoot := t.TempDir()
		cfg := newTestConfig(launcher, scenarioStartup)
		report := runFakeBench(t, launcher, cfg, workRoot)
		if report.Status != StatusFail || len(report.Failures) != 1 {
			t.Fatalf("report = %+v", report)
		}
		failure := report.Failures[0]
		if failure.Scenario != scenarioStartup || failure.Stage != "startup" || failure.Kind != FailProcess {
			t.Fatalf("failure = %+v, want startup/process", failure)
		}
		if !strings.Contains(failure.Message, "spawn refused") {
			t.Fatalf("failure message = %q", failure.Message)
		}
		if report.Scenarios[0].Failure == nil || report.Scenarios[0].Failure.Kind != FailProcess {
			t.Fatalf("scenario failure = %+v", report.Scenarios[0].Failure)
		}
		entries, err := os.ReadDir(workRoot)
		if err != nil {
			t.Fatalf("read work root: %v", err)
		}
		if len(entries) != 0 {
			t.Fatalf("scenario dir not cleaned after launch error: %v", entries)
		}
	})

	t.Run("process exits early", func(t *testing.T) {
		launcher := newFakeLauncher()
		launcher.exitErr = errors.New("exit status 7")
		workRoot := t.TempDir()
		cfg := newTestConfig(launcher, scenarioStartup)
		report := runFakeBench(t, launcher, cfg, workRoot)
		if report.Status != StatusFail || len(report.Failures) != 1 {
			t.Fatalf("report = %+v", report)
		}
		failure := report.Failures[0]
		if failure.Stage != "startup" || failure.Kind != FailProcess {
			t.Fatalf("failure = %+v", failure)
		}
		if !strings.Contains(failure.Message, "exited before becoming ready") ||
			!strings.Contains(failure.Message, "exit status 7") {
			t.Fatalf("failure message = %q", failure.Message)
		}
		requireProcessesStopped(t, launcher)
	})

	t.Run("readiness timeout", func(t *testing.T) {
		launcher := newFakeLauncher()
		launcher.quiet = true
		workRoot := t.TempDir()
		cfg := newTestConfig(launcher, scenarioStartup)
		cfg.StartupTimeout = 30 * time.Millisecond
		cfg.PollInterval = 2 * time.Millisecond
		report := runFakeBench(t, launcher, cfg, workRoot)
		if report.Status != StatusFail || len(report.Failures) != 1 {
			t.Fatalf("report = %+v", report)
		}
		failure := report.Failures[0]
		if failure.Stage != "startup" || failure.Kind != FailTimeout {
			t.Fatalf("failure = %+v, want startup/timeout", failure)
		}
		if !strings.Contains(failure.Message, "did not become ready") {
			t.Fatalf("failure message = %q", failure.Message)
		}
		requireProcessesStopped(t, launcher)
		entries, err := os.ReadDir(workRoot)
		if err != nil {
			t.Fatalf("read work root: %v", err)
		}
		if len(entries) != 0 {
			t.Fatalf("scenario dir not cleaned after readiness timeout: %v", entries)
		}
	})
}

func TestRunScenarioRecoversPanic(t *testing.T) {
	launcher := newFakeLauncher()
	t.Cleanup(launcher.Close)
	cfg, err := normalizeConfig(newTestConfig(launcher, scenarioStartup))
	if err != nil {
		t.Fatalf("normalize config: %v", err)
	}
	workRoot := t.TempDir()
	fn := func(ctx context.Context, env *scenarioEnv) (scenarioOutcome, error) {
		panic("boom")
	}
	result, failure := runScenario(context.Background(), cfg, scenarioStartup, fn, workRoot, launcher, nil)
	if failure == nil || failure.Kind != FailPanic || failure.Stage != "scenario" {
		t.Fatalf("failure = %+v, want scenario/panic", failure)
	}
	if !strings.Contains(failure.Message, "boom") || !strings.Contains(failure.Message, "goroutine") {
		t.Fatalf("panic message missing stack: %q", failure.Message)
	}
	if result.Status != StatusFail || result.Failure == nil {
		t.Fatalf("result = %+v", result)
	}
	if _, err := os.Stat(filepath.Join(workRoot, scenarioStartup)); !os.IsNotExist(err) {
		t.Fatalf("panic scenario directory still exists (err=%v)", err)
	}
}

func TestRunWithDefaultWorkRootCleansUp(t *testing.T) {
	launcher := newFakeLauncher()
	t.Cleanup(launcher.Close)
	cfg := newTestConfig(launcher, scenarioStartup)
	sampler := &scriptedSampler{cpuStep: time.Millisecond, rssBase: 8 << 20}
	report, err := run(context.Background(), cfg, runOptions{launcher: launcher, sampler: sampler})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	requirePassReport(t, report)
	specs := launcher.Specs()
	if len(specs) != 1 {
		t.Fatalf("specs = %d, want 1", len(specs))
	}
	parsed, err := parseFakeArgs(specs[0].Args)
	if err != nil {
		t.Fatalf("parse spec: %v", err)
	}
	workRoot := filepath.Dir(filepath.Dir(filepath.Dir(filepath.Dir(parsed.configPath))))
	if !strings.Contains(filepath.Base(workRoot), "lantern-bench-") {
		t.Fatalf("derived work root %s does not look like a default benchmark root", workRoot)
	}
	if _, err := os.Stat(workRoot); !os.IsNotExist(err) {
		t.Fatalf("default work root %s was not removed (err=%v)", workRoot, err)
	}
	requireProcessesStopped(t, launcher)
}

func TestIdleSamplerFailureIsReported(t *testing.T) {
	launcher := newFakeLauncher()
	t.Cleanup(launcher.Close)
	cfg := newTestConfig(launcher, scenarioIdleResources)
	workRoot := t.TempDir()
	// The first Sample call (the initial reading) succeeds; the next one fails.
	sampler := &scriptedSampler{cpuStep: time.Millisecond, rssBase: 8 << 20, failAfter: 1}
	report, err := run(context.Background(), cfg, runOptions{launcher: launcher, sampler: sampler, workRoot: workRoot})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if report.Status != StatusFail || len(report.Failures) != 1 {
		t.Fatalf("report = %+v", report)
	}
	failure := report.Failures[0]
	if failure.Stage != "idle" || failure.Kind != FailError || !strings.Contains(failure.Message, "simulated sampler failure") {
		t.Fatalf("failure = %+v", failure)
	}
	requireProcessesStopped(t, launcher)
}
