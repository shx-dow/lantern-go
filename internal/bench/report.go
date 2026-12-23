// Package bench implements an isolated, bounded benchmark harness for the
// Lantern daemon. It spawns disposable daemon profiles, drives them through
// the real local API and reports machine-readable timings and failures.
//
// The package never touches a user's data, config, identity, token, or
// network settings: every daemon receives an explicit config path, data
// directory, token, and loopback listener inside a temporary work root.
package bench

import (
	"encoding/json"
	"runtime"
	"time"
)

// SchemaVersion identifies the JSON report shape.
const SchemaVersion = "lantern-bench/v1"

// Scenario status values.
const (
	StatusPass = "pass"
	StatusFail = "fail"
)

// Failure kinds. They are stable strings so automation can react to a
// timeout differently from a verification failure.
const (
	FailTimeout      = "timeout"
	FailVerification = "verification"
	FailProcess      = "process"
	FailSetup        = "setup"
	FailCleanup      = "cleanup"
	FailError        = "error"
	FailPanic        = "panic"
)

// Failure describes why a scenario failed.
type Failure struct {
	Stage      string            `json:"stage"`
	Kind       string            `json:"kind"`
	Message    string            `json:"message"`
	DaemonLogs map[string]string `json:"daemon_logs,omitempty"`
}

// FailureRecord is the flat failures array in the report.
type FailureRecord struct {
	Scenario string `json:"scenario"`
	Stage    string `json:"stage"`
	Kind     string `json:"kind"`
	Message  string `json:"message"`
}

// ScenarioResult is one benchmark scenario's outcome. TimingsMS is always
// milliseconds; Metrics holds numeric measurements (bytes, rates, counts).
type ScenarioResult struct {
	Name       string             `json:"name"`
	Method     string             `json:"method,omitempty"`
	Status     string             `json:"status"`
	StartedAt  time.Time          `json:"started_at"`
	FinishedAt time.Time          `json:"finished_at"`
	DurationMS float64            `json:"duration_ms"`
	TimingsMS  map[string]float64 `json:"timings_ms,omitempty"`
	Metrics    map[string]float64 `json:"metrics,omitempty"`
	Details    map[string]string  `json:"details,omitempty"`
	Failure    *Failure           `json:"failure,omitempty"`
}

// HostInfo records the machine the harness ran on.
type HostInfo struct {
	GOOS         string `json:"goos"`
	GOARCH       string `json:"goarch"`
	GoVersion    string `json:"go_version"`
	NumCPU       int    `json:"num_cpu"`
	NumGoroutine int    `json:"num_goroutine,omitempty"`
}

// ConfigSummary records the parameters that affect reproducibility.
type ConfigSummary struct {
	LanternBinary       string   `json:"lantern_binary,omitempty"`
	LanternBinarySHA256 string   `json:"lantern_binary_sha256,omitempty"`
	SmallBytes          int64    `json:"small_bytes"`
	LargeBytes          int64    `json:"large_bytes"`
	DirectoryBytes      int64    `json:"directory_bytes"`
	DirectoryFiles      int      `json:"directory_files"`
	ConcurrentFiles     int      `json:"concurrent_files"`
	ConcurrentBytes     int64    `json:"concurrent_bytes"`
	InterruptBytes      int64    `json:"interrupt_bytes"`
	IdleWindowMS        float64  `json:"idle_window_ms"`
	ScenarioTimeoutMS   float64  `json:"scenario_timeout_ms"`
	DiscoveryTimeoutMS  float64  `json:"discovery_timeout_ms"`
	PairingTimeoutMS    float64  `json:"pairing_timeout_ms"`
	StartupTimeoutMS    float64  `json:"startup_timeout_ms"`
	PollIntervalMS      float64  `json:"poll_interval_ms"`
	Seed                uint64   `json:"seed"`
	Scenarios           []string `json:"scenarios"`
}

// Summary counts scenario outcomes.
type Summary struct {
	Total      int     `json:"total"`
	Passed     int     `json:"passed"`
	Failed     int     `json:"failed"`
	DurationMS float64 `json:"duration_ms"`
}

// Report is the complete machine-readable output of one run.
type Report struct {
	SchemaVersion string           `json:"schema_version"`
	Status        string           `json:"status"`
	StartedAt     time.Time        `json:"started_at"`
	FinishedAt    time.Time        `json:"finished_at"`
	DurationMS    float64          `json:"duration_ms"`
	Host          HostInfo         `json:"host"`
	Config        ConfigSummary    `json:"config"`
	Scenarios     []ScenarioResult `json:"scenarios"`
	Failures      []FailureRecord  `json:"failures"`
	Summary       Summary          `json:"summary"`
	CleanupError  string           `json:"cleanup_error,omitempty"`
}

func millis(d time.Duration) float64 {
	return float64(d) / float64(time.Millisecond)
}

func roundMS(d time.Duration) float64 {
	// Three decimal places are enough to keep sub-millisecond timings readable
	// without shipping noisy float tails in the JSON.
	ms := millis(d)
	return float64(int64(ms*1000+0.5)) / 1000
}

func bytesPerSecond(bytes int64, d time.Duration) float64 {
	if bytes <= 0 || d <= 0 {
		return 0
	}
	return float64(bytes) / d.Seconds()
}

func mibPerSecond(bytes int64, d time.Duration) float64 {
	return bytesPerSecond(bytes, d) / (1024 * 1024)
}

func (r *Report) addFailure(rec FailureRecord) {
	r.Failures = append(r.Failures, rec)
}

func newHostInfo() HostInfo {
	return HostInfo{
		GOOS:      runtime.GOOS,
		GOARCH:    runtime.GOARCH,
		GoVersion: runtime.Version(),
		NumCPU:    runtime.NumCPU(),
	}
}

func (r *Report) marshal() ([]byte, error) {
	return json.MarshalIndent(r, "", "  ")
}
