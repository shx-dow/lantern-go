package bench

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDefaultConfigAndNormalizeConfig(t *testing.T) {
	def := DefaultConfig()
	if len(def.Scenarios) != len(allScenarios) {
		t.Fatalf("default scenarios = %v, want all %d", def.Scenarios, len(allScenarios))
	}
	if def.SmallBytes != 256<<10 || def.LargeBytes != 32<<20 || def.InterruptBytes != 64<<20 {
		t.Fatalf("unexpected default fixture sizes: %+v", def)
	}
	if def.Seed != defaultSeed {
		t.Fatalf("default seed = %#x, want %#x", def.Seed, defaultSeed)
	}

	if _, err := normalizeConfig(Config{}); err == nil || !strings.Contains(err.Error(), "binary") {
		t.Fatalf("normalize without binary error = %v", err)
	}

	cfg := Config{LanternBinary: "lantern"}
	norm, err := normalizeConfig(cfg)
	if err != nil {
		t.Fatalf("normalize defaults: %v", err)
	}
	if norm.SmallBytes != def.SmallBytes || norm.LargeBytes != def.LargeBytes ||
		norm.DirectoryBytes != def.DirectoryBytes || norm.DirectoryFiles != def.DirectoryFiles ||
		norm.ConcurrentFiles != def.ConcurrentFiles || norm.ConcurrentBytes != def.ConcurrentBytes ||
		norm.InterruptBytes != def.InterruptBytes || norm.IdleWindow != def.IdleWindow ||
		norm.ScenarioTimeout != def.ScenarioTimeout || norm.DiscoveryTimeout != def.DiscoveryTimeout ||
		norm.PairingTimeout != def.PairingTimeout || norm.StartupTimeout != def.StartupTimeout ||
		norm.PollInterval != def.PollInterval || norm.Seed != def.Seed {
		t.Fatalf("normalized defaults incomplete: %+v", norm)
	}
	if len(norm.Scenarios) != len(allScenarios) {
		t.Fatalf("normalized scenarios = %v", norm.Scenarios)
	}

	cfg2 := Config{
		LanternBinary: "lantern",
		Scenarios:     []string{scenarioPairing, scenarioStartup, scenarioPairing},
	}
	norm2, err := normalizeConfig(cfg2)
	if err != nil {
		t.Fatalf("normalize selected: %v", err)
	}
	want := []string{scenarioStartup, scenarioPairing}
	if len(norm2.Scenarios) != len(want) || norm2.Scenarios[0] != want[0] || norm2.Scenarios[1] != want[1] {
		t.Fatalf("normalized selected scenarios = %v, want %v", norm2.Scenarios, want)
	}

	bad := []struct {
		name string
		cfg  Config
		want string
	}{
		{"unknown scenario", Config{LanternBinary: "x", Scenarios: []string{"nope"}}, "unknown scenario"},
		{"negative small", Config{LanternBinary: "x", SmallBytes: -1}, "negative"},
		{"negative large", Config{LanternBinary: "x", LargeBytes: -1}, "negative"},
		{"negative dir", Config{LanternBinary: "x", DirectoryBytes: -1}, "negative"},
		{"negative concurrent", Config{LanternBinary: "x", ConcurrentBytes: -1}, "negative"},
		{"negative interrupt", Config{LanternBinary: "x", InterruptBytes: -1}, "negative"},
		{"dir files zero", Config{LanternBinary: "x", DirectoryFiles: -1}, "file count"},
		{"dir bytes too small", Config{LanternBinary: "x", DirectoryBytes: 3, DirectoryFiles: 4}, "at least the file count"},
		{"concurrent files zero", Config{LanternBinary: "x", ConcurrentFiles: -1}, "concurrent file count"},
		{"negative idle", Config{LanternBinary: "x", IdleWindow: -time.Millisecond}, "positive"},
		{"negative timeout", Config{LanternBinary: "x", ScenarioTimeout: -time.Second}, "positive"},
		{"negative discovery", Config{LanternBinary: "x", DiscoveryTimeout: -time.Second}, "positive"},
		{"negative pairing", Config{LanternBinary: "x", PairingTimeout: -time.Second}, "positive"},
		{"negative startup", Config{LanternBinary: "x", StartupTimeout: -time.Second}, "positive"},
		{"negative poll", Config{LanternBinary: "x", PollInterval: -time.Millisecond}, "positive"},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := normalizeConfig(tc.cfg); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want substring %q", err, tc.want)
			}
		})
	}
}

