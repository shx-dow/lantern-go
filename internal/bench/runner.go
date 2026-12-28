package bench

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"sync"
	"time"
)

const (
	scenarioStartup              = "startup"
	scenarioDiscovery            = "discovery"
	scenarioStaticFallback       = "static_fallback"
	scenarioPairing              = "pairing"
	scenarioFirstRetrieval       = "first_retrieval"
	scenarioThroughputSmall      = "throughput_small"
	scenarioThroughputLarge      = "throughput_large"
	scenarioDirectoryTransfer    = "directory_transfer"
	scenarioIdleResources        = "idle_resources"
	scenarioConcurrentTransfers  = "concurrent_transfers"
	scenarioRecoveryInterruption = "recovery_interruption"
)

var allScenarios = []string{
	scenarioStartup,
	scenarioDiscovery,
	scenarioStaticFallback,
	scenarioPairing,
	scenarioFirstRetrieval,
	scenarioThroughputSmall,
	scenarioThroughputLarge,
	scenarioDirectoryTransfer,
	scenarioIdleResources,
	scenarioConcurrentTransfers,
	scenarioRecoveryInterruption,
}

// Config controls the benchmark run. Zero values are filled with DefaultConfig
// values by Run, so callers only need to set the fields they want to change.
type Config struct {
	LanternBinary string
	Scenarios     []string

	SmallBytes      int64
	LargeBytes      int64
	DirectoryBytes  int64
	DirectoryFiles  int
	ConcurrentFiles int
	ConcurrentBytes int64
	InterruptBytes  int64

	IdleWindow       time.Duration
	ScenarioTimeout  time.Duration
	DiscoveryTimeout time.Duration
	PairingTimeout   time.Duration
	StartupTimeout   time.Duration
	PollInterval     time.Duration
	Seed             uint64
}

// DefaultConfig returns the reproducible default benchmark configuration.
func DefaultConfig() Config {
	return Config{
		Scenarios:        append([]string(nil), allScenarios...),
		SmallBytes:       256 << 10,
		LargeBytes:       32 << 20,
		DirectoryBytes:   4 << 20,
		DirectoryFiles:   16,
		ConcurrentFiles:  4,
		ConcurrentBytes:  4 << 20,
		InterruptBytes:   64 << 20,
		IdleWindow:       2 * time.Second,
		ScenarioTimeout:  3 * time.Minute,
		DiscoveryTimeout: 30 * time.Second,
		PairingTimeout:   60 * time.Second,
		StartupTimeout:   30 * time.Second,
		PollInterval:     100 * time.Millisecond,
		Seed:             defaultSeed,
	}
}

func normalizeConfig(cfg Config) (Config, error) {
	def := DefaultConfig()
	if cfg.LanternBinary == "" {
		return cfg, errors.New("lantern binary path is required")
	}
	if cfg.SmallBytes == 0 {
		cfg.SmallBytes = def.SmallBytes
	}
	if cfg.LargeBytes == 0 {
		cfg.LargeBytes = def.LargeBytes
	}
	if cfg.DirectoryBytes == 0 {
		cfg.DirectoryBytes = def.DirectoryBytes
	}
	if cfg.DirectoryFiles == 0 {
		cfg.DirectoryFiles = def.DirectoryFiles
	}
	if cfg.ConcurrentFiles == 0 {
		cfg.ConcurrentFiles = def.ConcurrentFiles
	}
	if cfg.ConcurrentBytes == 0 {
		cfg.ConcurrentBytes = def.ConcurrentBytes
	}
	if cfg.InterruptBytes == 0 {
		cfg.InterruptBytes = def.InterruptBytes
	}
	if cfg.IdleWindow == 0 {
		cfg.IdleWindow = def.IdleWindow
	}
	if cfg.ScenarioTimeout == 0 {
		cfg.ScenarioTimeout = def.ScenarioTimeout
	}
	if cfg.DiscoveryTimeout == 0 {
		cfg.DiscoveryTimeout = def.DiscoveryTimeout
	}
	if cfg.PairingTimeout == 0 {
		cfg.PairingTimeout = def.PairingTimeout
	}
	if cfg.StartupTimeout == 0 {
		cfg.StartupTimeout = def.StartupTimeout
	}
	if cfg.PollInterval == 0 {
		cfg.PollInterval = def.PollInterval
	}
	if cfg.Seed == 0 {
		cfg.Seed = def.Seed
	}

	if cfg.SmallBytes < 0 || cfg.LargeBytes < 0 || cfg.DirectoryBytes < 0 ||
		cfg.ConcurrentBytes < 0 || cfg.InterruptBytes < 0 {
		return cfg, errors.New("fixture sizes must not be negative")
	}
	if cfg.DirectoryFiles < 1 {
		return cfg, errors.New("directory file count must be at least 1")
	}
	if cfg.DirectoryBytes < int64(cfg.DirectoryFiles) {
		return cfg, fmt.Errorf("directory bytes %d must be at least the file count %d", cfg.DirectoryBytes, cfg.DirectoryFiles)
	}
	if cfg.ConcurrentFiles < 1 {
		return cfg, errors.New("concurrent file count must be at least 1")
	}
	if cfg.IdleWindow <= 0 || cfg.ScenarioTimeout <= 0 || cfg.DiscoveryTimeout <= 0 ||
		cfg.PairingTimeout <= 0 || cfg.StartupTimeout <= 0 || cfg.PollInterval <= 0 {
		return cfg, errors.New("timeouts and poll interval must be positive")
	}

	known := make(map[string]bool, len(allScenarios))
	for _, name := range allScenarios {
		known[name] = true
	}
	if len(cfg.Scenarios) == 0 {
		cfg.Scenarios = append([]string(nil), allScenarios...)
	} else {
		selected := make(map[string]bool, len(cfg.Scenarios))
		for _, name := range cfg.Scenarios {
			if !known[name] {
				return cfg, fmt.Errorf("unknown scenario %q", name)
			}
			selected[name] = true
		}
		ordered := make([]string, 0, len(selected))
		for _, name := range allScenarios {
			if selected[name] {
				ordered = append(ordered, name)
			}
		}
		cfg.Scenarios = ordered
	}
	return cfg, nil
}

