//go:build windows

package service

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"golang.org/x/sys/windows/registry"
)

// The fixture replaces all registry, process discovery and launch operations.
// Like commandRunner, these hooks are package state. Tests use them serially.
type windowsFixture struct {
	exe, processes  string
	values          map[string]string
	types           map[string]uint32
	started         [][]string
	writes, queries int

	openErr, listErr, readErr error
	writeErr, deleteErr       error
	queryErr, launchErr       error
}

func fakeWindows(t *testing.T) *windowsFixture {
	t.Helper()
	f := &windowsFixture{
		exe: `C:\Program Files\Lantern\lantern.exe`, processes: `[]`,
		values: make(map[string]string), types: make(map[string]uint32),
	}
	oldOpen, oldExe, oldRun, oldStart := openRunKey, windowsExecutable, commandRunner, launchWindowsDaemon
	t.Cleanup(func() {
		openRunKey, windowsExecutable, commandRunner, launchWindowsDaemon = oldOpen, oldExe, oldRun, oldStart
	})
	openRunKey = func(_ uint32, _ bool) (startupKey, error) { return f, f.openErr }
	windowsExecutable = func() (string, error) { return f.exe, nil }
	commandRunner = func(_ context.Context, name string, args ...string) ([]byte, error) {
		if name != "powershell.exe" || !slices.Equal(args, []string{"-NoProfile", "-NonInteractive", "-Command", daemonQuery}) {
			t.Fatalf("unexpected command %q %q", name, args)
		}
		f.queries++
		return []byte(f.processes), f.queryErr
	}
	launchWindowsDaemon = func(args []string) error {
		f.started = append(f.started, args)
		return f.launchErr
	}
	return f
}

func (f *windowsFixture) Close() error { return nil }

func (f *windowsFixture) ReadValueNames(int) ([]string, error) {
	var names []string
	for name := range f.values {
		names = append(names, name)
	}
	return names, f.listErr
}

func (f *windowsFixture) GetStringValue(name string) (string, uint32, error) {
	if f.readErr != nil {
		return "", 0, f.readErr
	}
	for key, value := range f.values {
		if strings.EqualFold(key, name) {
			if typ, ok := f.types[key]; ok {
				if typ != registry.SZ && typ != registry.EXPAND_SZ {
					return "", typ, registry.ErrUnexpectedType
				}
				return value, typ, nil
			}
			return value, registry.SZ, nil
		}
	}
	return "", 0, registry.ErrNotExist
}

func (f *windowsFixture) SetStringValue(name, value string) error {
	if f.writeErr != nil {
		return f.writeErr
	}
	f.writes++
	for key := range f.values {
		if strings.EqualFold(key, name) {
			name = key
		}
	}
	f.values[name] = value
	return nil
}

func (f *windowsFixture) DeleteValue(name string) error {
	if f.deleteErr != nil {
		return f.deleteErr
	}
	for key := range f.values {
		if strings.EqualFold(key, name) {
			delete(f.values, key)
			return nil
		}
	}
	return registry.ErrNotExist
}

func TestInspectWindowsDaemon(t *testing.T) {
	for _, tt := range []struct {
		name, processes string
		running, failed bool
	}{
		{"status alone", `["lantern.exe service status"]`, false, false},
		{"daemon argument", `["lantern.exe help daemon","lantern.exe daemonize"]`, false, false},
		{"quoted daemon alongside status", `["lantern.exe service status","\"c:\\PROGRAM FILES\\Lantern\\.\\Lantern.EXE\" daemon"]`, true, false},
		{"different arguments", `["\"C:\\Program Files\\Lantern\\lantern.exe\" daemon --config=dev"]`, false, false},
		{"different binary", `["C:\\dev\\lantern.exe daemon"]`, false, false},
		{"relative executable", `["lantern.exe daemon"]`, false, false},
		{"empty", `[]`, false, false},
		{"query failed", "", false, true},
		{"invalid JSON", `[`, false, true},
		{"missing result", `null`, false, true},
		{"unreadable command", `[null]`, false, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := fakeWindows(t)
			f.values[runValue] = windowsRunValue(f.exe, nil)
			f.processes = tt.processes
			if tt.processes == "" {
				f.queryErr = errors.New("query failed")
			}
			st, err := Inspect(t.Context())
			if (err != nil) != tt.failed || !st.Installed || st.Running != tt.running {
				t.Fatalf("Inspect = %+v, %v", st, err)
			}
			if !tt.failed && !tt.running && st.Fix != "lantern daemon" {
				t.Errorf("Fix = %q", st.Fix)
			}
		})
	}
}

