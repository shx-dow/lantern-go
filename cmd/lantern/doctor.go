package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/shx-dow/lantern-go/internal/daemon"
	"github.com/shx-dow/lantern-go/internal/doctor"
	"github.com/shx-dow/lantern-go/internal/service"
	"github.com/shx-dow/lantern-go/pkg/lanternclient"
)

// doctorUsage is the help text for `lantern doctor`, also shown by
// `lantern help doctor`.
const doctorUsage = `lantern doctor [flags]

Checks a Lantern setup and prints what is wrong plus the command that fixes
it. Every check is read-only: nothing is paired, dialed for real, or written.

The failures this exists for are silent ones. A dismissed Windows Firewall
prompt, a network that drops mDNS (WSL2 NAT, Docker, corporate Wi-Fi), and a
device that is simply switched off all look identical from the outside.

Flags:
  --probe-peers      dial each paired device to test reachability, rather than
                     reporting only whether a connection happens to be open
  --config FILE      daemon config file to check (default: the per-user
                     lanternd.json for a loopback daemon); pass the same file
                     the daemon runs with
  --daemon-url URL   daemon base URL (same as $LANTERND_URL)
  --daemon-token T   daemon bearer token (same as $LANTERN_DAEMON_TOKEN)
  --token-file FILE  file holding the daemon token (same as
                     $LANTERN_DAEMON_TOKEN_FILE). Read only for a loopback URL.
  --json             machine-readable JSON on stdout

Point it at a daemon with the same environment the CLI and MCP shim use:
  LANTERND_URL           daemon base URL (default http://127.0.0.1:43782)
  LANTERN_DAEMON_TOKEN   daemon bearer token (or $LANTERND_TOKEN)
  LANTERN_DAEMON_TOKEN_FILE  token file, for a daemon with a custom --data-dir

With neither token variable set, a loopback daemon's token file is read
automatically, so a fresh setup needs no exports.

Examples:
  lantern doctor
  export LANTERND_URL=http://127.0.0.1:43792
  export LANTERN_DAEMON_TOKEN=$(cat ~/.local/share/lantern/.lanternd-token)
  lantern doctor --probe-peers
  lantern doctor --daemon-url http://127.0.0.1:43792
`

// runDoctor handles `lantern doctor` with its own flag set, so doctor flags
// are parsed by Go's flag package rather than the CLI's positional parser.
func runDoctor(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	fs.Usage = func() { fmt.Fprint(os.Stderr, doctorUsage) }
	probe := fs.Bool("probe-peers", false, "dial each paired device to test reachability")
	jsonOut := fs.Bool("json", false, "machine-readable JSON on stdout")
	configPath := fs.String("config", "", "daemon config file to check")
	base := fs.String("daemon-url", "", "daemon base URL (same as $LANTERND_URL)")
	tokenFlag := fs.String("daemon-token", "", "daemon bearer token (same as $LANTERN_DAEMON_TOKEN)")
	tokenFile := fs.String("token-file", "", "file holding the daemon bearer token (same as $LANTERN_DAEMON_TOKEN_FILE)")
	if err := fs.Parse(args); err != nil {
		return err
	}

	// Flags win over the environment, which wins over the default, so doctor
	// resolves its target exactly the way the rest of the CLI does. The token
	// file is the same last resort the CLI and MCP shim use, gated on a
	// loopback URL.
	addr := firstEnv(*base, os.Getenv("LANTERND_URL"), defaultDaemonURL)
	token, err := lanternclient.ResolveToken(normalizeBaseURL(addr), firstEnv(*tokenFlag, os.Getenv("LANTERN_DAEMON_TOKEN"), os.Getenv("LANTERND_TOKEN")), *tokenFile)
	if err != nil {
		return err
	}
	return runDoctorReport(ctx, lanternclient.New(normalizeBaseURL(addr), token), doctorOptions(ctx, addr, doctor.Options{
		Token:      token,
		ProbePeers: *probe,
		ConfigPath: doctorConfigPath(*configPath, addr),
	}), *jsonOut, out)
}

// doctorConfigPath picks the daemon config file to inspect. An explicit
// --config always wins. Otherwise the per-user file is checked only for a
// loopback daemon: a config on this machine says nothing about a daemon
// running on another one, the same reason the token file is loopback-only.
func doctorConfigPath(flagValue, daemonURL string) string {
	if flagValue != "" {
		return flagValue
	}
	if lanternclient.IsLoopbackURL(daemonURL) {
		return daemon.DefaultConfigPath()
	}
	return ""
}

// runDoctorFlags serves doctor when it arrived with CLI flags parsed, so
// `lantern --daemon-url :43792 doctor` works the same as the env vars.
func runDoctorFlags(ctx context.Context, opts cliOptions, out io.Writer) error {
	token, err := opts.resolvedToken()
	if err != nil {
		return err
	}
	report := doctor.Run(ctx, lanternclient.New(opts.daemonURL, token), doctorOptions(ctx, opts.daemonURL, doctor.Options{
		Token:      token,
		ProbePeers: opts.probePeers,
		ConfigPath: doctorConfigPath("", opts.daemonURL),
	}))
	renderDoctorReport(report, opts.jsonOut, out)
	if report.Failed() {
		return errSilent
	}
	return nil
}

// doctorOptions adds the local service check only when doctor is pointed at a
// loopback daemon. A service on this machine says nothing about a daemon on
// another one, the same reason the token file and config path are loopback-only.
func doctorOptions(ctx context.Context, addr string, o doctor.Options) doctor.Options {
	if lanternclient.IsLoopbackURL(addr) {
		o.ServiceStatus = func() (service.Status, error) { return service.Inspect(ctx) }
	}
	return o
}

func runDoctorReport(ctx context.Context, client *lanternclient.Client, opts doctor.Options, jsonOut bool, out io.Writer) error {
	report := doctor.Run(ctx, client, opts)
	renderDoctorReport(report, jsonOut, out)
	if report.Failed() {
		return errSilent
	}
	return nil
}

// renderDoctorReport prints the report. Human output puts the fix under the
// check that needs it, since that pairing is what makes the command useful;
// JSON keeps one flat object per check for agents.
func renderDoctorReport(report doctor.Report, jsonOut bool, out io.Writer) {
	if jsonOut {
		enc := json.NewEncoder(out)
		_ = enc.Encode(report)
		return
	}
	for _, c := range report.Checks {
		fmt.Fprintf(out, "%s %-18s %s\n", doctorMark(c.Status), c.Name, c.Detail)
		if c.Fix != "" {
			fmt.Fprintf(out, "  %-20s fix: %s\n", "", c.Fix)
		}
	}
	fmt.Fprintln(out)
	if report.Healthy {
		fmt.Fprintln(out, "no blocking problems found; warnings above are things Lantern works around")
		return
	}
	fmt.Fprintln(out, "some checks failed; each fix above is the next command to run")
}

func doctorMark(s doctor.Status) string {
	switch s {
	case doctor.Pass:
		return "ok  "
	case doctor.Warn:
		return "warn"
	case doctor.Fail:
		return "FAIL"
	default:
		return "skip"
	}
}

// errSilent means "already reported to the user"; the caller exits non-zero
// without printing a second message.
var errSilent = fmt.Errorf("")

func firstEnv(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
