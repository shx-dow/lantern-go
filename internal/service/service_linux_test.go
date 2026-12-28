//go:build linux

package service

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func isolateSystemd(t *testing.T) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(t.TempDir(), "config [test]"))
	old := systemdUserDir
	systemdUserDir = t.TempDir()
	t.Cleanup(func() { systemdUserDir = old })
	fakeRunner(t, func(_ context.Context, name string, args ...string) ([]byte, error) {
		t.Fatalf("unexpected command: %s %v", name, args)
		return nil, nil
	})
}

// fakeRunner replaces the command runner for one test. Tests in this file do
// not run in parallel: the hook is package state.
func fakeRunner(t *testing.T, fn func(context.Context, string, ...string) ([]byte, error)) {
	t.Helper()
	old := commandRunner
	commandRunner = fn
	t.Cleanup(func() { commandRunner = old })
}

func writeUnit(t *testing.T) string {
	t.Helper()
	isolateSystemd(t)
	path := unitPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(systemdUnit("/usr/local/bin/lantern", nil)), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestInspectReportsInstalledAndRunning(t *testing.T) {
	path := writeUnit(t)
	fakeRunner(t, func(_ context.Context, name string, args ...string) ([]byte, error) {
		switch {
		case name == "systemctl" && containsArg(args, "is-active"):
			return []byte("active\n"), nil
		case name == "loginctl":
			return []byte("Linger=yes\n"), nil
		}
		return nil, errors.New("unexpected command: " + name + " " + strings.Join(args, " "))
	})

	st, err := Inspect(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !st.Supported || !st.Installed || !st.Running {
		t.Fatalf("status = %+v, want supported, installed, and running", st)
	}
	if st.UnitPath != path {
		t.Errorf("unit path = %q, want %q", st.UnitPath, path)
	}
	if st.Fix != "" {
		t.Errorf("a running service should have no fix, got %q", st.Fix)
	}
	if st.Linger == nil || !*st.Linger {
		t.Errorf("linger = %v, want true", st.Linger)
	}
}

func TestInspectReportsInstalledButStopped(t *testing.T) {
	writeUnit(t)
	fakeRunner(t, func(_ context.Context, name string, args ...string) ([]byte, error) {
		switch {
		case name == "systemctl" && containsArg(args, "is-active"):
			return []byte("inactive\n"), errors.New("exit status 3")
		case name == "loginctl":
			return []byte("Linger=no\n"), nil
		}
		return nil, errors.New("unexpected command: " + name)
	})

	st, err := Inspect(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !st.Installed || st.Running {
		t.Fatalf("status = %+v, want installed but not running", st)
	}
	if !strings.Contains(st.Fix, "systemctl --user start "+systemdUnitName) {
		t.Errorf("fix = %q, want the start command", st.Fix)
	}
	if st.Linger == nil || *st.Linger {
		t.Errorf("linger = %v, want false", st.Linger)
	}
	if !strings.Contains(st.Detail, "lingering is off") {
		t.Errorf("detail does not mention lingering: %q", st.Detail)
	}
}

func TestInspectReportsNotInstalledWithoutRunningCommands(t *testing.T) {
	isolateSystemd(t)
	fakeRunner(t, func(_ context.Context, name string, _ ...string) ([]byte, error) {
		t.Fatalf("Inspect ran %s for a unit that does not exist", name)
		return nil, nil
	})

	st, err := Inspect(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if st.Installed || st.Running {
		t.Fatalf("status = %+v, want not installed", st)
	}
	if st.Fix != "lantern service install" {
		t.Errorf("fix = %q, want the install command", st.Fix)
	}
}

func TestInstallWritesTheUnitAndEnablesIt(t *testing.T) {
	isolateSystemd(t)
	var calls [][]string
	fakeRunner(t, func(_ context.Context, name string, args ...string) ([]byte, error) {
		calls = append(calls, append([]string{name}, args...))
		switch {
		case name == "systemctl" && containsArg(args, "is-active"):
			return []byte("active\n"), nil
		case name == "loginctl":
			return []byte("Linger=yes\n"), nil
		}
		return nil, nil
	})

	st, err := Install(t.Context(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if !st.Installed || !st.Running {
		t.Fatalf("status after install = %+v, want installed and running", st)
	}
	body, err := os.ReadFile(unitPath())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), "ExecStart=") || !strings.Contains(string(body), " daemon") {
		t.Errorf("installed unit does not run the daemon:\n%s", body)
	}
	for _, want := range [][]string{
		{"systemctl", "--user", "daemon-reload"},
		{"systemctl", "--user", "enable", "--now", systemdUnitName},
	} {
		if !hasCall(calls, want) {
			t.Errorf("install did not run %v; calls: %v", want, calls)
		}
	}
}

// The unit is where an install flag lives. Without this, `lantern service
// install --allow-writes` would report success and the daemon would still be
// read-only, which is the one thing the flag exists to prevent.
func TestInstallWritesTheDaemonArgsIntoTheUnit(t *testing.T) {
	isolateSystemd(t)
	fakeRunner(t, func(_ context.Context, name string, args ...string) ([]byte, error) {
		switch {
		case name == "systemctl" && containsArg(args, "is-active"):
			return []byte("active\n"), nil
		case name == "loginctl":
			return []byte("Linger=yes\n"), nil
		}
		return nil, nil
	})

	args := []string{"--allow-writes", "--writable-dirs=/home/me/In box", "--p2p-port=41001"}
	st, err := Install(t.Context(), Options{DaemonArgs: args})
	if err != nil {
		t.Fatal(err)
	}
	if !st.Running {
		t.Fatalf("status after install = %+v, want running", st)
	}
	body, err := os.ReadFile(unitPath())
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`daemon "--allow-writes"`,
		`"--writable-dirs=/home/me/In box"`,
		`"--p2p-port=41001"`,
	} {
		if !strings.Contains(string(body), want) {
			t.Errorf("unit is missing %q:\n%s", want, body)
		}
	}
}

// Model the distinction between reloading the unit and replacing the running
// process. An ordinary start leaves an already active daemon alone.
func TestSystemdLifecycle(t *testing.T) {
	isolateSystemd(t)
	exe, err := executablePath()
	if err != nil {
		t.Fatal(err)
	}
	var loaded, running string
	var enabled, failRestart bool
	var jobs []string
	fakeRunner(t, func(_ context.Context, name string, args ...string) ([]byte, error) {
		if name == "loginctl" {
			return []byte("Linger=no"), nil
		}
		cmd := name + " " + strings.Join(args, " ")
		switch cmd {
		case "systemctl --user daemon-reload":
			body, err := os.ReadFile(unitPath())
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				t.Fatal(err)
			}
			loaded = string(body)
		case "systemctl --user enable lanternd.service":
			enabled = true
		case "systemctl --user enable --now lanternd.service":
			enabled = true
			jobs = append(jobs, "start")
			if running == "" {
				running = loaded
			}
		case "systemctl --user restart lanternd.service":
			jobs = append(jobs, "restart")
			if failRestart {
				return nil, errors.New("restart failed")
			}
			running = loaded
		case "systemctl --user is-active lanternd.service":
			if running == "" {
				return []byte("inactive"), errors.New("exit status 3")
			}
			return []byte("active"), nil
		case "systemctl --user disable --now lanternd.service":
			enabled, running = false, ""
		default:
			t.Fatalf("unexpected command: %s", cmd)
		}
		return nil, nil
	})
	install := func(job string, args ...string) {
		t.Helper()
		jobs = nil
		st, err := Install(t.Context(), Options{DaemonArgs: args})
		if err != nil || !st.Installed || !st.Running || !enabled {
			t.Fatalf("install %q: %+v, enabled=%v, err=%v", args, st, enabled, err)
		}
		if !slices.Equal(jobs, []string{job}) || running != systemdUnit(exe, args) {
			t.Fatalf("install %q: jobs=%v, want one %s with requested args, running:\n%s", args, jobs, job, running)
		}
	}
	install("start")
	install("start") // unchanged, no restart
	failRestart = true
	_, err = Install(t.Context(), Options{DaemonArgs: []string{"--allow-writes", "--writable-dirs=/home/me/In box"}})
	if err == nil || loaded != running || loaded != systemdUnit(exe, nil) {
		t.Fatalf("failed reinstall: err=%v, loaded=%q, running=%q", err, loaded, running)
	}
	failRestart = false
	install("restart", "--allow-writes", "--writable-dirs=/home/me/In box")
	install("restart", "--config=/home/me/lanternd.json") // remove write access
	// At the next sign-in the user manager starts enabled dependencies of
	// default.target with the saved arguments.
	body, err := os.ReadFile(unitPath())
	if err != nil {
		t.Fatal(err)
	}
	loaded = string(body)
	running = ""
	if enabled && strings.Contains(loaded, "WantedBy=default.target\n") {
		running = loaded
	}
	if st, err := Inspect(t.Context()); err != nil || !st.Running || !strings.Contains(running, "--config=") {
		t.Fatalf("after sign-in: %+v, %v, running=%q", st, err, running)
	}
	running, jobs = "", nil
	if err := Start(t.Context()); err != nil || running != loaded || !slices.Equal(jobs, []string{"start"}) {
		t.Fatalf("start: running=%q, jobs=%v, err=%v", running, jobs, err)
	}
	// An older installation points at the previous release's binary.
	loaded = systemdUnit("/opt/old/lantern", []string{"--config=/home/me/lanternd.json"})
	running = loaded
	if err := os.WriteFile(unitPath(), []byte(loaded), 0o644); err != nil {
		t.Fatal(err)
	}
	install("restart", "--config=/home/me/lanternd.json")
	if removed, err := Uninstall(t.Context()); err != nil || !removed || enabled || running != "" || loaded != "" {
		t.Fatalf("uninstall: removed=%v, enabled=%v, running=%q, loaded=%q, err=%v", removed, enabled, running, loaded, err)
	}
	if removed, err := Uninstall(t.Context()); err != nil || removed {
		t.Fatalf("second uninstall: removed=%v, err=%v", removed, err)
	}
}

// The unit file is world-readable, so a token in it would hand the loopback
// API to every local account. The refusal has to happen before the file is
// written.
func TestInstallRefusesToWriteTheBearerToken(t *testing.T) {
	isolateSystemd(t)
	fakeRunner(t, func(_ context.Context, name string, _ ...string) ([]byte, error) {
		t.Fatalf("install ran %s before validating its arguments", name)
		return nil, nil
	})

	_, err := Install(t.Context(), Options{DaemonArgs: []string{"--token=secret"}})
	if err == nil {
		t.Fatal("install accepted a bearer token")
	}
	if !strings.Contains(err.Error(), "token") {
		t.Errorf("error does not name the token: %v", err)
	}
	if _, statErr := os.Stat(unitPath()); !errors.Is(statErr, os.ErrNotExist) {
		t.Errorf("a refused install still wrote the unit: %v", statErr)
	}
}

// A hand-written unit from before this command existed is the state most
// existing users are in. Installing a second one leaves both enabled, so the
// next login starts two daemons and one loses.
func TestInstallRefusesASecondLanternRegistration(t *testing.T) {
	isolateSystemd(t)
	other := filepath.Join(filepath.Dir(unitPath()), "lantern.service")
	if err := os.MkdirAll(filepath.Dir(other), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(other, []byte(`[Unit]
Description=Lantern file-transfer daemon

[Service]
ExecStart="/home/me/Lantern Bin/lantern" daemon --p2p-port 41001

[Install]
WantedBy=default.target
`), 0o644); err != nil {
		t.Fatal(err)
	}
	fakeRunner(t, func(_ context.Context, name string, _ ...string) ([]byte, error) {
		t.Fatalf("install ran %s with a competing registration", name)
		return nil, nil
	})

	_, err := Install(t.Context(), Options{})
	if err == nil {
		t.Fatal("install accepted a second registration that runs lantern daemon")
	}
	for _, want := range []string{other, "systemctl --user disable --now lantern.service"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error is missing %q:\n%v", want, err)
		}
	}
	if _, statErr := os.Stat(unitPath()); !errors.Is(statErr, os.ErrNotExist) {
		t.Errorf("a refused install still wrote the unit: %v", statErr)
	}
}

// A unit that does not run lantern daemon is not a conflict, and neither is a
// unit whose command only mentions the word.
func TestOtherRegistrationsIgnoresUnrelatedUnits(t *testing.T) {
	isolateSystemd(t)
	dir := filepath.Dir(unitPath())
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"backup.service":         "[Service]\nExecStart=/usr/bin/restic backup /home\n",
		"lantern-docs.service":   "[Service]\nExecStart=/usr/bin/lantern-docs-watcher --once\n",
		"lantern-status.service": "[Service]\nExecStart=/usr/bin/lantern status\n",
		"lantern-help.service":   "[Service]\nExecStart=/usr/bin/lantern help daemon\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if regs := otherRegistrations(); len(regs) != 0 {
		t.Fatalf("otherRegistrations = %v, want none", regs)
	}
}

func TestSystemdDaemonCommands(t *testing.T) {
	for _, c := range []struct {
		line string
		want bool
	}{
		{` ExecStart = -:"/opt/Lantern Bin/lantern" daemon --allow-writes`, true},
		{`ExecStart=':/opt/a\"b/lantern' --json daemon`, true},
		{"ExecStart=/usr/bin/lantern \\\n   daemon", true},
		{`ExecStart=@/opt/lantern custom-name daemon`, true},
		{`ExecStart=lantern --data-dir /tmp/state daemon`, true},
		{`ExecStart=@/opt/lantern daemon status`, false},
		{`ExecStart=lantern --data-dir daemon status`, false},
		{`ExecStart=lantern send daemon`, false},
		{`ExecStartPre=lantern daemon`, false},
		{`# ExecStart=lantern daemon`, false},
	} {
		if got := runsLanternDaemon(c.line); got != c.want {
			t.Errorf("runsLanternDaemon(%q) = %v, want %v", c.line, got, c.want)
		}
	}
}

func TestInstallPreservesUnitWhenAnotherRegistrationExists(t *testing.T) {
	path := writeUnit(t)
	other := filepath.Join(systemdUserDir, "legacy.service")
	if err := os.WriteFile(other, []byte("[Service]\nExecStart = :/opt/lantern daemon\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := Install(t.Context(), Options{DaemonArgs: []string{"--allow-writes"}})
	if err == nil || !strings.Contains(err.Error(), other) {
		t.Fatalf("expected conflict with %s, got %v", other, err)
	}
	body, err := os.ReadFile(path)
	if err != nil || string(body) != systemdUnit("/usr/local/bin/lantern", nil) {
		t.Fatalf("existing unit changed after conflict: %q, %v", body, err)
	}
}

// enable --now returns before the daemon has proved it can stay up. When it
// exits at once, the journal is the only place that says why; without it the
// message is "not running", which sends the user to a start command that will
// fail the same way.
func TestInstallReportsWhyTheDaemonDidNotStart(t *testing.T) {
	isolateSystemd(t)
	fakeRunner(t, func(_ context.Context, name string, args ...string) ([]byte, error) {
		switch {
		case name == "systemctl" && containsArg(args, "is-active"):
			return []byte("inactive\n"), errors.New("exit status 3")
		case name == "systemctl":
			return nil, nil
		case name == "loginctl":
			return []byte("Linger=yes\n"), nil
		case name == "journalctl":
			return []byte("lanternd[123]: identity directory is locked by another daemon\n"), nil
		}
		return nil, errors.New("unexpected command: " + name)
	})

	st, err := Install(t.Context(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if st.Running {
		t.Fatal("status reports running for a daemon that exited")
	}
	if !strings.Contains(st.LogTail, "identity directory is locked") {
		t.Errorf("log tail = %q, want the daemon's own reason", st.LogTail)
	}
}

func TestUninstallStopsAndRemovesTheUnit(t *testing.T) {
	path := writeUnit(t)
	var calls [][]string
	fakeRunner(t, func(_ context.Context, name string, args ...string) ([]byte, error) {
		calls = append(calls, append([]string{name}, args...))
		return nil, nil
	})

	removed, err := Uninstall(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !removed {
		t.Fatal("uninstall reported nothing removed")
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unit still exists after uninstall: %v", err)
	}
	if !hasCall(calls, []string{"systemctl", "--user", "disable", "--now", systemdUnitName}) {
		t.Errorf("uninstall did not stop the unit; calls: %v", calls)
	}
	if !hasCall(calls, []string{"systemctl", "--user", "daemon-reload"}) {
		t.Errorf("uninstall did not reload the user manager; calls: %v", calls)
	}
}

func TestUninstallWithoutAUnitDoesNothing(t *testing.T) {
	isolateSystemd(t)
	fakeRunner(t, func(_ context.Context, name string, _ ...string) ([]byte, error) {
		t.Fatalf("Uninstall ran %s with no unit installed", name)
		return nil, nil
	})
	removed, err := Uninstall(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if removed {
		t.Fatal("uninstall reported a removal with no unit installed")
	}
}

func TestSystemdManagerFailures(t *testing.T) {
	const (
		reload  = "daemon-reload"
		enable  = "enable lanternd.service"
		disable = "disable --now lanternd.service"
	)
	for _, tc := range []struct {
		name  string
		calls []string
	}{
		{"reload", []string{reload}},
		{"enable", []string{reload, enable}},
		{"inspect", []string{"is-active lanternd.service"}},
		{"start", []string{"enable --now lanternd.service"}},
		{"disable", []string{disable}},
		{"reload after removal", []string{disable, reload}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := writeUnit(t)
			wantErr := errors.New("manager failed")
			var calls []string
			fakeRunner(t, func(_ context.Context, name string, args ...string) ([]byte, error) {
				if name != "systemctl" || len(args) < 2 || args[0] != "--user" {
					t.Fatalf("unexpected command: %s %v", name, args)
				}
				calls = append(calls, strings.Join(args[1:], " "))
				if len(calls) == len(tc.calls) {
					return []byte("access denied\n"), wantErr
				}
				return nil, nil
			})
			var err error
			var removed bool
			switch tc.name {
			case "inspect":
				_, err = Inspect(t.Context())
			case "start":
				err = Start(t.Context())
			case "disable", "reload after removal":
				removed, err = Uninstall(t.Context())
			default:
				_, err = Install(t.Context(), Options{DaemonArgs: []string{"--allow-writes"}})
			}
			want := tc.calls
			if tc.name == "enable" {
				want = append(want, reload) // load the restored definition
			}
			if !errors.Is(err, wantErr) || !strings.Contains(err.Error(), "access denied") || !slices.Equal(calls, want) {
				t.Fatalf("calls=%v, want %v, err=%v", calls, want, err)
			}
			body, err := os.ReadFile(path)
			if tc.name == "reload after removal" {
				if !removed || !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("removed=%v, read unit: %v", removed, err)
				}
			} else if removed || err != nil || string(body) != systemdUnit("/usr/local/bin/lantern", nil) {
				t.Fatalf("previous unit unavailable for retry: removed=%v body=%q err=%v", removed, body, err)
			}
		})
	}
}

func TestStartRequiresInstalledUnit(t *testing.T) {
	isolateSystemd(t)
	if err := Start(t.Context()); err == nil {
		t.Fatal("start accepted a missing registration")
	}
}

func containsArg(args []string, want string) bool {
	for _, a := range args {
		if a == want {
			return true
		}
	}
	return false
}

func hasCall(calls [][]string, want []string) bool {
	for _, call := range calls {
		if len(call) != len(want) {
			continue
		}
		same := true
		for i := range want {
			if call[i] != want[i] {
				same = false
				break
			}
		}
		if same {
			return true
		}
	}
	return false
}
