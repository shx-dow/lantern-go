package bench

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/shx-dow/lantern-go/internal/daemon"
	"github.com/shx-dow/lantern-go/internal/testutil"
	"github.com/shx-dow/lantern-go/pkg/lanternclient"
)

// TestDeviceLifecycle is opt-in. Run in an isolated Linux network namespace
// with loopback up. Only the disposable children receive process signals.
func TestDeviceLifecycle(t *testing.T) {
	binary := os.Getenv("LANTERN_LIFECYCLE_BINARY")
	if binary == "" {
		t.Skip("set LANTERN_LIFECYCLE_BINARY to run the real daemon lifecycle trial")
	}
	idle := 15 * time.Second
	if raw := os.Getenv("LANTERN_LIFECYCLE_IDLE"); raw != "" {
		var err error
		idle, err = time.ParseDuration(raw)
		if err != nil || idle < time.Second || idle > 24*time.Hour {
			t.Fatal("LANTERN_LIFECYCLE_IDLE must be between 1s and 24h")
		}
	}
	cfg := DefaultConfig()
	cfg.LanternBinary = binary
	if previous := os.Getenv("LANTERN_LIFECYCLE_PREVIOUS"); previous != "" {
		cfg.LanternBinary = previous
	}
	if !filepath.IsAbs(binary) || !filepath.IsAbs(cfg.LanternBinary) {
		t.Fatal("use absolute binary paths")
	}
	parent, stop := signal.NotifyContext(t.Context(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(parent, idle+cfg.ScenarioTimeout)
	defer cancel()
	env, err := newScenarioEnv(ctx, cfg, "lifecycle", t.TempDir(), execLauncher{}, platformSampler{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := env.cleanup(); err != nil {
			t.Error(err)
		}
	})

	// Keep both fixtures on disk so a revoked root cannot pass as a missing file.
	oldRoot, newRoot := filepath.Join(env.dir, "original"), filepath.Join(env.dir, "replacement")
	digests := map[string]string{}
	for i, root := range []string{oldRoot, newRoot} {
		if err := os.Mkdir(root, 0700); err != nil {
			t.Fatal(err)
		}
		digests[root], err = makeFixture(filepath.Join(root, "sample.bin"), cfg.SmallBytes, cfg.Seed+uint64(i))
		if err != nil {
			t.Fatal(err)
		}
	}
	profile, err := createProfile(env.dir, "server")
	if err != nil {
		t.Fatal(err)
	}
	profile.Token, err = daemon.LoadOrCreateToken(profile.DataDir, "")
	if err != nil {
		t.Fatal(err)
	}
	save := func(root string) {
		t.Helper()
		if err := daemon.WriteConfigFile(profile.ConfigPath, daemon.ConfigFile{SharedDirs: []string{root}}); err != nil {
			t.Fatal(err)
		}
	}
	save(oldRoot)
	spec := nodeSpec{Name: "server", TokenFile: true, AllowWrites: true, P2PPort: testutil.FreeLoopbackPort(t)}
	server, err := env.startNodeOnProfile(ctx, spec, profile)
	if err != nil {
		t.Fatal(err)
	}
	id := server.status.PeerID
	duplicateCtx, finish := context.WithTimeout(ctx, 5*time.Second)
	duplicate := exec.CommandContext(duplicateCtx, cfg.LanternBinary, buildDaemonArgs(profile, spec)...)
	duplicate.Env, duplicate.Dir = buildDaemonEnv(profile), profile.WorkDir
	output, err := duplicate.CombinedOutput()
	finish()
	if err == nil || !strings.Contains(string(output), "already owns the identity") {
		t.Fatalf("expected identity lock refusal, got %v", err)
	}

	// Exercise the current client even when upgrading an older provider.
	env.cfg.LanternBinary = binary
	client, err := env.startNode(ctx, nodeSpec{Name: "client"})
	if err != nil {
		t.Fatal(err)
	}
	inv, err := server.api.PairInvite(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.api.PairRedeemFromAddresses(ctx, inv.Invitation, id, server.status.Addrs); err != nil {
		t.Fatal(err)
	}
	api := lanternclient.New(client.api.base, client.profile.Token)
	check := func(stage, root string) {
		t.Helper()
		checkCtx, done := context.WithTimeout(ctx, 20*time.Second)
		defer done()
		start := time.Now()
		st, err := server.api.Status(checkCtx)
		if err != nil || st.PeerID != id || !slices.Equal(st.SharedDirs, []string{root}) {
			t.Fatalf("%s: identity or roots changed unexpectedly, status error %v", stage, err)
		}
		if err := requireTrusted(checkCtx, server, client.status.PeerID, "read"); err != nil {
			t.Fatal(err)
		}
		if err := requireTrusted(checkCtx, client, id, "read"); err != nil {
			t.Fatal(err)
		}
		dest := filepath.Join(env.dir, "downloads", stage)
		_, _, err = downloadVerified(checkCtx, client, server, filepath.Join(root, "sample.bin"), dest, digests[root], cfg.SmallBytes, true)
		if err != nil {
			t.Fatalf("%s: %v", stage, err)
		}
		logLanStage(t, stage, time.Since(start))
		// The device permits writes. Its read-only grant must still deny this peer.
		target := filepath.Join(root, "forbidden.bin")
		_, err = api.PushContext(checkCtx, id, filepath.Join(dest, "sample.bin"), target, false)
		if err == nil || !strings.Contains(err.Error(), "does not allow writes") {
			t.Fatalf("%s: expected tier refusal, got %v", stage, err)
		}
		if _, err := os.Stat(target); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s: unexpected write or stat error: %v", stage, err)
		}
	}
	check("initial", oldRoot)
	stats, err := measureIdle(ctx, env.sampler, server.PID(), idle)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("idle_ms=%.0f samples=%d cpu_ms=%.0f cpu_pct=%.3f rss_avg=%d rss_max=%d rss_final=%d",
		stats.ElapsedMS, stats.Samples, stats.CPUTimeMS, stats.CPUPercent, stats.RSSAvgBytes, stats.RSSMaxBytes, stats.RSSBytes)
	check("after_idle", oldRoot)
	pauseDaemons(t, ctx, time.Second, server)
	check("after_pause", oldRoot)
	pauseDaemons(t, ctx, 15*time.Second, server, client)
	check("after_joint_pause", oldRoot)

	// Kill the provider abruptly. Its peer stays up and does not pair again.
	start := time.Now()
	server, err = env.restartNode(ctx, server, spec)
	if err != nil {
		t.Fatal(err)
	}
	logLanStage(t, "crash_to_ready", time.Since(start))
	// The client's last validated connection may predate the crash. Report
	// the first read separately from the subsequent, explicit download.
	probeCtx, endProbe := context.WithTimeout(ctx, 10*time.Second)
	start = time.Now()
	probe, err := api.ReadContext(probeCtx, id, filepath.Join(oldRoot, "sample.bin"), 0, 1)
	endProbe()
	t.Logf("first_read_after_crash duration=%s err=%v", time.Since(start).Round(time.Millisecond), err)
	if err != nil {
		var apiErr *lanternclient.APIError
		if !errors.As(err, &apiErr) || apiErr.Code != 502 || !strings.Contains(err.Error(), "reset") {
			t.Fatalf("unexpected first read error: %v", err)
		}
	} else if len(probe.Data) != 1 {
		t.Fatal("first read after crash returned the wrong length")
	}
	check("after_crash", oldRoot)
	save(newRoot)
	check("before_config_restart", oldRoot)
	if err := server.proc.(*execProcess).cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case <-server.done:
		if server.waitErr != nil {
			t.Fatalf("unclean shutdown: %v", server.waitErr)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("shutdown timed out")
	}
	server, err = env.restartNode(ctx, server, spec)
	if err != nil {
		t.Fatal(err)
	}
	check("after_config_restart", newRoot)
	if _, err := api.ReadContext(ctx, id, filepath.Join(oldRoot, "sample.bin"), 0, 1); err == nil || !strings.Contains(err.Error(), "outside shared dirs") {
		t.Fatalf("expected removed root refusal, got %v", err)
	}
}

func pauseDaemons(t *testing.T, ctx context.Context, duration time.Duration, nodes ...*daemonNode) {
	t.Helper()
	for _, node := range nodes {
		proc := node.proc.(*execProcess).cmd.Process
		if err := proc.Signal(syscall.SIGSTOP); err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := proc.Signal(syscall.SIGCONT); err != nil {
				t.Error(err)
			}
		}()
	}
	if err := sleepCtx(ctx, duration); err != nil {
		t.Fatal(err)
	}
}
