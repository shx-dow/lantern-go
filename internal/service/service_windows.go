//go:build windows

package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	// runKey is the per-user Run key. HKCU means no elevation and no effect on
	// other users, which matches the daemon's per-user identity and roots.
	runSubkey = `Software\Microsoft\Windows\CurrentVersion\Run`
	runKey    = `HKCU\` + runSubkey
	// runValue is the value name under that key.
	runValue = "Lantern"
)

// Use the registry API throughout. Parsing reg.exe output loses value names
// with spaces and cannot distinguish a missing entry from an access error.
type startupKey interface {
	ReadValueNames(int) ([]string, error)
	GetStringValue(string) (string, uint32, error)
	SetStringValue(string, string) error
	DeleteValue(string) error
	Close() error
}

var openRunKey = func(access uint32, create bool) (startupKey, error) {
	if create {
		key, _, err := registry.CreateKey(registry.CURRENT_USER, runSubkey, access)
		return key, err
	}
	return registry.OpenKey(registry.CURRENT_USER, runSubkey, access)
}

var windowsExecutable = executablePath

// daemonCommand matches a direct daemon invocation. Other programs can have
// both "lantern" and "daemon" in their arguments or directory names.
func daemonCommand(line string) []string {
	args, err := windows.DecomposeCommandLine(strings.TrimLeft(line, " \t"))
	if err != nil || len(args) < 2 || args[1] != "daemon" {
		return nil
	}
	base := filepath.Base(args[0])
	if !strings.EqualFold(base, "lantern.exe") && !strings.EqualFold(base, "lantern") {
		return nil
	}
	return args
}

// Only manage the kind of entry we install. A different application may
// already own the same value name. An older Lantern path can be upgraded.
func startupArgs(key startupKey) ([]string, error) {
	value, typ, err := key.GetStringValue(runValue)
	if errors.Is(err, registry.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read Lantern startup entry: %w", err)
	}
	args := daemonCommand(value)
	if typ != registry.SZ || args == nil || !filepath.IsAbs(args[0]) || !strings.EqualFold(filepath.Base(args[0]), "lantern.exe") {
		return nil, fmt.Errorf("invalid Lantern startup entry at %s\\%s", runKey, runValue)
	}
	return args, nil
}

// Install writes the per-user startup value with the operator's daemon
// arguments. It takes effect at the next sign-in; a daemon started by hand now
// is left alone.
func Install(ctx context.Context, opts Options) (Status, error) {
	if err := ctx.Err(); err != nil {
		return Status{}, err
	}
	if err := validateArgs(opts.DaemonArgs); err != nil {
		return Status{}, err
	}
	exe, err := windowsExecutable()
	if err != nil {
		return Status{}, err
	}
	if !filepath.IsAbs(exe) || !strings.EqualFold(filepath.Base(exe), "lantern.exe") {
		return Status{}, errors.New("install Windows startup from lantern.exe at a stable absolute path")
	}
	key, err := openRunKey(registry.QUERY_VALUE|registry.SET_VALUE, true)
	if err != nil {
		return Status{}, fmt.Errorf("open %s: %w", runKey, err)
	}
	defer key.Close()
	current, err := startupArgs(key)
	if err != nil {
		return Status{}, err
	}
	regs, err := otherRegistrations(key)
	if err != nil {
		return Status{}, err
	}
	if len(regs) > 0 {
		return Status{}, conflictError(regs)
	}
	if err := ctx.Err(); err != nil {
		return Status{}, err
	}
	if current == nil || current[0] != exe || !slices.Equal(current[2:], opts.DaemonArgs) {
		if err := key.SetStringValue(runValue, windowsRunValue(exe, opts.DaemonArgs)); err != nil {
			return Status{}, fmt.Errorf("write Lantern startup entry: %w", err)
		}
	}
	return Inspect(ctx)
}

// otherRegistrations finds other Run values that start a Lantern daemon. Two
// entries would start two daemons at the next sign-in, and the second would
// fail on the identity directory.
func otherRegistrations(key startupKey) ([]registration, error) {
	names, err := key.ReadValueNames(-1)
	if err != nil {
		return nil, fmt.Errorf("list %s: %w", runKey, err)
	}
	var regs []registration
	for _, name := range names {
		if strings.EqualFold(name, runValue) {
			continue
		}
		value, typ, err := key.GetStringValue(name)
		if errors.Is(err, registry.ErrUnexpectedType) || errors.Is(err, registry.ErrNotExist) {
			continue
		}
		if err == nil && typ == registry.EXPAND_SZ {
			value, err = registry.ExpandString(value)
		}
		if err != nil {
			return nil, fmt.Errorf("read startup entry %q: %w", name, err)
		}
		if daemonCommand(value) == nil {
			continue
		}
		// Quote the name as a literal for PowerShell.
		regs = append(regs, registration{
			Path:   runKey + `\` + name,
			Remove: "reg delete " + runKey + " /v '" + strings.ReplaceAll(name, "'", "''") + "' /f",
		})
	}
	return regs, nil
}

// Uninstall removes the startup value. It does not stop a daemon the user
// started by hand; the registration is all this command owns. removed reports
// whether the value was there.
func Uninstall(ctx context.Context) (removed bool, err error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	key, err := openRunKey(registry.QUERY_VALUE|registry.SET_VALUE, false)
	if errors.Is(err, registry.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("open %s: %w", runKey, err)
	}
	defer key.Close()
	if args, err := startupArgs(key); err != nil || args == nil {
		return false, err
	}
	if err := key.DeleteValue(runValue); errors.Is(err, registry.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return false, fmt.Errorf("remove Lantern startup entry: %w", err)
	}
	return true, nil
}

// Query command lines in this session because the status CLI itself also
// appears as lantern.exe. JSON preserves quoting and embedded newlines.
const daemonQuery = `
$ErrorActionPreference = 'Stop'
[Console]::OutputEncoding = [System.Text.UTF8Encoding]::new($false)
$session = (Get-Process -Id $PID).SessionId
$lines = @(Get-CimInstance Win32_Process -Filter "Name = 'lantern.exe' AND SessionId = $session" |
    Select-Object -ExpandProperty CommandLine)