func configSummary(cfg Config) ConfigSummary {
	s := ConfigSummary{
		LanternBinary:      cfg.LanternBinary,
		SmallBytes:         cfg.SmallBytes,
		LargeBytes:         cfg.LargeBytes,
		DirectoryBytes:     cfg.DirectoryBytes,
		DirectoryFiles:     cfg.DirectoryFiles,
		ConcurrentFiles:    cfg.ConcurrentFiles,
		ConcurrentBytes:    cfg.ConcurrentBytes,
		InterruptBytes:     cfg.InterruptBytes,
		IdleWindowMS:       roundMS(cfg.IdleWindow),
		ScenarioTimeoutMS:  roundMS(cfg.ScenarioTimeout),
		DiscoveryTimeoutMS: roundMS(cfg.DiscoveryTimeout),
		PairingTimeoutMS:   roundMS(cfg.PairingTimeout),
		StartupTimeoutMS:   roundMS(cfg.StartupTimeout),
		PollIntervalMS:     roundMS(cfg.PollInterval),
		Seed:               cfg.Seed,
		Scenarios:          append([]string(nil), cfg.Scenarios...),
	}
	if digest, err := hashFile(cfg.LanternBinary); err == nil {
		s.LanternBinarySHA256 = digest
	}
	return s
}

type scenarioError struct {
	Stage   string
	Kind    string
	Message string
}

func (e *scenarioError) Error() string { return e.Message }

func fail(stage, kind, format string, args ...any) error {
	return &scenarioError{Stage: stage, Kind: kind, Message: fmt.Sprintf(format, args...)}
}

func classifyError(ctx context.Context, stage, kind string, err error) error {
	if err == nil {
		return nil
	}
	var se *scenarioError
	if errors.As(err, &se) {
		return err
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return &scenarioError{Stage: stage, Kind: FailTimeout, Message: err.Error()}
	}
	if errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
		return &scenarioError{Stage: stage, Kind: FailError, Message: err.Error()}
	}
	if kind == "" {
		kind = FailError
	}
	return &scenarioError{Stage: stage, Kind: kind, Message: err.Error()}
}

type scenarioOutcome struct {
	Method    string
	TimingsMS map[string]float64
	Metrics   map[string]float64
	Details   map[string]string
}

func newOutcome() scenarioOutcome {
	return scenarioOutcome{
		TimingsMS: map[string]float64{},
		Metrics:   map[string]float64{},
		Details:   map[string]string{},
	}
}

func newOutcomeWithMethod(method string) scenarioOutcome {
	out := newOutcome()
	out.Method = method
	return out
}

func (o *scenarioOutcome) timing(key string, d time.Duration) {
	if o.TimingsMS == nil {
		o.TimingsMS = map[string]float64{}
	}
	o.TimingsMS[key] = roundMS(d)
}

func (o *scenarioOutcome) metric(key string, v float64) {
	if o.Metrics == nil {
		o.Metrics = map[string]float64{}
	}
	o.Metrics[key] = v
}

