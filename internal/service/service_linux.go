//go:build linux

package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"
)

// systemdUnitName is the unit's name under the user manager.
const systemdUnitName = "lanternd.service"

// Tests substitute a private directory for the system-wide user units.
var systemdUserDir = "/etc/systemd/user"

// unitPath is the systemd user unit for this user. XDG_CONFIG_HOME is
// honoured because systemd does, so a user with a relocated config directory
// still finds the unit.
func unitPath() string {
	if dir := os.Getenv("XDG_CONFIG_HOME"); dir != "" {
		return filepath.Join(dir, "systemd", "user", systemdUnitName)
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return filepath.Join(os.TempDir(), "lantern", "systemd", "user", systemdUnitName)
	}
	return filepath.Join(home, ".config", "systemd", "user", systemdUnitName)
}

// Install enables the unit at login and applies its daemon arguments now.
func Install(ctx context.Context, opts Options) (Status, error) {
	if err := validateArgs(opts.DaemonArgs); err != nil {
		return Status{}, err
	}
	if regs := otherRegistrations(); len(regs) > 0 {
		return Status{}, conflictError(regs)
	}
	exe, err := executablePath()
	if err != nil {
		return Status{}, err
	}
	if strings.IndexFunc(exe, unicode.IsControl) >= 0 {
		return Status{}, errors.New("systemd does not allow control characters in the executable path")
	}
	path := unitPath()
	body := systemdUnit(exe, opts.DaemonArgs)
	previous, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return Status{}, fmt.Errorf("read unit %s: %w", path, err)
	}
	existing := err == nil
	changed := existing && string(previous) != body
	if !existing || changed {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return Status{}, fmt.Errorf("create unit directory: %w", err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			return Status{}, fmt.Errorf("write unit %s: %w", path, err)
		}
	}
	err = systemctl(ctx, "daemon-reload")
	reloaded := err == nil
	if reloaded {
		err = enableUnit(ctx, changed)
	}
	if err != nil {
		// Restore the previous definition on disk and in the manager so
		// a retry still sees the need for a restart.
		if changed {
			if restoreErr := os.WriteFile(path, previous, 0o644); restoreErr != nil {
				return Status{}, errors.Join(err, fmt.Errorf("restore unit %s: %w", path, restoreErr))
			}
			if reloaded {
				err = errors.Join(err, systemctl(ctx, "daemon-reload"))
			}
		}
		return Status{}, err
	}
	// Type=simple can report success before the daemon immediately exits.
	st, err := Inspect(ctx)
	if err != nil {
		return st, err
	}
	if !st.Running {
		st.LogTail = journalTail(ctx)
	}
	return st, nil
}

func enableUnit(ctx context.Context, changed bool) error {
	if !changed {
		return systemctl(ctx, "enable", "--now", systemdUnitName)
	}
	// enable --now leaves an active process using its old arguments.
	// restart also starts an inactive unit, so only request one start job.
	if err := systemctl(ctx, "enable", systemdUnitName); err != nil {
		return err
	}
	return systemctl(ctx, "restart", systemdUnitName)
}

func systemctl(ctx context.Context, args ...string) error {
	out, err := commandRunner(ctx, "systemctl", append([]string{"--user"}, args...)...)
	if err != nil {
		return fmt.Errorf("systemctl --user %s: %w%s", strings.Join(args, " "),
			missingCommand(err, "systemctl", "systemd user services are not available here; run \"lantern daemon\" under your init system instead"),
			outputSuffix(out))
	}
	return nil
}

// journalTail returns the user journal's last lines for the unit, or "" when
// journalctl is missing or the journal has nothing yet.
func journalTail(ctx context.Context) string {
	out, err := commandRunner(ctx, "journalctl", "--user", "-u", systemdUnitName, "-n", "15", "--no-pager", "--output=cat")
	if err != nil {
		return ""
	}
	return logTail(string(out), 15)
}

// otherRegistrations finds other systemd user units that already run a Lantern
// daemon. Installing alongside one would leave both enabled, so the next login
// would start two daemons and one would fail on the identity directory. The
// search reads unit files rather than asking systemd: it covers the per-user
// and system-wide user unit directories, which is where a hand-written unit
// lives, and needs no bus connection.
func otherRegistrations() []registration {
	ours := unitPath()
	var regs []registration
	for _, dir := range []string{filepath.Dir(ours), systemdUserDir} {
		entries, _ := os.ReadDir(dir)
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".service") {
				continue
			}
			path := filepath.Join(dir, entry.Name())
			if path == ours {
				continue
			}
			body, err := os.ReadFile(path)
			if err != nil {
				continue
			}
			if !runsLanternDaemon(string(body)) {
				continue
			}
			regs = append(regs, registration{
				Path:   path,
				Remove: "systemctl --user disable --now " + filepath.Base(path) + " && rm " + path,
			})
		}
	}
	return regs
}

// runsLanternDaemon reports whether a unit's ExecStart names a lantern binary
// and the daemon subcommand. The executable may carry systemd's command
// prefixes and the path may be quoted, including when it contains spaces.
func runsLanternDaemon(body string) bool {
	body = strings.ReplaceAll(body, "\\\n", " ")
	for _, line := range strings.Split(body, "\n") {
		key, value, ok := strings.Cut(line, "=")
		if !ok || strings.TrimSpace(key) != "ExecStart" {
			continue
		}
		fields := splitUnitArgs(strings.TrimSpace(value))
		if len(fields) < 2 {
			continue
		}
		exe := strings.TrimLeft(fields[0], "-+!@:")
		base := strings.ToLower(filepath.Base(exe))
		if base != "lantern" && base != "lantern.exe" {
			continue
		}
		args := fields[1:]
		if strings.Contains(strings.TrimSuffix(fields[0], exe), "@") {
			args = args[1:] // explicit argv[0]
		}
		for len(args) > 0 {
			f := args[0]
			args = args[1:]
			if f == "daemon" {
				return true
			}
			// Only the command counts, not a later operand like "help daemon".
			if !strings.HasPrefix(f, "-") {
				break
			}
			if !strings.Contains(f, "=") && len(args) > 0 {
				switch strings.TrimLeft(f, "-") {
				case "", "json", "daemon", "probe-peers", "overwrite", "help", "h":
				default:
					args = args[1:] // value of a global flag
				}
			}
		}
	}
	return false
}

