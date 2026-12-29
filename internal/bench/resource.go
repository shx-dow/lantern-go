package bench

import (
	"context"
	"fmt"
	"time"
)

// ResourceSample is one point-in-time reading of a daemon process.
type ResourceSample struct {
	CPUTime  time.Duration
	RSSBytes uint64
}

// ResourceSampler reads process CPU time and resident memory.
type ResourceSampler interface {
	Sample(pid int) (ResourceSample, error)
}

type idleStats struct {
	CPUPercent  float64
	RSSBytes    uint64
	RSSMaxBytes uint64
	RSSAvgBytes uint64
	CPUTimeMS   float64
	ElapsedMS   float64
	Samples     int
}

func measureIdle(ctx context.Context, sampler ResourceSampler, pid int, window time.Duration) (idleStats, error) {
	if window <= 0 {
		return idleStats{}, fmt.Errorf("idle window must be positive")
	}
	start := time.Now()
	first, err := sampler.Sample(pid)
	if err != nil {
		return idleStats{}, fmt.Errorf("sample idle process: %w", err)
	}
	last := first
	maxRSS := first.RSSBytes
	sumRSS := first.RSSBytes
	count := 1

	interval := window / 10
	if interval > 100*time.Millisecond {
		interval = 100 * time.Millisecond
	}
	if interval < 10*time.Millisecond {
		interval = 10 * time.Millisecond
	}
	// Keep long idle trials to roughly 1,440 samples (one per minute
	// for a day) without changing the cadence of short benchmarks.
	interval = max(interval, window/1440)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	deadline := time.NewTimer(window)
	defer deadline.Stop()

	for {
		select {
		case <-ctx.Done():
			return idleStats{}, ctx.Err()
		case <-deadline.C:
			final, err := sampler.Sample(pid)
			if err != nil {
				return idleStats{}, fmt.Errorf("sample idle process: %w", err)
			}
			last = final
			if final.RSSBytes > maxRSS {
				maxRSS = final.RSSBytes
			}
			sumRSS += final.RSSBytes
			count++
			elapsed := time.Since(start)
			deltaCPU := last.CPUTime - first.CPUTime
			if deltaCPU < 0 {
				deltaCPU = 0
			}
			cpuPercent := 0.0
			if elapsed > 0 {
				cpuPercent = float64(deltaCPU) / float64(elapsed) * 100
			}
			return idleStats{
				CPUPercent:  cpuPercent,
				RSSBytes:    last.RSSBytes,
				RSSMaxBytes: maxRSS,
				RSSAvgBytes: sumRSS / uint64(count),
				CPUTimeMS:   millis(deltaCPU),
				ElapsedMS:   millis(elapsed),
				Samples:     count,
			}, nil
		case <-ticker.C:
			sample, err := sampler.Sample(pid)
			if err != nil {
				return idleStats{}, fmt.Errorf("sample idle process: %w", err)
			}
			last = sample
			if sample.RSSBytes > maxRSS {
				maxRSS = sample.RSSBytes
			}
			sumRSS += sample.RSSBytes
			count++
		}
	}
}