func (o *scenarioOutcome) detail(key, value string) {
	if o.Details == nil {
		o.Details = map[string]string{}
	}
	o.Details[key] = value
}

type scenarioFunc func(context.Context, *scenarioEnv) (scenarioOutcome, error)

var scenarioRegistry = map[string]scenarioFunc{
	scenarioStartup:              runStartupScenario,
	scenarioDiscovery:            runDiscoveryScenario,
	scenarioStaticFallback:       runStaticFallbackScenario,
	scenarioPairing:              runPairingScenario,
	scenarioFirstRetrieval:       runFirstRetrievalScenario,
	scenarioThroughputSmall:      runThroughputScenario(scenarioThroughputSmall, false),
	scenarioThroughputLarge:      runThroughputScenario(scenarioThroughputLarge, true),
	scenarioDirectoryTransfer:    runDirectoryTransferScenario,
	scenarioIdleResources:        runIdleResourcesScenario,
	scenarioConcurrentTransfers:  runConcurrentTransfersScenario,
	scenarioRecoveryInterruption: runRecoveryInterruptionScenario,
}

type scenarioEnv struct {
	ctx      context.Context
	cfg      Config
	name     string
	dir      string
	launcher Launcher
	sampler  ResourceSampler

	mu    sync.Mutex
	nodes []*daemonNode
}

func newScenarioEnv(ctx context.Context, cfg Config, name, workRoot string, launcher Launcher, sampler ResourceSampler) (*scenarioEnv, error) {
	dir := filepath.Join(workRoot, name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create scenario directory %s: %w", dir, err)
	}
	return &scenarioEnv{
		ctx:      ctx,
		cfg:      cfg,
		name:     name,
		dir:      dir,
		launcher: launcher,
		sampler:  sampler,
	}, nil
}

func (e *scenarioEnv) cleanup() error {
	e.mu.Lock()
	nodes := append([]*daemonNode(nil), e.nodes...)
	e.mu.Unlock()
	var errs []error
	for i := len(nodes) - 1; i >= 0; i-- {
		if err := nodes[i].stop(); err != nil {
			errs = append(errs, err)
		}
	}
	if err := removeAllRetry(e.dir); err != nil {
		errs = append(errs, fmt.Errorf("remove scenario directory %s: %w", e.dir, err))
	}
	return errors.Join(errs...)
}

