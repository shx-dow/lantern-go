package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/shx-dow/lantern-go/internal/bench"
)

func TestParseSeed(t *testing.T) {
	cases := []struct {
		raw  string
		want uint64
	}{
		{"0x10", 16},
		{"0x4c616e7465726e42", 0x4c616e7465726e42},
		{"42", 42},
		{"077", 63},
		{"0b101", 5},
		{" 0x20 ", 32},
	}
	for _, tc := range cases {
		got, err := parseSeed(tc.raw)
		if err != nil || got != tc.want {
			t.Errorf("parseSeed(%q) = %d, %v; want %d", tc.raw, got, err, tc.want)
		}
	}
	for _, raw := range []string{"", "   ", "not-a-number", "-1", "0xzz"} {
		if _, err := parseSeed(raw); err == nil {
			t.Errorf("parseSeed(%q) should fail", raw)
		}
	}
}

func TestParseScenarios(t *testing.T) {
	got, err := parseScenarios(" startup, pairing ,, ")
	if err != nil {
		t.Fatalf("parseScenarios: %v", err)
	}
	if len(got) != 2 || got[0] != "startup" || got[1] != "pairing" {
		t.Fatalf("parseScenarios = %v, want [startup pairing]", got)
	}
	empty, err := parseScenarios(" , ")
	if err != nil || len(empty) != 0 {
		t.Fatalf("parseScenarios empty = %v, %v", empty, err)
	}
}

func TestResolveBinary(t *testing.T) {
	dir := t.TempDir()
	dummy := filepath.Join(dir, "lantern")
	if err := os.WriteFile(dummy, []byte("dummy"), 0o755); err != nil {
		t.Fatalf("write dummy: %v", err)
	}
	absDummy, err := filepath.Abs(dummy)
	if err != nil {
		t.Fatalf("abs dummy: %v", err)
	}
	got, err := resolveBinary(dummy)
	if err != nil || got != absDummy {
		t.Fatalf("resolveBinary flag = %q, %v; want %q", got, err, absDummy)
	}
	if _, err := resolveBinary(dir); err == nil || !strings.Contains(err.Error(), "directory") {
		t.Fatalf("resolveBinary directory error = %v", err)
	}
	if _, err := resolveBinary(filepath.Join(dir, "missing")); err == nil {
		t.Fatal("resolveBinary missing should fail")
	}

	t.Setenv("LANTERN_BENCH_BINARY", dummy)
	got, err = resolveBinary("")
	if err != nil || got != absDummy {
		t.Fatalf("resolveBinary env = %q, %v; want %q", got, err, absDummy)
	}
	second := filepath.Join(dir, "lantern2")
	if err := os.WriteFile(second, []byte("dummy2"), 0o755); err != nil {
		t.Fatalf("write second: %v", err)
	}
	absSecond, _ := filepath.Abs(second)
	got, err = resolveBinary(second)
	if err != nil || got != absSecond {
		t.Fatalf("resolveBinary flag precedence = %q, %v; want %q", got, err, absSecond)
	}

	t.Setenv("LANTERN_BENCH_BINARY", filepath.Join(dir, "missing-env"))
	if _, err := resolveBinary(""); err == nil || !strings.Contains(err.Error(), "LANTERN_BENCH_BINARY") {
		t.Fatalf("resolveBinary bad env error = %v", err)
	}
}

func patchRunBench(t *testing.T, fn func(context.Context, bench.Config) (*bench.Report, error)) {
	t.Helper()
	old := runBench
	runBench = fn
	t.Cleanup(func() { runBench = old })
}

func dummyBinary(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "lantern")
	if err := os.WriteFile(path, []byte("dummy"), 0o755); err != nil {
		t.Fatalf("write dummy binary: %v", err)
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		t.Fatalf("abs dummy: %v", err)
	}
	return abs
}

func passReport(total int) *bench.Report {
	scenarios := make([]bench.ScenarioResult, 0, total)
	for i := 0; i < total; i++ {
		scenarios = append(scenarios, bench.ScenarioResult{Name: "s", Status: bench.StatusPass})
	}
	return &bench.Report{
		SchemaVersion: bench.SchemaVersion,
		Status:        bench.StatusPass,
		Scenarios:     scenarios,
		Failures:      []bench.FailureRecord{},
		Summary:       bench.Summary{Total: total, Passed: total},
	}
}

