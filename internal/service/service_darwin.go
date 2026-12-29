//go:build darwin

package service

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// plistPath is the per-user launch agent. launchd reads this directory for
// agents that run as the logged-in user, which is exactly the privilege the
// daemon needs.
func plistPath() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return filepath.Join(os.TempDir(), "lantern", launchdLabel+".plist")
	}
	return filepath.Join(home, "Library", "LaunchAgents", launchdLabel+".plist")
}

func logDir() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return filepath.Join(os.TempDir(), "lantern")
	}
	return filepath.Join(home, "Library", "Logs", "lantern")
}

// homeDir returns the current user's home directory for the plist's absolute
// log paths. launchd does not expand "~".
func homeDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("cannot find the home directory for a per-user service: %w", err)
	}
	if home == "" {
		return "", errors.New("cannot find the home directory for a per-user service")
	}
	return home, nil
}

func launchdDomain() string { return "gui/" + strconv.Itoa(os.Getuid()) }
func launchdTarget() string { return launchdDomain() + "/" + launchdLabel }

func launchctl(ctx context.Context, args ...string) ([]byte, error) {
	out, err := commandRunner(ctx, "launchctl", args...)
	if err != nil {
		return out, fmt.Errorf("launchctl %s: %w%s", args[0],
			missingCommand(err, "launchctl", "launchd is not available here"), outputSuffix(out))
	}
	return out, nil
}

// Only treat explicit service absence as an already-unloaded agent. A
// missing GUI domain or a permission failure must reach the caller.
func agentNotLoaded(out []byte) bool {
	text := strings.ToLower(string(out))
	return strings.Contains(text, "could not find service") || strings.Contains(text, "no such process")
}

func bootout(ctx context.Context) error {
	out, err := launchctl(ctx, "bootout", launchdTarget())
	if err != nil && !agentNotLoaded(out) {
		return err
	}
	return nil
}

// Install replaces the launch agent with the operator's daemon arguments and
// bootstraps it so it runs now and at every login.
func Install(ctx context.Context, opts Options) (Status, error) {
	if err := ctx.Err(); err != nil {
		return Status{}, err
	}
	if err := validateArgs(opts.DaemonArgs); err != nil {
		return Status{}, err
	}
	home, err := homeDir()
	if err != nil {
		return Status{}, err
	}
	if regs := otherRegistrations(); len(regs) > 0 {
		return Status{}, conflictError(regs)
	}
	exe, err := executablePath()
	if err != nil {
		return Status{}, err
	}
	path := plistPath()
	installed, err := launchAgentInstalled(path)
	if err != nil {
		return Status{}, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return Status{}, fmt.Errorf("create LaunchAgents directory: %w", err)
	}
	if err := os.MkdirAll(logDir(), 0o755); err != nil {
		return Status{}, fmt.Errorf("create log directory: %w", err)
	}
	// Prepare the replacement before stopping a working agent. Keep the old
	// plist intact until launchd has released the label.
	f, err := os.CreateTemp(filepath.Dir(path), ".lanternd-*")
	if err != nil {
		return Status{}, fmt.Errorf("prepare launch agent %s: %w", path, err)
	}
	defer os.Remove(f.Name())
	if err = f.Chmod(0o644); err == nil {
		_, err = f.WriteString(launchdPlist(exe, home, opts.DaemonArgs))
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return Status{}, fmt.Errorf("write launch agent %s: %w", path, err)
	}
	// A first install has no registration to stop. Don't boot out a job
	// from another location just because it has the same label.
	if installed {
		if err := bootout(ctx); err != nil {
			return Status{}, err
		}
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return Status{}, fmt.Errorf("replace launch agent %s: %w", path, err)
	}
	if _, err := launchctl(ctx, "bootstrap", launchdDomain(), path); err != nil {
		return Status{}, err
	}
	st, err := Inspect(ctx)
	if err != nil {
		return st, err
	}
	if !st.Running {
		st.LogTail = plistLogTail()
	}
	return st, nil
}

// plistLogTail returns the last lines launchd captured on stderr, which is
// where the daemon's own reason for exiting lands when a start fails.
func plistLogTail() string {
	f, err := os.Open(filepath.Join(logDir(), "lanternd.err.log"))
	if err != nil {
		return ""
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return ""
	}
	size := min(info.Size(), 8<<10)
	body := make([]byte, size)
	if _, err := f.ReadAt(body, info.Size()-size); err != nil {
		return ""
	}
	return logTail(string(body), 15)
}

// Tests redirect the system-wide search as well as the user's home.
var systemLaunchAgentsDir = "/Library/LaunchAgents"

// The suggested commands contain paths and labels from other users' plists.
func launchdShellArg(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
}

