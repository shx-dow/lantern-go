package bench

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestSustainedReads keeps both processes alive across all downloads. Run
// explicitly in an isolated network namespace as described in docs/performance.md.
func TestSustainedReads(t *testing.T) {
	cfg := DefaultConfig()
	cfg.LanternBinary = os.Getenv("LANTERN_PERF_BINARY")
	if cfg.LanternBinary == "" {
		t.Skip("set LANTERN_PERF_BINARY for the five-minute trial")
	}
	if !filepath.IsAbs(cfg.LanternBinary) {
		t.Fatal("use an absolute binary path")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Minute)
	defer cancel()
	env, err := newScenarioEnv(ctx, cfg, "sustained", t.TempDir(), execLauncher{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := env.cleanup(); err != nil {
			t.Error(err)
		}
	})
	shared := filepath.Join(env.dir, "shared")
	if err := os.Mkdir(shared, 0700); err != nil {
		t.Fatal(err)
	}
	const size = 1 << 20
	path := filepath.Join(shared, "sample.bin")
	digest, err := makeFixture(path, size, 27)
	if err != nil {
		t.Fatal(err)
	}
	pair, err := startStaticPair(ctx, env,
		nodeSpec{Name: "server", DeviceName: "perf-server", SharedDirs: []string{shared}},
		nodeSpec{Name: "client", DeviceName: "perf-client"}, "read")
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	sample := func(reads int) {
		for _, node := range []*daemonNode{pair.server, pair.client} {
			pid := node.PID()
			stats, err := (platformSampler{}).Sample(pid)
			if err != nil {
				t.Fatal(err)
			}
			fds, err := os.ReadDir(fmt.Sprintf("/proc/%d/fd", pid))
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("%s reads=%d elapsed_s=%.3f cpu_ms=%d rss_bytes=%d fds=%d",
				node.name, reads, time.Since(start).Seconds(), stats.CPUTime.Milliseconds(), stats.RSSBytes, len(fds))
		}
	}
	sample(0)
	destDir := filepath.Join(env.dir, "out")
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for i := 1; i <= 300; i++ {
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-ticker.C:
		}
		dur, err := downloadVerified(ctx, pair.client, pair.server, path, destDir, digest, size)
		if err != nil {
			t.Fatalf("read %d: %v", i, err)
		}
		if err := os.Remove(filepath.Join(destDir, filepath.Base(path))); err != nil {
			t.Fatal(err)
		}
		t.Logf("read=%d ms=%.3f", i, millis(dur))
		if i%10 == 0 {
			sample(i)
		}
	}
}