func TestRunWritesJSONReportAndOutFile(t *testing.T) {
	binary := dummyBinary(t)
	outPath := filepath.Join(t.TempDir(), "report.json")
	var captured bench.Config
	calls := 0
	patchRunBench(t, func(ctx context.Context, cfg bench.Config) (*bench.Report, error) {
		calls++
		captured = cfg
		if ctx == nil {
			t.Error("context is nil")
		}
		return passReport(2), nil
	})
	args := []string{
		"-binary", binary,
		"-scenarios", " startup , pairing ",
		"-seed", "0x10",
		"-small-bytes", "1024",
		"-large-bytes", "2048",
		"-dir-bytes", "4096",
		"-dir-files", "3",
		"-concurrent-files", "2",
		"-concurrent-bytes", "512",
		"-interrupt-bytes", "8192",
		"-idle-window", "25ms",
		"-scenario-timeout", "10s",
		"-discovery-timeout", "2s",
		"-pairing-timeout", "3s",
		"-startup-timeout", "4s",
		"-poll-interval", "7ms",
		"-out", outPath,
	}
	var stdout, stderr bytes.Buffer
	code := run(args, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("run exit = %d, stderr=%q", code, stderr.String())
	}
	if calls != 1 {
		t.Fatalf("runBench calls = %d, want 1", calls)
	}
	if stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want empty on success", stderr.String())
	}
	if captured.LanternBinary != binary {
		t.Errorf("binary = %q, want %q", captured.LanternBinary, binary)
	}
	if len(captured.Scenarios) != 2 || captured.Scenarios[0] != "startup" || captured.Scenarios[1] != "pairing" {
		t.Errorf("scenarios = %v", captured.Scenarios)
	}
	if captured.Seed != 16 || captured.SmallBytes != 1024 || captured.LargeBytes != 2048 ||
		captured.DirectoryBytes != 4096 || captured.DirectoryFiles != 3 ||
		captured.ConcurrentFiles != 2 || captured.ConcurrentBytes != 512 ||
		captured.InterruptBytes != 8192 || captured.IdleWindow != 25*time.Millisecond ||
		captured.ScenarioTimeout != 10*time.Second || captured.DiscoveryTimeout != 2*time.Second ||
		captured.PairingTimeout != 3*time.Second || captured.StartupTimeout != 4*time.Second ||
		captured.PollInterval != 7*time.Millisecond {
		t.Errorf("captured config = %+v", captured)
	}
	if !strings.HasSuffix(stdout.String(), "\n") {
		t.Fatalf("stdout missing trailing newline: %q", stdout.String())
	}
	var decoded bench.Report
	if err := json.Unmarshal(stdout.Bytes(), &decoded); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", err, stdout.String())
	}
	if decoded.SchemaVersion != bench.SchemaVersion || decoded.Status != bench.StatusPass ||
		decoded.Summary.Total != 2 || decoded.Summary.Passed != 2 {
		t.Fatalf("decoded report = %+v", decoded)
	}
	fileBytes, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("read out file: %v", err)
	}
	if !bytes.Equal(fileBytes, stdout.Bytes()) {
		t.Fatalf("out file and stdout differ:\nfile=%s\nstdout=%s", fileBytes, stdout.String())
	}
}

func TestRunDefaultConfigFlags(t *testing.T) {
	binary := dummyBinary(t)
	def := bench.DefaultConfig()
	var captured bench.Config
	patchRunBench(t, func(ctx context.Context, cfg bench.Config) (*bench.Report, error) {
		captured = cfg
		return passReport(1), nil
	})
	var stdout, stderr bytes.Buffer
	if code := run([]string{"-binary", binary}, &stdout, &stderr); code != 0 {
		t.Fatalf("run exit = %d, stderr=%q", code, stderr.String())
	}
	if captured.LanternBinary != binary || captured.Seed != def.Seed ||
		captured.SmallBytes != def.SmallBytes || captured.LargeBytes != def.LargeBytes ||
		captured.DirectoryBytes != def.DirectoryBytes || captured.DirectoryFiles != def.DirectoryFiles ||
		captured.ConcurrentFiles != def.ConcurrentFiles || captured.ConcurrentBytes != def.ConcurrentBytes ||
		captured.InterruptBytes != def.InterruptBytes || captured.IdleWindow != def.IdleWindow ||
		captured.ScenarioTimeout != def.ScenarioTimeout || captured.DiscoveryTimeout != def.DiscoveryTimeout ||
		captured.PairingTimeout != def.PairingTimeout || captured.StartupTimeout != def.StartupTimeout ||
		captured.PollInterval != def.PollInterval {
		t.Fatalf("default config flags = %+v", captured)
	}
	if len(captured.Scenarios) != len(def.Scenarios) {
		t.Fatalf("default scenario list = %v, want %v", captured.Scenarios, def.Scenarios)
	}
}