func (e *scenarioEnv) logs() map[string]string {
	e.mu.Lock()
	nodes := append([]*daemonNode(nil), e.nodes...)
	e.mu.Unlock()
	out := make(map[string]string)
	for _, node := range nodes {
		if logs := tailString(node.logs(), 16<<10); logs != "" {
			out[node.name] = logs
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func removeAllRetry(path string) error {
	var err error
	for i := 0; i < 10; i++ {
		err = os.RemoveAll(path)
		if err == nil {
			return nil
		}
		time.Sleep(time.Duration(i+1) * 50 * time.Millisecond)
	}
	return err
}

type runOptions struct {
	launcher     Launcher
	sampler      ResourceSampler
	workRoot     string
	keepWorkRoot bool
}

// Run executes the configured scenarios sequentially and returns a
// machine-readable report. Scenario failures are recorded in the report and
// do not cause a non-nil error; setup failures such as an invalid config do.
func Run(ctx context.Context, cfg Config) (*Report, error) {
	return run(ctx, cfg, runOptions{})
}

func run(ctx context.Context, cfg Config, opts runOptions) (*Report, error) {
	cfg, err := normalizeConfig(cfg)
	if err != nil {
		return nil, err
	}
	launcher := opts.launcher
	if launcher == nil {
		launcher = execLauncher{}
	}
	sampler := opts.sampler
	if sampler == nil {
		sampler = platformSampler{}
	}
	workRoot := opts.workRoot
	createdWorkRoot := false
	if workRoot == "" {
		workRoot, err = os.MkdirTemp("", "lantern-bench-*")
		if err != nil {
			return nil, fmt.Errorf("create benchmark work root: %w", err)
		}
		createdWorkRoot = true
	}
	// The daemon splits shared and writable paths on commas.
	if strings.Contains(workRoot, ",") {
		err := fmt.Errorf("benchmark work root cannot contain a comma: %q", workRoot)
		if createdWorkRoot {
			return nil, errors.Join(err, removeAllRetry(workRoot))
		}
		return nil, err
	}
	if !createdWorkRoot {
		if err := os.MkdirAll(workRoot, 0o700); err != nil {
			return nil, fmt.Errorf("create benchmark work root %s: %w", workRoot, err)
		}
	}

	// UTC strips the monotonic clock. Keep it for elapsed times across clock adjustments.
	started := time.Now()
	report := &Report{
		SchemaVersion: SchemaVersion,
		StartedAt:     started.UTC(),
		Host:          newHostInfo(),
		Config:        configSummary(cfg),
		Scenarios:     []ScenarioResult{},
		Failures:      []FailureRecord{},
	}
	for _, name := range cfg.Scenarios {
		if ctx.Err() != nil {
			report.addFailure(FailureRecord{
				Scenario: "run",
				Stage:    "run",
				Kind:     FailError,
				Message:  "benchmark run canceled: " + ctx.Err().Error(),
			})
			break
		}
		fn := scenarioRegistry[name]
		result, failure := runScenario(ctx, cfg, name, fn, workRoot, launcher, sampler)
		report.Scenarios = append(report.Scenarios, result)
		if failure != nil {
			report.addFailure(FailureRecord{
				Scenario: name,
				Stage:    failure.Stage,
				Kind:     failure.Kind,
				Message:  failure.Message,
			})
		}
	}
	if createdWorkRoot && !opts.keepWorkRoot {
		if err := removeAllRetry(workRoot); err != nil {
			report.CleanupError = err.Error()
			report.addFailure(FailureRecord{
				Scenario: "cleanup",
				Stage:    "cleanup",
				Kind:     FailCleanup,
				Message:  err.Error(),
			})
		}
	}
	report.FinishedAt = time.Now().UTC()
	report.DurationMS = roundMS(time.Since(started))
	report.Summary.Total = len(report.Scenarios)
	for _, s := range report.Scenarios {
		if s.Status == StatusPass {
			report.Summary.Passed++
		} else {
			report.Summary.Failed++
		}
	}
	report.Summary.DurationMS = report.DurationMS
	if report.Summary.Failed == 0 && len(report.Failures) == 0 && report.CleanupError == "" {
		report.Status = StatusPass
	} else {
		report.Status = StatusFail
	}
	return report, nil
}

func runScenario(parent context.Context, cfg Config, name string, fn scenarioFunc, workRoot string, launcher Launcher, sampler ResourceSampler) (ScenarioResult, *Failure) {
	started := time.Now()
	result := ScenarioResult{Name: name, Status: StatusFail, StartedAt: started.UTC()}
	ctx, cancel := context.WithTimeout(parent, cfg.ScenarioTimeout)
	defer cancel()

	env, err := newScenarioEnv(ctx, cfg, name, workRoot, launcher, sampler)
	if err != nil {
		failure := failureFromError(err, "setup")
		result.Failure = failure
		result.FinishedAt = time.Now().UTC()
		result.DurationMS = roundMS(time.Since(started))
		return result, failure
	}
	outcome, runErr := callScenario(ctx, env, fn)
	cancel()
	cleanupErr := env.cleanup()
	if runErr == nil && cleanupErr != nil {
		runErr = &scenarioError{Stage: "cleanup", Kind: FailCleanup, Message: "cleanup: " + cleanupErr.Error()}
	}
	result.Method = outcome.Method
	result.TimingsMS = outcome.TimingsMS
	result.Metrics = outcome.Metrics
	result.Details = outcome.Details
	if runErr != nil {
		failure := failureFromError(runErr, "scenario")
		if cleanupErr != nil && failure.Stage != "cleanup" {
			failure.Message += "; cleanup: " + cleanupErr.Error()
		}
		if logs := env.logs(); len(logs) > 0 {
			failure.DaemonLogs = logs
		}
		result.Failure = failure
		result.Status = StatusFail
		result.FinishedAt = time.Now().UTC()
		result.DurationMS = roundMS(time.Since(started))
		return result, failure
	}
	result.Status = StatusPass
	result.FinishedAt = time.Now().UTC()
	result.DurationMS = roundMS(time.Since(started))
	return result, nil
}

func callScenario(ctx context.Context, env *scenarioEnv, fn scenarioFunc) (out scenarioOutcome, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = &scenarioError{
				Stage:   "scenario",
				Kind:    FailPanic,
				Message: fmt.Sprintf("panic: %v\n%s", r, debug.Stack()),
			}
		}
	}()
	return fn(ctx, env)
}

func failureFromError(err error, defaultStage string) *Failure {
	var se *scenarioError
	if errors.As(err, &se) {
		stage := se.Stage
		if stage == "" {
			stage = defaultStage
		}
		kind := se.Kind
		if kind == "" {
			kind = FailError
		}
		return &Failure{Stage: stage, Kind: kind, Message: se.Message}
	}
	kind := FailError
	if errors.Is(err, context.DeadlineExceeded) {
		kind = FailTimeout
	}
	return &Failure{Stage: defaultStage, Kind: kind, Message: err.Error()}
}