if ($lines.Count -eq 0) { '[]' } else { ConvertTo-Json -InputObject $lines -Compress }
`

func installedStartup(ctx context.Context) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	key, err := openRunKey(registry.QUERY_VALUE, false)
	if errors.Is(err, registry.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", runKey, err)
	}
	defer key.Close()
	return startupArgs(key)
}

// Separate development profiles can run in the same session. Match the
// registered executable and arguments, not just the image name.
func daemonRunning(ctx context.Context, installed []string) (bool, error) {
	out, err := commandRunner(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", daemonQuery)
	if err != nil {
		return false, fmt.Errorf("query Lantern processes: %w", err)
	}
	var lines []string
	if err := json.Unmarshal(out, &lines); err != nil {
		return false, fmt.Errorf("decode Lantern process list: %w", err)
	}
	if lines == nil {
		return false, errors.New("missing Lantern process list")
	}
	for _, line := range lines {
		if line == "" {
			return false, errors.New("cannot read Lantern process command line")
		}
		args := daemonCommand(line)
		if args != nil && strings.EqualFold(filepath.Clean(args[0]), filepath.Clean(installed[0])) && slices.Equal(args[1:], installed[1:]) {
			return true, nil
		}
	}
	return false, nil
}

// Inspect also counts a matching hand-started daemon in the current session.
func Inspect(ctx context.Context) (Status, error) {
	st := Status{Supported: true, Platform: "windows-startup", UnitPath: runKey + `\` + runValue}
	args, err := installedStartup(ctx)
	if err != nil {
		return st, err
	}
	if args == nil {
		st.Detail = "no per-user startup entry for Lantern"
		st.Fix = "lantern service install"
		return st, nil
	}
	st.Installed = true
	st.Running, err = daemonRunning(ctx, args)
	if err != nil {
		return st, err
	}
	if st.Running {
		st.Detail = "per-user startup entry at " + st.UnitPath + " is installed and the Lantern daemon is running"
	} else {
		st.Detail = "per-user startup entry at " + st.UnitPath + " is installed; it starts at the next sign-in"
		st.Fix = "lantern daemon"
	}
	return st, nil
}

// Start launches the registered command unless it is already running.
func Start(ctx context.Context) error {
	args, err := installedStartup(ctx)
	if err != nil {
		return err
	}
	if args == nil {
		return errors.New("no per-user startup entry for Lantern")
	}
	if err := validateArgs(args[2:]); err != nil {
		return err
	}
	if running, err := daemonRunning(ctx, args); err != nil || running {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := launchWindowsDaemon(args); err != nil {
		return fmt.Errorf("start Lantern daemon: %w", err)
	}
	return nil
}

var launchWindowsDaemon = func(args []string) error {
	cmd := exec.Command(args[0], args[1:]...)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW | windows.CREATE_NEW_PROCESS_GROUP}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}
