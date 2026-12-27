package bench

import (
	"context"
	"errors"
	"math"
	"os"
	"strings"
	"testing"
	"time"
)

type failingSampler struct {
	err error
}

func (f failingSampler) Sample(int) (ResourceSample, error) {
	return ResourceSample{}, f.err
}

func TestMeasureIdleStats(t *testing.T) {
	sampler := &scriptedSampler{
		cpuStep: 5 * time.Millisecond,
		rssBase: 10 << 20,
		rssStep: 2 << 20,
	}
	const pid = 4242
	stats, err := measureIdle(context.Background(), sampler, pid, 35*time.Millisecond)
	if err != nil {
		t.Fatalf("measureIdle: %v", err)
	}
	if stats.Samples < 2 {
		t.Fatalf("samples = %d, want at least 2", stats.Samples)
	}
	if stats.ElapsedMS < 20 {
		t.Fatalf("elapsed = %v ms, want roughly the 35ms window", stats.ElapsedMS)
	}
	if len(sampler.pids) != stats.Samples {
		t.Fatalf("sampler calls = %d, stats samples = %d", len(sampler.pids), stats.Samples)
	}
	for _, gotPID := range sampler.pids {
		if gotPID != pid {
			t.Fatalf("sampler pid = %d, want %d", gotPID, pid)
		}
	}
	wantCPUTimeMS := float64(stats.Samples-1) * 5
	if math.Abs(stats.CPUTimeMS-wantCPUTimeMS) > 1e-6 {
		t.Fatalf("cpu_time_ms = %v, want %v", stats.CPUTimeMS, wantCPUTimeMS)
	}
	if stats.CPUPercent <= 0 {
		t.Fatalf("cpu_percent = %v, want positive", stats.CPUPercent)
	}
	var sumRSS uint64
	for i := 0; i < stats.Samples; i++ {
		rss := sampler.rssBase
		if i > 0 {
			rss += sampler.rssStep * uint64(i)
		}
		sumRSS += rss
	}
	wantLastRSS := sampler.rssBase + sampler.rssStep*uint64(stats.Samples-1)
	if stats.RSSBytes != wantLastRSS {
		t.Fatalf("rss = %d, want final sample %d", stats.RSSBytes, wantLastRSS)
	}
	if stats.RSSMaxBytes != wantLastRSS {
		t.Fatalf("rss_max = %d, want %d", stats.RSSMaxBytes, wantLastRSS)
	}
	if stats.RSSAvgBytes != sumRSS/uint64(stats.Samples) {
		t.Fatalf("rss_avg = %d, want %d", stats.RSSAvgBytes, sumRSS/uint64(stats.Samples))
	}
}

func TestMeasureIdleErrorsAndCancellation(t *testing.T) {
	sampler := &scriptedSampler{cpuStep: time.Millisecond, rssBase: 1 << 20}
	if _, err := measureIdle(context.Background(), sampler, 1, 0); err == nil || !strings.Contains(err.Error(), "positive") {
		t.Fatalf("zero window error = %v", err)
	}
	wantErr := errors.New("simulated sampler failure")
	if _, err := measureIdle(context.Background(), failingSampler{err: wantErr}, 1, 20*time.Millisecond); err == nil || !errors.Is(err, wantErr) {
		t.Fatalf("initial sample error = %v", err)
	}
	// failAfter=1 lets the initial sample succeed and fails a later sample.
	partial := &scriptedSampler{cpuStep: time.Millisecond, rssBase: 1 << 20, failAfter: 1}
	if _, err := measureIdle(context.Background(), partial, 1, 30*time.Millisecond); err == nil || !strings.Contains(err.Error(), "simulated sampler failure") {
		t.Fatalf("mid-window sample error = %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := measureIdle(ctx, &scriptedSampler{rssBase: 1 << 20}, 1, time.Second); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled context error = %v, want context.Canceled", err)
	}
}

func TestSamplerLabelAndRecordIdleStats(t *testing.T) {
	if got := samplerLabel(platformSampler{}); got != "platform" {
		t.Fatalf("platform sampler label = %q", got)
	}
	if got := samplerLabel(&scriptedSampler{}); got != "injected" {
		t.Fatalf("injected sampler label = %q", got)
	}
	out := newOutcome()
	recordIdleStats(&out, "server", idleStats{
		CPUPercent:  1.5,
		RSSBytes:    100,
		RSSMaxBytes: 120,
		RSSAvgBytes: 110,
		CPUTimeMS:   2.5,
		ElapsedMS:   50,
		Samples:     6,
	})
	want := map[string]float64{
		"server_cpu_percent":   1.5,
		"server_rss_bytes":     100,
		"server_rss_max_bytes": 120,
		"server_rss_avg_bytes": 110,
		"server_cpu_time_ms":   2.5,
		"server_elapsed_ms":    50,
		"server_samples":       6,
	}
	for key, value := range want {
		if out.Metrics[key] != value {
			t.Errorf("metric %s = %v, want %v", key, out.Metrics[key], value)
		}
	}
}

func TestPlatformSamplerCurrentProcess(t *testing.T) {
	sampler := platformSampler{}
	sample, err := sampler.Sample(os.Getpid())
	if err != nil {
		t.Fatalf("platform sampler current process: %v", err)
	}
	if sample.RSSBytes == 0 {
		t.Fatalf("current process RSS = 0, want positive")
	}
	if sample.CPUTime < 0 {
		t.Fatalf("current process CPU time = %v, want non-negative", sample.CPUTime)
	}
	if _, err := sampler.Sample(0); err == nil {
		t.Fatal("platform sampler pid 0 should fail")
	}
	if _, err := sampler.Sample(-5); err == nil {
		t.Fatal("platform sampler negative pid should fail")
	}
}