func TestRunFailureExitCode(t *testing.T) {
	binary := dummyBinary(t)
	outPath := filepath.Join(t.TempDir(), "failed.json")
	patchRunBench(t, func(ctx context.Context, cfg bench.Config) (*bench.Report, error) {
		report := passReport(2)
		report.Status = bench.StatusFail
		report.Summary.Passed = 1
		report.Summary.Failed = 1
		report.Failures = []bench.FailureRecord{{
			Scenario: "pairing",
			Stage:    "pairing",
			Kind:     bench.FailError,
			Message:  "simulated pairing failure",
		}}
		report.Scenarios[1].Status = bench.StatusFail
		report.Scenarios[1].Failure = &bench.Failure{Stage: "pairing", Kind: bench.FailError, Message: "simulated pairing failure"}
		return report, nil
	})
	var stdout, stderr bytes.Buffer
	code := run([]string{"-binary", binary, "-out", outPath}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("run exit = %d, want 1; stderr=%q", code, stderr.String())
	}
	var decoded bench.Report
	if err := json.Unmarshal(stdout.Bytes(), &decoded); err != nil {
		t.Fatalf("stdout JSON: %v", err)
	}
	if decoded.Status != bench.StatusFail || len(decoded.Failures) != 1 ||
		decoded.Failures[0].Kind != bench.FailError {
		t.Fatalf("decoded failing report = %+v", decoded)
	}
	if !strings.Contains(stderr.String(), "1 of 2 scenarios failed") {
		t.Fatalf("stderr = %q", stderr.String())
	}
	fileBytes, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("read failed report file: %v", err)
	}
	if !bytes.Equal(fileBytes, stdout.Bytes()) {
		t.Fatal("failed report file does not match stdout")
	}
}

func TestRunSetupErrorExitCode(t *testing.T) {
	binary := dummyBinary(t)
	patchRunBench(t, func(ctx context.Context, cfg bench.Config) (*bench.Report, error) {
		return nil, errors.New("boom setup")
	})
	var stdout, stderr bytes.Buffer
	code := run([]string{"-binary", binary}, &stdout, &stderr)
	if code != 2 {
		t.Fatalf("run exit = %d, want 2", code)
	}
	if stdout.Len() != 0 {
		t.Fatalf("stdout = %q, want empty on setup error", stdout.String())
	}
	if !strings.Contains(stderr.String(), "boom setup") {
		t.Fatalf("stderr = %q", stderr.String())
	}
}

func TestRunArgumentErrorsAndHelp(t *testing.T) {
	binary := dummyBinary(t)
	cases := []struct {
		name string
		args []string
		code int
		want string
	}{
		{"help", []string{"-h"}, 0, "Usage: lantern-bench"},
		{"unexpected args", []string{"-binary", binary, "extra"}, 2, "unexpected arguments"},
		{"bad seed", []string{"-binary", binary, "-seed", "not-a-number"}, 2, "invalid -seed"},
		{"unknown flag", []string{"-nope"}, 2, "flag provided but not defined"},
		{"missing binary", []string{"-binary", filepath.Join(t.TempDir(), "missing")}, 2, "lantern binary"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := run(tc.args, &stdout, &stderr)
			if code != tc.code {
				t.Fatalf("exit = %d, want %d; stderr=%q", code, tc.code, stderr.String())
			}
			if !strings.Contains(stderr.String(), tc.want) {
				t.Fatalf("stderr = %q, want substring %q", stderr.String(), tc.want)
			}
			if stdout.Len() != 0 {
				t.Fatalf("stdout = %q, want empty", stdout.String())
			}
		})
	}
}