func TestWindowsStartupLifecycle(t *testing.T) {
	f := fakeWindows(t)
	ctx := t.Context()
	f.values["Other"] = `"C:\Lantern Tools\not-lantern.exe" daemon`
	f.values["Help"] = `lantern.exe help daemon`
	f.values["Metadata"] = `lantern.exe daemon`
	f.types["Metadata"] = registry.BINARY
	st, err := Inspect(ctx)
	if err != nil || !st.Supported || st.Platform != "windows-startup" || st.Installed || st.Running || st.Fix != "lantern service install" || f.queries != 0 {
		t.Fatalf("initial Inspect = %+v, %v, queries = %d", st, err, f.queries)
	}
	opts := Options{DaemonArgs: []string{
		"--allow-writes", `--writable-dirs=C:\Zoë & 李\In box\`, `--config=C:\100%\two  spaces.json`, `a\"b`, "",
	}}
	for range 2 {
		st, err = Install(ctx, opts)
		if err != nil || !st.Installed || st.Running || st.UnitPath != runKey+`\Lantern` || !strings.Contains(st.Detail, "next sign-in") {
			t.Fatalf("Install = %+v, %v", st, err)
		}
	}
	if len(f.started) != 0 || f.writes != 1 || len(f.values) != 4 {
		t.Fatalf("reinstall launched %q, writes = %d, values = %v", f.started, f.writes, f.values)
	}

	// Setup may be invoked from a different copy. It must run the exact
	// registered command, including its arguments and executable path.
	want := append([]string{f.exe, "daemon"}, opts.DaemonArgs...)
	f.exe = `C:\Upgrade\Lantern.EXE`
	if err := Start(ctx); err != nil || len(f.started) != 1 || !slices.Equal(f.started[0], want) {
		t.Fatalf("Start = %q, %v, want %q", f.started, err, want)
	}
	f.processes = `["\"C:\\Program Files\\Lantern\\lantern.exe\" daemon"]`
	st, err = Install(ctx, Options{DaemonArgs: []string{"--config=prod"}})
	if err != nil || !st.Installed || st.Running || f.writes != 2 || f.values[runValue] != `C:\Upgrade\Lantern.EXE daemon --config=prod` {
		t.Fatalf("upgrade = %+v, %v, values = %v", st, err, f.values)
	}
	if _, err := Install(ctx, Options{}); err != nil || f.values[runValue] != `C:\Upgrade\Lantern.EXE daemon` {
		t.Fatalf("clear options = %v, values = %v", err, f.values)
	}
	f.processes = `["C:\\Upgrade\\lantern.exe daemon"]`
	for _, wantRemoved := range []bool{true, false} {
		removed, err := Uninstall(ctx)
		if err != nil || removed != wantRemoved || len(f.values) != 3 || f.values[runValue] != "" || len(f.started) != 1 {
			t.Fatalf("Uninstall = %v, %v, values = %v, starts = %q", removed, err, f.values, f.started)
		}
	}
}

func TestWindowsStartMatchesInstalledCommand(t *testing.T) {
	f := fakeWindows(t)
	f.values[runValue] = windowsRunValue(f.exe, []string{`--config=C:\My Files\prod.json`})
	f.processes = `["\"C:\\Program Files\\Lantern\\lantern.exe\" daemon --config=dev","C:\\dev\\lantern.exe daemon \"--config=C:\\My Files\\prod.json\""]`
	if err := Start(t.Context()); err != nil || len(f.started) != 1 {
		t.Fatalf("unrelated profiles prevented start: %q, %v", f.started, err)
	}
	f.processes = `["\"c:\\Program Files\\Lantern\\.\\LANTERN.EXE\" daemon --config=\"C:\\My Files\\prod.json\""]`
	if st, err := Inspect(t.Context()); err != nil || !st.Running || st.Fix != "" {
		t.Fatalf("Inspect = %+v, %v", st, err)
	}
	if err := Start(t.Context()); err != nil || len(f.started) != 1 {
		t.Fatalf("duplicate start = %q, %v", f.started, err)
	}
}

func TestWindowsConflictingStartupValues(t *testing.T) {
	f := fakeWindows(t)
	t.Setenv("LANTERN_TEST_EXE", f.exe)
	f.values["LANTERN"] = `C:\Old\lantern.exe daemon`
	f.values["Old Lantern's startup"] = `"C:\Old Build\Lantern.EXE" daemon --config=x`
	f.values["Expanded Name"] = `"%LANTERN_TEST_EXE%" daemon`
	f.types["Expanded Name"] = registry.EXPAND_SZ
	_, err := Install(t.Context(), Options{})
	if err == nil || !strings.Contains(err.Error(), `/v 'Old Lantern''s startup' /f`) || !strings.Contains(err.Error(), `\Expanded Name`) || f.writes != 0 {
		t.Fatalf("conflict = %v, writes = %d", err, f.writes)
	}
	delete(f.values, "Old Lantern's startup")
	delete(f.values, "Expanded Name")
	if st, err := Install(t.Context(), Options{}); err != nil || !st.Installed || len(f.values) != 1 || f.values["LANTERN"] != windowsRunValue(f.exe, nil) {
		t.Fatalf("case-insensitive reinstall = %+v, %v, values = %v", st, err, f.values)
	}
}