func TestOutcomeHelpersAndReportMath(t *testing.T) {
	out := newOutcomeWithMethod("some_method")
	if out.Method != "some_method" || out.TimingsMS == nil || out.Metrics == nil || out.Details == nil {
		t.Fatalf("newOutcomeWithMethod = %+v", out)
	}
	out.timing("t", 1500*time.Microsecond)
	if out.TimingsMS["t"] != 1.5 {
		t.Fatalf("timing = %v, want 1.5ms", out.TimingsMS["t"])
	}
	out.metric("m", 12.5)
	out.detail("d", "value")
	if out.Metrics["m"] != 12.5 || out.Details["d"] != "value" {
		t.Fatalf("metric/detail not recorded: %+v", out)
	}
	var zero scenarioOutcome
	zero.timing("t", time.Millisecond)
	zero.metric("m", 1)
	zero.detail("d", "x")
	if zero.TimingsMS["t"] != 1 || zero.Metrics["m"] != 1 || zero.Details["d"] != "x" {
		t.Fatalf("zero outcome methods failed: %+v", zero)
	}

	if got := roundMS(1500 * time.Microsecond); got != 1.5 {
		t.Fatalf("roundMS = %v", got)
	}
	if got := roundMS(1234567 * time.Nanosecond); got != 1.235 {
		t.Fatalf("roundMS rounding = %v", got)
	}
	if bytesPerSecond(0, time.Second) != 0 || bytesPerSecond(100, 0) != 0 {
		t.Fatal("bytesPerSecond zero cases should be zero")
	}
	if got := bytesPerSecond(2<<20, time.Second); got != float64(2<<20) {
		t.Fatalf("bytesPerSecond = %v", got)
	}
	if got := mibPerSecond(2<<20, time.Second); got != 2 {
		t.Fatalf("mibPerSecond = %v", got)
	}
}

func TestConfigSummaryHashesBinary(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "lantern")
	content := []byte("fake binary bytes")
	if err := os.WriteFile(bin, content, 0o755); err != nil {
		t.Fatalf("write fake binary: %v", err)
	}
	cfg, err := normalizeConfig(Config{LanternBinary: bin, Scenarios: []string{scenarioStartup}})
	if err != nil {
		t.Fatalf("normalize: %v", err)
	}
	summary := configSummary(cfg)
	sum := sha256.Sum256(content)
	if summary.LanternBinarySHA256 != hex.EncodeToString(sum[:]) {
		t.Fatalf("binary sha256 = %q, want %q", summary.LanternBinarySHA256, hex.EncodeToString(sum[:]))
	}
	if summary.SmallBytes != cfg.SmallBytes || summary.Seed != cfg.Seed ||
		len(summary.Scenarios) != 1 || summary.Scenarios[0] != scenarioStartup {
		t.Fatalf("summary = %+v", summary)
	}
	missing := configSummary(Config{LanternBinary: filepath.Join(dir, "missing")})
	if missing.LanternBinarySHA256 != "" {
		t.Fatalf("missing binary hash = %q, want empty", missing.LanternBinarySHA256)
	}
}