// splitUnitArgs splits one ExecStart value the way systemd does for the simple
// case that matters here: whitespace separates arguments, single or double
// quotes group a path that contains spaces, and a backslash escapes the next
// character. It is not a full implementation of systemd's escaping; it only
// has to be good enough to recognise a unit.
func splitUnitArgs(s string) []string {
	var args []string
	var cur strings.Builder
	inArg := false
	quote := byte(0)
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '\\' && i+1 < len(s):
			i++
			cur.WriteByte(s[i])
			inArg = true
		case quote != 0:
			if c == quote {
				quote = 0
				continue
			}
			cur.WriteByte(c)
		case c == '\'' || c == '"':
			quote = c
			inArg = true
		case c == ' ' || c == '\t':
			if inArg {
				args = append(args, cur.String())
				cur.Reset()
				inArg = false
			}
		default:
			cur.WriteByte(c)
			inArg = true
		}
	}
	if inArg {
		args = append(args, cur.String())
	}
	return args
}

func unitInstalled(path string) (bool, error) {
	fi, err := os.Stat(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return false, nil
	case err != nil:
		return false, fmt.Errorf("read unit %s: %w", path, err)
	case fi.IsDir():
		return false, fmt.Errorf("%s is a directory, not a unit file", path)
	}
	return true, nil
}

// Uninstall stops and disables the unit, then removes it. removed reports
// whether the file was removed, even if the final reload failed.
func Uninstall(ctx context.Context) (removed bool, err error) {
	path := unitPath()
	if installed, err := unitInstalled(path); err != nil || !installed {
		return false, err
	}
	// Leave the registration available for a retry if the stop failed.
	if err := systemctl(ctx, "disable", "--now", systemdUnitName); err != nil {
		return false, err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, fmt.Errorf("remove unit %s: %w", path, err)
	}
	return true, systemctl(ctx, "daemon-reload")
}

// Inspect reports whether the unit exists, whether it is active, and whether
// the user manager survives logout. It runs only read-only systemctl and
// loginctl queries.
func Inspect(ctx context.Context) (Status, error) {
	st := Status{Supported: true, Platform: "systemd", UnitPath: unitPath()}
	installed, err := unitInstalled(st.UnitPath)
	if err != nil {
		return st, err
	}
	if !installed {
		st.Detail = "no systemd user unit at " + st.UnitPath
		st.Fix = "lantern service install"
		return st, nil
	}
	st.Installed = true

	out, err := commandRunner(ctx, "systemctl", "--user", "is-active", systemdUnitName)
	if err != nil {
		if missing := missingCommand(err, "systemctl", "systemd user services are not available here"); missing != err {
			return st, missing
		}
		// systemctl exists but no user manager is running (a container, WSL
		// without systemd, or a host booted with another init). That is not
		// "the service is stopped": starting it would fail the same way.
		text := strings.ToLower(string(out))
		if strings.Contains(text, "failed to connect to bus") || strings.Contains(text, "system has not been booted with systemd") {
			return st, fmt.Errorf("systemd user manager is not available: %s", strings.TrimSpace(string(out)))
		}
		// is-active exits non-zero for known non-running states. Other
		// failures, including cancellation, cannot establish service state.
		switch strings.TrimSpace(string(out)) {
		case "inactive", "failed", "activating", "deactivating", "maintenance", "unknown":
		default:
			return st, fmt.Errorf("systemctl --user is-active %s: %w%s", systemdUnitName, err, outputSuffix(out))
		}
	}
	switch strings.TrimSpace(string(out)) {
	case "active", "reloading", "refreshing":
		st.Running = true
	}

	if st.Running {
		st.Detail = "systemd user unit at " + st.UnitPath + " is active"
	} else {
		st.Detail = "systemd user unit at " + st.UnitPath + " is installed but not running"
		st.Fix = "systemctl --user start " + systemdUnitName
	}

	if linger, ok := lingerEnabled(ctx); ok {
		st.Linger = &linger
		if !linger {
			st.Detail += "; lingering is off, so it stops when you log out"
		}
	}
	return st, nil
}

// lingerEnabled asks systemd whether this user's manager survives logout. A
// host without loginctl, or a user with no logind session, answers "unknown"
// rather than "off", so the check does not invent a warning.
func lingerEnabled(ctx context.Context) (bool, bool) {
	out, err := commandRunner(ctx, "loginctl", "show-user", strconv.Itoa(os.Getuid()), "--property=Linger")
	if err != nil {
		return false, false
	}
	switch strings.TrimSpace(string(out)) {
	case "Linger=yes":
		return true, true
	case "Linger=no":
		return false, true
	default:
		return false, false
	}
}

// Start starts the installed registration with its existing daemon arguments.
func Start(ctx context.Context) error {
	installed, err := unitInstalled(unitPath())
	if err != nil {
		return err
	}
	if !installed {
		return errors.New("no systemd user unit installed; run \"lantern service install\"")
	}
	return enableUnit(ctx, false)
}