func TestWindowsRefusesUnrelatedStartupEntry(t *testing.T) {
	for _, tt := range []struct {
		name, value string
		typ         uint32
	}{
		{"empty", "", registry.SZ},
		{"relative", `.\lantern.exe daemon`, registry.SZ},
		{"other executable", `C:\Tools\other.exe daemon`, registry.SZ},
		{"other command", `C:\lantern.exe help daemon`, registry.SZ},
		{"wrong type", `C:\lantern.exe daemon`, registry.EXPAND_SZ},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := fakeWindows(t)
			f.values[runValue], f.types[runValue] = tt.value, tt.typ
			if st, err := Inspect(t.Context()); err == nil || st.Installed {
				t.Fatalf("Inspect = %+v, %v", st, err)
			}
			if err := Start(t.Context()); err == nil || len(f.started) != 0 {
				t.Fatalf("Start = %q, %v", f.started, err)
			}
			if _, err := Install(t.Context(), Options{}); err == nil || f.writes != 0 {
				t.Fatalf("Install = %v, writes = %d", err, f.writes)
			}
			if removed, err := Uninstall(t.Context()); err == nil || removed || len(f.values) != 1 {
				t.Fatalf("Uninstall = %v, %v", removed, err)
			}
		})
	}
}

func TestWindowsStartupFailures(t *testing.T) {
	f := fakeWindows(t)
	ctx := t.Context()
	f.openErr = registry.ErrNotExist
	if st, err := Inspect(ctx); err != nil || st.Installed {
		t.Fatalf("missing key: %+v, %v", st, err)
	}
	if removed, err := Uninstall(ctx); err != nil || removed {
		t.Fatalf("missing key: %v, %v", removed, err)
	}
	if err := Start(ctx); err == nil {
		t.Fatal("started without a registration")
	}
	denied := errors.New("access denied")
	for _, fail := range []*error{&f.openErr, &f.readErr} {
		*fail = denied
		if _, err := Inspect(ctx); !errors.Is(err, denied) {
			t.Errorf("Inspect = %v", err)
		}
		if _, err := Uninstall(ctx); !errors.Is(err, denied) {
			t.Errorf("Uninstall = %v", err)
		}
		if err := Start(ctx); !errors.Is(err, denied) {
			t.Errorf("Start = %v", err)
		}
		*fail = nil
	}
	for _, fail := range []*error{&f.openErr, &f.readErr, &f.listErr, &f.writeErr} {
		*fail = denied
		if _, err := Install(ctx, Options{}); !errors.Is(err, denied) || f.writes != 0 {
			t.Errorf("Install = %v, writes = %d", err, f.writes)
		}
		*fail = nil
	}
	f.queryErr = denied
	if st, err := Install(ctx, Options{}); !errors.Is(err, denied) || !st.Installed || st.Running {
		t.Fatalf("process query after install = %+v, %v", st, err)
	}
	if err := Start(ctx); !errors.Is(err, denied) || len(f.started) != 0 {
		t.Fatalf("failed query started %q, %v", f.started, err)
	}
	f.queryErr, f.launchErr, f.deleteErr = nil, denied, denied
	if err := Start(ctx); !errors.Is(err, denied) || len(f.started) != 1 {
		t.Fatalf("failed launch = %q, %v", f.started, err)
	}
	if removed, err := Uninstall(ctx); !errors.Is(err, denied) || removed || len(f.values) != 1 {
		t.Fatalf("failed removal = %v, %v", removed, err)
	}
}

func TestWindowsUnsafeArgsAndCancellation(t *testing.T) {
	f := fakeWindows(t)
	opts := Options{DaemonArgs: []string{"--token=sentinel"}}
	if _, err := Install(t.Context(), opts); err == nil || strings.Contains(err.Error(), "sentinel") || f.writes != 0 {
		t.Fatalf("token install = %v, writes = %d", err, f.writes)
	}
	f.values[runValue] = windowsRunValue(f.exe, opts.DaemonArgs)
	if err := Start(t.Context()); err == nil || strings.Contains(err.Error(), "sentinel") || len(f.started) != 0 {
		t.Fatalf("unsafe Start = %v, starts = %d", err, len(f.started))
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Install(ctx, Options{}); !errors.Is(err, context.Canceled) || f.writes != 0 {
		t.Fatalf("cancelled Install = %v", err)
	}
	if err := Start(ctx); !errors.Is(err, context.Canceled) || len(f.started) != 0 {
		t.Fatalf("cancelled Start = %v", err)
	}
	if removed, err := Uninstall(ctx); !errors.Is(err, context.Canceled) || removed || len(f.values) != 1 {
		t.Fatalf("cancelled Uninstall = %v, %v", removed, err)
	}
}