func TestReportMarshalAndFailureRecords(t *testing.T) {
	report := &Report{
		SchemaVersion: SchemaVersion,
		Status:        StatusFail,
		StartedAt:     time.Now().UTC(),
		FinishedAt:    time.Now().UTC(),
		Host:          newHostInfo(),
		Scenarios:     []ScenarioResult{},
		Failures:      []FailureRecord{},
	}
	report.addFailure(FailureRecord{Scenario: "s", Stage: "transfer", Kind: FailVerification, Message: "bad digest"})
	report.Summary = Summary{Total: 1, Failed: 1}
	raw, err := report.marshal()
	if err != nil {
		t.Fatalf("marshal report: %v", err)
	}
	if !strings.Contains(string(raw), "\n  \"schema_version\"") {
		t.Fatalf("report is not pretty-printed JSON: %s", raw)
	}
	var decoded Report
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal report: %v", err)
	}
	if decoded.SchemaVersion != SchemaVersion || decoded.Status != StatusFail ||
		len(decoded.Failures) != 1 || decoded.Failures[0].Kind != FailVerification {
		t.Fatalf("decoded report = %+v", decoded)
	}
	if decoded.Host.GOOS == "" || decoded.Host.GOARCH == "" || decoded.Host.NumCPU < 1 {
		t.Fatalf("host info = %+v", decoded.Host)
	}
}

func TestClassifyErrorAndFailureFromError(t *testing.T) {
	if classifyError(context.Background(), "s", FailError, nil) != nil {
		t.Fatal("classify nil should be nil")
	}
	se := fail("stage-a", FailVerification, "bad %d", 3)
	got := classifyError(context.Background(), "other", FailError, errors.New("wrapped: "+se.Error()))
	var gotSE *scenarioError
	if !errors.As(got, &gotSE) || gotSE.Stage != "other" || gotSE.Kind != FailError {
		t.Fatalf("classify plain error = %+v", got)
	}
	if classifyError(context.Background(), "ignored", FailSetup, se) != se {
		t.Fatal("classify should preserve scenarioError")
	}
	deadlineCtx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	got = classifyError(deadlineCtx, "wait", FailError, errors.New("deadline"))
	if !errors.As(got, &gotSE) || gotSE.Stage != "wait" || gotSE.Kind != FailTimeout {
		t.Fatalf("classify deadline = %+v", got)
	}
	cancelCtx, cancel2 := context.WithCancel(context.Background())
	cancel2()
	got = classifyError(cancelCtx, "wait", FailVerification, errors.New("canceled"))
	if !errors.As(got, &gotSE) || gotSE.Kind != FailError || gotSE.Stage != "wait" {
		t.Fatalf("classify canceled = %+v", got)
	}
	if got := classifyError(context.Background(), "stage", "", errors.New("plain")); got.(*scenarioError).Kind != FailError {
		t.Fatalf("classify default kind = %+v", got)
	}

	f := failureFromError(errors.New("plain failure"), "setup")
	if f.Stage != "setup" || f.Kind != FailError || f.Message != "plain failure" {
		t.Fatalf("failureFromError plain = %+v", f)
	}
	f = failureFromError(se, "setup")
	if f.Stage != "stage-a" || f.Kind != FailVerification || f.Message != "bad 3" {
		t.Fatalf("failureFromError scenarioError = %+v", f)
	}
	f = failureFromError(context.DeadlineExceeded, "scenario")
	if f.Stage != "scenario" || f.Kind != FailTimeout {
		t.Fatalf("failureFromError deadline = %+v", f)
	}
}

func TestTimeoutFailureClassification(t *testing.T) {
	live, cancel := context.WithCancel(context.Background())
	defer cancel()
	waitCtx, waitCancel := context.WithCancel(context.Background())
	waitCancel()
	err := timeoutFailure(live, waitCtx, "discovery", "timed out after %s", "1s")
	var se *scenarioError
	if !errors.As(err, &se) || se.Kind != FailError || se.Stage != "discovery" || !strings.Contains(se.Message, "1s") {
		t.Fatalf("timeoutFailure with caller-canceled wait = %+v", se)
	}
	parentCanceled, parentCancel := context.WithCancel(context.Background())
	parentCancel()
	err = timeoutFailure(parentCanceled, nil, "discovery", "timed out")
	if !errors.As(err, &se) || se.Kind != FailError {
		t.Fatalf("timeoutFailure with canceled parent = %+v", se)
	}
	err = timeoutFailure(context.Background(), nil, "discovery", "timed out")
	if !errors.As(err, &se) || se.Kind != FailTimeout {
		t.Fatalf("timeoutFailure default = %+v", se)
	}
}