// otherRegistrations finds launch agents that already run a Lantern daemon.
// Two loaded agents compete for the identity directory and the port.
func otherRegistrations() []registration {
	ours := plistPath()
	var regs []registration
	for _, dir := range []string{filepath.Dir(ours), systemLaunchAgentsDir} {
		entries, _ := os.ReadDir(dir)
		for _, entry := range entries {
			path := filepath.Join(dir, entry.Name())
			if path == ours || entry.IsDir() || !strings.HasSuffix(path, ".plist") {
				continue
			}
			body, err := os.ReadFile(path)
			if err != nil {
				continue
			}
			label, runsDaemon := plistRegistration(body)
			if !runsDaemon && label != launchdLabel {
				continue
			}
			if label == "" {
				label = strings.TrimSuffix(filepath.Base(path), ".plist")
			}
			regs = append(regs, registration{
				Path:   path,
				Remove: "launchctl bootout " + launchdShellArg(launchdDomain()+"/"+label) + " && rm " + launchdShellArg(path),
			})
		}
	}
	return regs
}

// Read the top-level XML plist dictionary. A label or log path containing
// "lantern" says nothing about which program receives the "daemon" argument.
func plistRegistration(body []byte) (label string, runsDaemon bool) {
	type field struct {
		Text string   `xml:",chardata"`
		Args []string `xml:"string"`
	}
	var plist struct {
		Dict struct {
			Fields []field `xml:",any"`
		} `xml:"dict"`
	}
	if xml.Unmarshal(body, &plist) != nil {
		return "", false
	}
	var program string
	var args []string
	fields := plist.Dict.Fields
	for i := 0; i+1 < len(fields); i += 2 {
		switch fields[i].Text {
		case "Label":
			label = fields[i+1].Text
		case "Program":
			program = fields[i+1].Text
		case "ProgramArguments":
			args = fields[i+1].Args
		}
	}
	if len(args) < 2 {
		return label, false
	}
	if program == "" {
		program = args[0]
	}
	// A hand-written plist may use env to resolve lantern on PATH.
	if filepath.Base(program) == "env" && len(args) >= 3 {
		args = args[1:]
		program = args[0]
	}
	if !strings.EqualFold(filepath.Base(program), "lantern") {
		return label, false
	}
	// Hand-written agents can put global flags before the subcommand.
	for i := 1; i < len(args); i++ {
		arg := args[i]
		if !strings.HasPrefix(arg, "-") {
			return label, arg == "daemon"
		}
		if !strings.Contains(arg, "=") {
			switch strings.TrimLeft(arg, "-") {
			case "json", "daemon", "probe-peers":
			case "h", "help", "":
				return label, false
			default:
				i++ // skip the value of a global flag, e.g. --out daemon
			}
		}
	}
	return label, false
}

func launchAgentInstalled(path string) (bool, error) {
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read launch agent %s: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return false, fmt.Errorf("launch agent %s is not a regular file", path)
	}
	return true, nil
}

// Uninstall boots the agent out and removes the plist. removed reports
// whether there was a plist to remove.
func Uninstall(ctx context.Context) (removed bool, err error) {
	path := plistPath()
	if installed, err := launchAgentInstalled(path); err != nil || !installed {
		return false, err
	}
	// Bootout first: removing the file alone would leave the running daemon
	// orphaned with no way to stop it through launchd.
	if err := bootout(ctx); err != nil {
		return false, err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, fmt.Errorf("remove launch agent %s: %w", path, err)
	}
	return true, nil
}

// Inspect reports whether the plist exists and whether launchd says the agent
// is running.
func Inspect(ctx context.Context) (Status, error) {
	st, _, err := inspectLaunchAgent(ctx)
	return st, err
}

// Start needs to distinguish a loaded but idle job from an unloaded one.
func inspectLaunchAgent(ctx context.Context) (Status, bool, error) {
	st := Status{Supported: true, Platform: "launchd", UnitPath: plistPath()}
	installed, err := launchAgentInstalled(st.UnitPath)
	if err != nil {
		return st, false, err
	}
	if !installed {
		st.Detail = "no launch agent at " + st.UnitPath
		st.Fix = "lantern service install"
		return st, false, nil
	}
	st.Installed = true

	out, err := launchctl(ctx, "print", launchdTarget())
	if err != nil {
		if !agentNotLoaded(out) {
			return st, false, err
		}
		st.Detail = "launch agent at " + st.UnitPath + " is installed but not loaded"
		st.Fix = "launchctl bootstrap " + launchdDomain() + " " + launchdShellArg(st.UnitPath)
		return st, false, nil
	}

	for line := range strings.Lines(string(out)) {
		if state, ok := strings.CutPrefix(strings.TrimSpace(line), "state = "); ok {
			st.Running = state == "running"
			break
		}
	}
	if st.Running {
		st.Detail = "launch agent at " + st.UnitPath + " is running"
	} else {
		st.Detail = "launch agent at " + st.UnitPath + " is installed but not running"
		st.Fix = "launchctl kickstart " + launchdTarget()
	}
	return st, true, nil
}

// Start starts the installed registration with its existing daemon arguments.
func Start(ctx context.Context) error {
	st, loaded, err := inspectLaunchAgent(ctx)
	if err != nil || st.Running {
		return err
	}
	if !st.Installed {
		return errors.New(st.Detail)
	}
	if loaded {
		_, err = launchctl(ctx, "kickstart", launchdTarget())
	} else {
		_, err = launchctl(ctx, "bootstrap", launchdDomain(), st.UnitPath)
	}
	return err
}
