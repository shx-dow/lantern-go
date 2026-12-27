// Command lantern-bench runs the isolated Lantern daemon benchmark harness and
// prints a machine-readable JSON report to stdout. It never uses the operator's
// real profile: every daemon runs from a disposable temporary directory.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"

	"github.com/shx-dow/lantern-go/internal/bench"
)

var runBench = bench.Run

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	def := bench.DefaultConfig()
	fs := flag.NewFlagSet("lantern-bench", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprintf(stderr, "Usage: lantern-bench [flags]\n\n")
		fmt.Fprintf(stderr, "Runs reproducible, isolated Lantern daemon benchmarks and writes a JSON report to stdout.\n\n")
		fs.PrintDefaults()
	}

	binaryFlag := fs.String("binary", "", "path to the lantern binary (default: $LANTERN_BENCH_BINARY, sibling lantern binary, or lantern on PATH)")
	scenariosFlag := fs.String("scenarios", strings.Join(def.Scenarios, ","), "comma-separated scenarios to run; empty runs all")
	smallBytes := fs.Int64("small-bytes", def.SmallBytes, "small fixture/payload size in bytes")
	largeBytes := fs.Int64("large-bytes", def.LargeBytes, "large payload size in bytes")
	dirBytes := fs.Int64("dir-bytes", def.DirectoryBytes, "directory-transfer payload size in bytes")
	dirFiles := fs.Int("dir-files", def.DirectoryFiles, "number of files in the directory-transfer fixture")
	concurrentFiles := fs.Int("concurrent-files", def.ConcurrentFiles, "number of concurrent downloads")
	concurrentBytes := fs.Int64("concurrent-bytes", def.ConcurrentBytes, "bytes per concurrent download fixture")
	interruptBytes := fs.Int64("interrupt-bytes", def.InterruptBytes, "recovery fixture size in bytes")
	idleWindow := fs.Duration("idle-window", def.IdleWindow, "idle resource sampling window per daemon")
	scenarioTimeout := fs.Duration("scenario-timeout", def.ScenarioTimeout, "maximum duration of each scenario")
	discoveryTimeout := fs.Duration("discovery-timeout", def.DiscoveryTimeout, "maximum wait for actual discovery evidence")
	pairingTimeout := fs.Duration("pairing-timeout", def.PairingTimeout, "maximum invitation pairing duration")
	startupTimeout := fs.Duration("startup-timeout", def.StartupTimeout, "maximum daemon startup readiness wait")
	pollInterval := fs.Duration("poll-interval", def.PollInterval, "discovery polling interval")
	seedFlag := fs.String("seed", fmt.Sprintf("0x%x", def.Seed), "deterministic fixture seed (base 0)")
	outPath := fs.String("out", "", "optional path to also write the JSON report")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "lantern-bench: unexpected arguments: %s\n", strings.Join(fs.Args(), " "))
		return 2
	}

	seed, err := parseSeed(*seedFlag)
	if err != nil {
		fmt.Fprintf(stderr, "lantern-bench: invalid -seed: %v\n", err)
		return 2
	}
	binaryPath, err := resolveBinary(*binaryFlag)
	if err != nil {
		fmt.Fprintf(stderr, "lantern-bench: %v\n", err)
		return 2
	}
	scenarios, err := parseScenarios(*scenariosFlag)
	if err != nil {
		fmt.Fprintf(stderr, "lantern-bench: %v\n", err)
		return 2
	}

	cfg := bench.Config{
		LanternBinary:    binaryPath,
		Scenarios:        scenarios,
		SmallBytes:       *smallBytes,
		LargeBytes:       *largeBytes,
		DirectoryBytes:   *dirBytes,
		DirectoryFiles:   *dirFiles,
		ConcurrentFiles:  *concurrentFiles,
		ConcurrentBytes:  *concurrentBytes,
		InterruptBytes:   *interruptBytes,
		IdleWindow:       *idleWindow,
		ScenarioTimeout:  *scenarioTimeout,
		DiscoveryTimeout: *discoveryTimeout,
		PairingTimeout:   *pairingTimeout,
		StartupTimeout:   *startupTimeout,
		PollInterval:     *pollInterval,
		Seed:             seed,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	report, err := runBench(ctx, cfg)
	if err != nil {
		fmt.Fprintf(stderr, "lantern-bench: %v\n", err)
		return 2
	}
	raw, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		fmt.Fprintf(stderr, "lantern-bench: encode report: %v\n", err)
		return 2
	}
	raw = append(raw, '\n')
	if _, err := stdout.Write(raw); err != nil {
		fmt.Fprintf(stderr, "lantern-bench: write report: %v\n", err)
		return 1
	}
	if *outPath != "" {
		if err := os.WriteFile(*outPath, raw, 0o644); err != nil {
			fmt.Fprintf(stderr, "lantern-bench: write report file %s: %v\n", *outPath, err)
			return 1
		}
	}
	if report.Status != bench.StatusPass {
		fmt.Fprintf(stderr, "lantern-bench: %d of %d scenarios failed\n", report.Summary.Failed, report.Summary.Total)
		return 1
	}
	return 0
}

func parseSeed(raw string) (uint64, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, errors.New("seed must not be empty")
	}
	seed, err := strconv.ParseUint(trimmed, 0, 64)
	if err != nil {
		return 0, fmt.Errorf("%q: %w", raw, err)
	}
	return seed, nil
}

func parseScenarios(raw string) ([]string, error) {
	var out []string
	for _, part := range strings.Split(raw, ",") {
		name := strings.TrimSpace(part)
		if name == "" {
			continue
		}
		out = append(out, name)
	}
	return out, nil
}

func resolveBinary(flagPath string) (string, error) {
	if candidate := strings.TrimSpace(flagPath); candidate != "" {
		return existingBinary(candidate, "-binary")
	}
	if candidate := strings.TrimSpace(os.Getenv("LANTERN_BENCH_BINARY")); candidate != "" {
		return existingBinary(candidate, "LANTERN_BENCH_BINARY")
	}
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		name := "lantern"
		if runtime.GOOS == "windows" {
			name += ".exe"
		}
		sibling := filepath.Join(dir, name)
		if info, err := os.Stat(sibling); err == nil && !info.IsDir() {
			return filepath.Abs(sibling)
		}
	}
	if found, err := exec.LookPath("lantern"); err == nil {
		return existingBinary(found, "PATH")
	}
	return "", errors.New("cannot locate lantern binary: pass -binary, set LANTERN_BENCH_BINARY, or build lantern next to lantern-bench / on PATH")
}

func existingBinary(path, source string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("resolve binary from %s: %w", source, err)
	}
	info, err := os.Stat(abs)
	if err != nil {
		return "", fmt.Errorf("lantern binary from %s (%s): %w", source, abs, err)
	}
	if info.IsDir() {
		return "", fmt.Errorf("lantern binary from %s (%s) is a directory", source, abs)
	}
	return abs, nil
}
