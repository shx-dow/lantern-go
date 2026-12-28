package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/shx-dow/lantern-go/internal/daemon"
	"github.com/shx-dow/lantern-go/internal/paths"
	"github.com/shx-dow/lantern-go/internal/service"
	"github.com/shx-dow/lantern-go/pkg/lanternclient"
)

type guidedFixture struct {
	t          *testing.T
	root       string
	home       string
	configPath string
	dataDir    string

	supported        bool
	platform         string
	installed        bool
	unitPath         string
	inspectErr       error
	startErr         error
	installErr       error
	uninstallErr     error
	uninstallRemoved bool

	inspectFn   func(context.Context) (service.Status, error)
	startFn     func(context.Context) error
	installFn   func(context.Context, service.Options) (service.Status, error)
	uninstallFn func(context.Context) (bool, error)
	probeFn     func(context.Context, string, string) (lanternclient.Status, error)

	inspectCalls    int
	startCalls      int
	installCalls    int
	uninstallCalls  int
	probeCalls      int
	lastInstall     service.Options
	lastProbeBase   string
	lastProbeBearer string
}

func newGuidedFixture(t *testing.T) *guidedFixture {
	t.Helper()
	root := t.TempDir()
	home := filepath.Join(root, "home")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "xdg-config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(root, "xdg-data"))
	t.Setenv("APPDATA", filepath.Join(root, "appdata"))
	t.Setenv("LOCALAPPDATA", filepath.Join(root, "localappdata"))

	configPath, err := filepath.Abs(daemon.DefaultConfigPath())
	if err != nil {
		t.Fatal(err)
	}
	dataDir := paths.Data()
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(daemon.TokenPath(dataDir), []byte("guided-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f := &guidedFixture{
		t:                t,
		root:             root,
		home:             home,
		configPath:       configPath,
		dataDir:          dataDir,
		supported:        true,
		platform:         "systemd",
		unitPath:         filepath.Join(root, "lantern.service"),
		uninstallRemoved: true,
	}

	oldInspect, oldStart, oldInstall, oldUninstall, oldProbe := setupServiceInspect, setupServiceStart, setupServiceInstall, setupServiceUninstall, setupStatusProbe
	oldStdin, oldStdout := setupStdinIsTerminal, setupStdoutIsTerminal
	t.Cleanup(func() {
		setupServiceInspect, setupServiceStart, setupServiceInstall, setupServiceUninstall, setupStatusProbe = oldInspect, oldStart, oldInstall, oldUninstall, oldProbe
		setupStdinIsTerminal, setupStdoutIsTerminal = oldStdin, oldStdout
	})

	setupServiceInspect = func(ctx context.Context) (service.Status, error) {
		f.inspectCalls++
		if f.inspectFn != nil {
			return f.inspectFn(ctx)
		}
		if f.inspectErr != nil {
			return service.Status{}, f.inspectErr
		}
		return service.Status{
			Supported: f.supported,
			Platform:  f.platform,
			Installed: f.installed,
			UnitPath:  f.unitPath,
		}, nil
	}
	setupServiceStart = func(ctx context.Context) error {
		f.startCalls++
		if f.startFn != nil {
			return f.startFn(ctx)
		}
		return f.startErr
	}
	setupServiceInstall = func(ctx context.Context, opts service.Options) (service.Status, error) {
		f.installCalls++
		f.lastInstall = opts
		if f.installFn != nil {
			return f.installFn(ctx, opts)
		}
		if f.installErr != nil {
			return service.Status{}, f.installErr
		}
		f.installed = true
		return service.Status{Supported: true, Platform: f.platform, Installed: true, UnitPath: f.unitPath}, nil
	}
	setupServiceUninstall = func(ctx context.Context) (bool, error) {
		f.uninstallCalls++
		if f.uninstallFn != nil {
			return f.uninstallFn(ctx)
		}
		if f.uninstallErr != nil {
			return false, f.uninstallErr
		}
		if f.uninstallRemoved {
			f.installed = false
		}
		return f.uninstallRemoved, nil
	}
	setupStatusProbe = func(ctx context.Context, base, bearer string) (lanternclient.Status, error) {
		f.probeCalls++
		f.lastProbeBase = base
		f.lastProbeBearer = bearer
		if f.probeFn != nil {
			return f.probeFn(ctx, base, bearer)
		}
		return lanternclient.Status{}, syscall.ECONNREFUSED
	}
	return f
}

func (f *guidedFixture) writeConfigRaw(data string) {
	f.t.Helper()
	if err := os.MkdirAll(filepath.Dir(f.configPath), 0o700); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(f.configPath, []byte(data), 0o600); err != nil {
		f.t.Fatal(err)
	}
}

func (f *guidedFixture) writeConfig(cfg daemon.ConfigFile) {
	f.t.Helper()
	if err := daemon.WriteConfigFile(f.configPath, cfg); err != nil {
		f.t.Fatal(err)
	}
}

func (f *guidedFixture) readConfigBytes() []byte {
	f.t.Helper()
	data, err := os.ReadFile(f.configPath)
	if err != nil {
		f.t.Fatal(err)
	}
	return data
}

func (f *guidedFixture) run(input string) (string, error) {
	f.t.Helper()
	var out bytes.Buffer
	err := runGuidedSetup(context.Background(), strings.NewReader(input), &out)
	return out.String(), err
}

func (f *guidedFixture) runOK(input string) string {
	f.t.Helper()
	out, err := f.run(input)
	if err != nil {
		f.t.Fatalf("guided setup: %v\n%s", err, out)
	}
	return out
}

func requireContains(t *testing.T, text string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(text, want) {
			t.Errorf("output missing %q:\n%s", want, text)
		}
	}
}

func requireNotContains(t *testing.T, text string, unwanted ...string) {
	t.Helper()
	for _, bad := range unwanted {
		if strings.Contains(text, bad) {
			t.Errorf("output unexpectedly contains %q:\n%s", bad, text)
		}
	}
}

func (f *guidedFixture) requireConfigBytes(want []byte) {
	f.t.Helper()
	if got := f.readConfigBytes(); !bytes.Equal(got, want) {
		f.t.Errorf("config = %q, want %q", got, want)
	}
}

func (f *guidedFixture) requireNoServiceCalls() {
	f.t.Helper()
	if f.startCalls != 0 || f.installCalls != 0 || f.uninstallCalls != 0 {
		f.t.Errorf("unexpected service calls: start=%d install=%d uninstall=%d", f.startCalls, f.installCalls, f.uninstallCalls)
	}
}

func (f *guidedFixture) status(name string, dirs []string) lanternclient.Status {
	return lanternclient.Status{
		PeerID:     "active-peer",
		DeviceName: name,
		SharedDirs: dirs,
		StateDir:   f.dataDir,
		HTTPAddr:   daemon.DefaultAddr,
	}
}

func (f *guidedFixture) requireMissing(path string) {
	f.t.Helper()
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		f.t.Fatalf("%s exists after an unconfirmed edit (stat err = %v)", path, err)
	}
}

func (f *guidedFixture) requireDirectory(path string) {
	f.t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		f.t.Fatalf("%s was not created: %v", path, err)
	}
	if !info.IsDir() {
		f.t.Fatalf("%s is not a directory", path)
	}
}

func (f *guidedFixture) requireNoTempFiles() {
	f.t.Helper()
	entries, err := os.ReadDir(filepath.Dir(f.configPath))
	if err != nil {
		f.t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".lantern-private-") {
			f.t.Fatalf("temporary config file left behind: %s", entry.Name())
		}
	}
}

func waitForOutput(t *testing.T, out *lockedWriter, want string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(out.String(), want) {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %q in output:\n%s", want, out.String())
}

func waitForResult(t *testing.T, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(3 * time.Second):
		t.Fatal("guided setup did not return")
		return nil
	}
}

type guidedRun struct {
	out  lockedWriter
	pr   *io.PipeReader
	pw   *io.PipeWriter
	done chan error
}

func startGuidedRun(t *testing.T, ctx context.Context) *guidedRun {
	t.Helper()
	pr, pw := io.Pipe()
	g := &guidedRun{pr: pr, pw: pw, done: make(chan error, 1)}
	go func() { g.done <- runGuidedSetup(ctx, pr, &g.out) }()
	t.Cleanup(func() {
		_ = pw.Close()
		_ = pr.Close()
	})
	return g
}

func (g *guidedRun) send(t *testing.T, input string) {
	t.Helper()
	if _, err := io.WriteString(g.pw, input); err != nil {
		t.Fatal(err)
	}
}

func (g *guidedRun) output() string { return g.out.String() }

func withTerminalSeams(t *testing.T, stdin, stdout bool) {
	t.Helper()
	oldStdin, oldStdout := setupStdinIsTerminal, setupStdoutIsTerminal
	t.Cleanup(func() {
		setupStdinIsTerminal, setupStdoutIsTerminal = oldStdin, oldStdout
	})
	setupStdinIsTerminal = func(*os.File) bool { return stdin }
	setupStdoutIsTerminal = func(*os.File) bool { return stdout }
}

func tempInputFile(t *testing.T, content string) *os.File {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), "stdin-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	if _, err := io.WriteString(f, content); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	return f
}

func tempOutputFile(t *testing.T) *os.File {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), "stdout-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

func TestGuidedFirstRunShowsNormalizedPathsBeforeCreatingAnything(t *testing.T) {
	f := newGuidedFixture(t)
	notes := filepath.Join(f.home, "Notes")
	other := filepath.Join(f.root, "Shared Folder")
	out := f.runOK("\n~/Notes, " + other + ", ~/Notes\ny\nn\n")
	requireContains(t, out,
		"Device name ["+defaultDeviceName()+"]: ",
		"Folders to share:\n  "+notes+"\n  "+other+"\n",
		"Paired devices with read access can read files in these folders and their subfolders.",
		"If writes are already enabled, these folders may also accept writes.",
		"Setup cancelled.",
	)
	for _, path := range []string{f.configPath, notes, other} {
		f.requireMissing(path)
	}
	if f.inspectCalls != 0 || f.probeCalls != 0 {
		t.Fatalf("cancelled first run touched the daemon or service: %+v", f)
	}
	f.requireNoServiceCalls()
}

func TestGuidedFirstRunSavesAndStartsTheDaemon(t *testing.T) {
	f := newGuidedFixture(t)
	notes := filepath.Join(f.home, "Notes")
	other := filepath.Join(f.root, "Shared Folder")
	hostname := defaultDeviceName()
	daemonUp := false
	f.probeFn = func(context.Context, string, string) (lanternclient.Status, error) {
		if !daemonUp {
			return lanternclient.Status{}, syscall.ECONNREFUSED
		}
		return f.status(hostname, []string{notes, other}), nil
	}
	f.installFn = func(context.Context, service.Options) (service.Status, error) {
		daemonUp = true
		return service.Status{Supported: true, Platform: "systemd", Installed: true, UnitPath: f.unitPath}, nil
	}

	out := f.runOK("\n~/Notes, " + other + ", ~/Notes\ny\n\n")
	cfg := loadSetupConfig(t, f.configPath)
	if cfg.DeviceName != hostname || !slices.Equal(cfg.SharedDirs, []string{notes, other}) {
		t.Errorf("config = %+v, want name %q and dirs [%s %s]", cfg, hostname, notes, other)
	}
	f.requireDirectory(notes)
	f.requireDirectory(other)
	if f.installCalls != 1 || f.startCalls != 0 || f.uninstallCalls != 0 {
		t.Errorf("service calls: install=%d start=%d uninstall=%d, want 1/0/0", f.installCalls, f.startCalls, f.uninstallCalls)
	}
	if want := []string{"--config=" + f.configPath}; !slices.Equal(f.lastInstall.DaemonArgs, want) {
		t.Errorf("install DaemonArgs = %v, want %v", f.lastInstall.DaemonArgs, want)
	}
	if f.probeCalls < 2 || f.lastProbeBearer != "guided-token" || f.lastProbeBase != "http://"+daemon.DefaultAddr {
		t.Errorf("probe calls=%d bearer=%q base=%q", f.probeCalls, f.lastProbeBearer, f.lastProbeBase)
	}
	requireContains(t, out,
		"Folders to share:\n  "+notes+"\n  "+other+"\n",
		"Setup registers Lantern to start at sign-in if it needs to install the service.",
		"Save settings and start Lantern? [Y/n] ",
		"Saved settings to "+f.configPath+".",
		"Lantern is ready.",
		"Active device name: "+hostname,
		"Active shared folders: "+notes+", "+other,
		"Run lantern pair to connect another device.",
	)
	if strings.Index(out, "Setup registers Lantern to start at sign-in") > strings.Index(out, "Save settings and start Lantern?") {
		t.Errorf("startup notice came after final confirmation:\n%s", out)
	}
	if strings.Index(out, "Saved settings to ") > strings.Index(out, "Lantern is ready.") {
		t.Errorf("saved confirmation came after readiness:\n%s", out)
	}
}

func TestGuidedFirstRunDecliningFoldersSharesNone(t *testing.T) {
	f := newGuidedFixture(t)
	secret := filepath.Join(f.home, "Secret")
	hostname := defaultDeviceName()
	f.probeFn = func(context.Context, string, string) (lanternclient.Status, error) {
		return f.status(hostname, []string{}), nil
	}
	out := f.runOK("\n~/Secret\nn\n\n")
	cfg := loadSetupConfig(t, f.configPath)
	if cfg.DeviceName != hostname || len(cfg.SharedDirs) != 0 {
		t.Errorf("config = %+v, want name %q and no shared dirs", cfg, hostname)
	}
	f.requireMissing(secret)
	if f.installCalls != 0 || f.startCalls != 0 {
		t.Errorf("running daemon was installed or started: install=%d start=%d", f.installCalls, f.startCalls)
	}
	requireContains(t, out,
		"Folders to share:\n  "+secret+"\n",
		"Share these folders? [y/N] ",
		"Saved settings to "+f.configPath+".",
		"Active shared folders: none",
	)
}

func TestGuidedFirstRunRepromptsInvalidAnswers(t *testing.T) {
	f := newGuidedFixture(t)
	docs := filepath.Join(f.home, "Docs")
	out := f.runOK("bad\tname\ndesk\nbad\tfolder\n,\n~/Docs\nmaybe\ny\nhuh\nn\n")
	requireContains(t, out,
		"Enter a device name without control characters.",
		"Enter folder paths without control characters.",
		"Enter a folder path between commas.",
		"Please answer yes or no.",
		"Folders to share:\n  "+docs+"\n",
		"Setup cancelled.",
	)
	if strings.Count(out, "Enter a folder path between commas.") != 1 || strings.Count(out, "Please answer yes or no.") != 2 {
		t.Errorf("validation messages repeated incorrectly:\n%s", out)
	}
	f.requireMissing(f.configPath)
	f.requireMissing(docs)
}

func TestGuidedFirstRunRejectsCommaInNormalizedFolder(t *testing.T) {
	f := newGuidedFixture(t)
	commaHome := filepath.Join(f.root, "home,comma")
	if err := os.MkdirAll(commaHome, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", commaHome)
	t.Setenv("USERPROFILE", commaHome)
	out, err := f.run("\n~/Docs\n")
	if err == nil || err.Error() != "choose a folder whose full path contains no commas" {
		t.Fatalf("err = %v, want comma path rejection; output:\n%s", err, out)
	}
	f.requireMissing(f.configPath)
	f.requireMissing(filepath.Join(commaHome, "Docs"))
	if f.inspectCalls != 0 || f.probeCalls != 0 {
		t.Errorf("rejected comma path touched the service or daemon: %+v", f)
	}
	f.requireNoServiceCalls()
}

func TestGuidedFirstRunEOFIsNotConfirmation(t *testing.T) {
	for _, tc := range []struct{ name, input string }{
		{"empty", ""},
		{"partial name", "desk"},
		{"after name", "desk\n"},
		{"partial final answer", "desk\n~/Docs\ny\ny"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newGuidedFixture(t)
			out, err := f.run(tc.input)
			if !errors.Is(err, errSetupInputEnded) || err.Error() != "setup input ended before confirmation" {
				t.Fatalf("err = %v, want errSetupInputEnded; output:\n%s", err, out)
			}
			requireNotContains(t, out, "Setup cancelled.")
			f.requireMissing(f.configPath)
			f.requireMissing(filepath.Join(f.home, "Docs"))
			if f.installCalls != 0 || f.startCalls != 0 {
				t.Errorf("EOF touched the service: install=%d start=%d", f.installCalls, f.startCalls)
			}
		})
	}
}

func TestGuidedSetupCancellationDuringPromptAppliesNothing(t *testing.T) {
	t.Run("first run", func(t *testing.T) {
		f := newGuidedFixture(t)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		g := startGuidedRun(t, ctx)
		waitForOutput(t, &g.out, "Device name [")
		cancel()
		if err := waitForResult(t, g.done); !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
		requireContains(t, g.output(), "Setup cancelled.")
		f.requireMissing(f.configPath)
		f.requireNoServiceCalls()
	})

	t.Run("repeat pending folder choice", func(t *testing.T) {
		f := newGuidedFixture(t)
		original := []byte(`{"device_name":"desk","shared_dirs":["/old"]}` + "\n")
		f.writeConfigRaw(string(original))
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		g := startGuidedRun(t, ctx)
		newDir := filepath.Join(f.root, "new-share")
		g.send(t, "2\n"+newDir+"\n")
		waitForOutput(t, &g.out, "Share these folders? [y/N] ")
		cancel()
		if err := waitForResult(t, g.done); !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
		requireContains(t, g.output(), "Setup cancelled.")
		f.requireConfigBytes(original)
		f.requireMissing(newDir)
		f.requireNoServiceCalls()
	})
}

func TestGuidedSetupDetectsConcurrentConfigChanges(t *testing.T) {
	t.Run("first run", func(t *testing.T) {
		f := newGuidedFixture(t)
		g := startGuidedRun(t, context.Background())
		g.send(t, "desk\n~/Docs\ny\n")
		waitForOutput(t, &g.out, "Save settings and start Lantern? [Y/n] ")
		concurrent := []byte(`{"device_name":"written-by-someone-else"}` + "\n")
		if err := os.MkdirAll(filepath.Dir(f.configPath), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f.configPath, concurrent, 0o600); err != nil {
			t.Fatal(err)
		}
		g.send(t, "y\n")
		if err := waitForResult(t, g.done); !errors.Is(err, errGuidedSettingsChanged) {
			t.Fatalf("err = %v, want errGuidedSettingsChanged", err)
		}
		f.requireConfigBytes(concurrent)
		f.requireMissing(filepath.Join(f.home, "Docs"))
		requireNotContains(t, g.output(), "Saved settings", "Lantern is ready.")
		if f.installCalls != 0 || f.startCalls != 0 {
			t.Errorf("concurrent change touched service: install=%d start=%d", f.installCalls, f.startCalls)
		}
	})

	t.Run("repeat edit", func(t *testing.T) {
		f := newGuidedFixture(t)
		f.writeConfigRaw(`{"device_name":"desk","custom_future":{"keep":true}}` + "\n")
		g := startGuidedRun(t, context.Background())
		g.send(t, "1\nnew-name\n")
		waitForOutput(t, &g.out, "Save this device name? [y/N] ")
		concurrent := []byte(`{"device_name":"external","custom_future":2}` + "\n")
		if err := os.WriteFile(f.configPath, concurrent, 0o600); err != nil {
			t.Fatal(err)
		}
		g.send(t, "y\n")
		if err := waitForResult(t, g.done); !errors.Is(err, errGuidedSettingsChanged) {
			t.Fatalf("err = %v, want errGuidedSettingsChanged", err)
		}
		f.requireConfigBytes(concurrent)
		requireNotContains(t, g.output(), "Saved settings to ", "Restart the daemon to apply")
		f.requireNoServiceCalls()
	})
}

func TestGuidedRepeatSummaryAndEnterMakesNoChanges(t *testing.T) {
	raw := "{\n  \"device_name\": \"desk\",\n  \"shared_dirs\": [\"/one\", \"/two\"],\n  \"custom_future\": {\"keep\": [1, 2, 3]},\n  \"p2p_port\": 41001\n}\n"
	cases := []struct {
		name        string
		raw         string
		configure   func(*guidedFixture)
		wantName    string
		wantFolders string
		wantStartup string
	}{
		{name: "registered", configure: func(f *guidedFixture) { f.installed = true }, wantName: "desk", wantFolders: "/one, /two", wantStartup: "registered"},
		{name: "not registered", wantName: "desk", wantFolders: "/one, /two", wantStartup: "not registered"},
		{name: "inspect error", configure: func(f *guidedFixture) { f.inspectErr = errors.New("service manager unavailable") }, wantName: "desk", wantFolders: "/one, /two", wantStartup: "unknown"},
		{name: "unsupported", configure: func(f *guidedFixture) { f.supported = false }, wantName: "desk", wantFolders: "/one, /two", wantStartup: "unsupported"},
		{name: "empty config defaults", raw: "{}\n", wantName: defaultDeviceName(), wantFolders: "none", wantStartup: "not registered"},
		{name: "uppercase key spellings", raw: `{"Device_Name":"desk","Shared_Dirs":["/one","/two"]}` + "\n", wantName: "desk", wantFolders: "/one, /two", wantStartup: "not registered"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newGuidedFixture(t)
			if tc.raw == "" {
				tc.raw = raw
			}
			f.writeConfigRaw(tc.raw)
			before := f.readConfigBytes()
			if tc.configure != nil {
				tc.configure(f)
			}
			out := f.runOK("\n")
			requireContains(t, out,
				"Saved settings: "+f.configPath,
				"Device name: "+tc.wantName,
				"Shared folders: "+tc.wantFolders,
				"Start at sign-in: "+tc.wantStartup,
				"Choose an action:\n  1  Change device name\n  2  Change shared folders\n  3  Change startup at sign-in\n  4  Start Lantern and check readiness",
				"Press Enter to finish without changes, or enter a number: ",
				"No changes made.",
			)
			requireNotContainsNoEditGuidance(t, out)
			f.requireConfigBytes(before)
			f.requireNoServiceCalls()
			if f.probeCalls != 0 {
				t.Errorf("Enter checked the daemon %d times, want 0", f.probeCalls)
			}
		})
	}
}

func TestGuidedRepeatChangesNameAndPreservesUnknownConfig(t *testing.T) {
	f := newGuidedFixture(t)
	f.writeConfigRaw("{\n  \"device_name\": \"desk\",\n  \"shared_dirs\": [\"/one\"],\n  \"custom_future\": {\"keep\": [1, 2, 3]},\n  \"p2p_port\": 41001\n}\n")
	out := f.runOK("9\n1\nnew name\ny\n")
	requireContains(t, out,
		"Choose 1, 2, 3 or 4, or press Enter to finish.",
		"Device name [desk]: ",
		"Save this device name? [y/N] ",
		"Saved settings to "+f.configPath+".",
		"Restart the daemon to apply saved settings. Service flags can override them.",
		"Check lantern service status to identify how Lantern starts.",
		"For a foreground daemon, press Ctrl+C in its terminal and rerun the same command.",
		"For a custom service, restart it with its service manager.",
		"Run lantern status to check the active name and lantern ls to check shared folders.",
	)
	requireNotContains(t, out, "No changes made.", "Removed folders may still be shared until the daemon restarts.")
	if f.inspectCalls != 1 || f.probeCalls != 0 {
		t.Errorf("name edit inspect=%d probe=%d, want 1/0", f.inspectCalls, f.probeCalls)
	}
	cfg := loadSetupConfig(t, f.configPath)
	if cfg.DeviceName != "new name" || cfg.P2PPort != 41001 || !slices.Equal(cfg.SharedDirs, []string{"/one"}) {
		t.Errorf("config = %+v, want new name, preserved p2p_port and shared_dirs", cfg)
	}
	var custom any
	if err := json.Unmarshal(decodeConfigDoc(t, f.readConfigBytes())["custom_future"], &custom); err != nil {
		t.Fatal(err)
	}
	if want := map[string]any{"keep": []any{float64(1), float64(2), float64(3)}}; !reflect.DeepEqual(custom, want) {
		t.Errorf("custom_future = %#v, want %#v", custom, want)
	}
	f.requireNoTempFiles()
	f.requireNoServiceCalls()
}

func TestGuidedRepeatNameDeclinesOrKeepsSameName(t *testing.T) {
	for _, tc := range []struct{ name, input string }{
		{"declined confirmation", "1\nnew name\nn\n"},
		{"same name", "1\n\ny\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newGuidedFixture(t)
			f.writeConfigRaw(`{"device_name":"desk"}` + "\n")
			before := f.readConfigBytes()
			out := f.runOK(tc.input)
			requireContains(t, out, "No changes made.")
			requireNotContainsNoEditGuidance(t, out)
			f.requireConfigBytes(before)
			f.requireNoServiceCalls()
		})
	}
}

func TestGuidedRepeatChangesFolders(t *testing.T) {
	t.Run("replace after confirmation", func(t *testing.T) {
		f := newGuidedFixture(t)
		f.writeConfigRaw("{\n  \"device_name\": \"desk\",\n  \"shared_dirs\": [\"/old\"],\n  \"custom_future\": {\"keep\": true}\n}\n")
		newA := filepath.Join(f.home, "New A")
		newB := filepath.Join(f.root, "New B")
		g := startGuidedRun(t, context.Background())
		g.send(t, "2\n~/New A, "+newB+", ~/New A\n")
		waitForOutput(t, &g.out, "Share these folders? [y/N] ")
		requireContains(t, g.output(), "Folders to share:\n  "+newA+"\n  "+newB+"\n")
		f.requireMissing(newA)
		f.requireMissing(newB)
		g.send(t, "y\n")
		if err := waitForResult(t, g.done); err != nil {
			t.Fatal(err)
		}
		cfg := loadSetupConfig(t, f.configPath)
		if !slices.Equal(cfg.SharedDirs, []string{newA, newB}) {
			t.Errorf("shared_dirs = %v, want [%s %s]", cfg.SharedDirs, newA, newB)
		}
		f.requireDirectory(newA)
		f.requireDirectory(newB)
		if _, ok := decodeConfigDoc(t, f.readConfigBytes())["custom_future"]; !ok {
			t.Errorf("unknown config key was dropped:\n%s", f.readConfigBytes())
		}
		requireContains(t, g.output(),
			"Saved settings to "+f.configPath+".",
			"Restart the daemon to apply saved settings. Service flags can override them.",
			"Removed folders may still be shared until the daemon restarts.",
			"Check lantern service status to identify how Lantern starts.",
			"For a foreground daemon, press Ctrl+C in its terminal and rerun the same command.",
			"For a custom service, restart it with its service manager.",
			"Run lantern status to check the active name and lantern ls to check shared folders.",
		)
		if f.inspectCalls != 1 || f.probeCalls != 0 {
			t.Errorf("folder edit inspect=%d probe=%d, want 1/0", f.inspectCalls, f.probeCalls)
		}
		f.requireNoTempFiles()
		f.requireNoServiceCalls()
	})

	t.Run("clear removes shared_dirs and keeps other keys", func(t *testing.T) {
		f := newGuidedFixture(t)
		f.writeConfigRaw("{\n  \"device_name\": \"desk\",\n  \"shared_dirs\": [\"/old1\", \"/old2\"],\n  \"custom_future\": {\"keep\": 42}\n}\n")
		out := f.runOK("2\n\ny\n")
		requireContains(t, out,
			"Stop sharing all folders? [y/N] ",
			"Saved settings to "+f.configPath+".",
			"Restart the daemon to apply saved settings. Service flags can override them.",
			"Removed folders may still be shared until the daemon restarts.",
			"Check lantern service status to identify how Lantern starts.",
			"For a foreground daemon, press Ctrl+C in its terminal and rerun the same command.",
			"For a custom service, restart it with its service manager.",
			"Run lantern status to check the active name and lantern ls to check shared folders.",
		)
		if f.inspectCalls != 1 || f.probeCalls != 0 {
			t.Errorf("clear folders inspect=%d probe=%d, want 1/0", f.inspectCalls, f.probeCalls)
		}
		doc := decodeConfigDoc(t, f.readConfigBytes())
		if _, ok := doc["shared_dirs"]; ok {
			t.Errorf("shared_dirs was not removed:\n%s", f.readConfigBytes())
		}
		if _, ok := doc["custom_future"]; !ok {
			t.Errorf("unknown config key was dropped:\n%s", f.readConfigBytes())
		}
		if got := string(doc["device_name"]); got != `"desk"` {
			t.Errorf("device_name = %s, want preserved \"desk\"", got)
		}
		f.requireNoTempFiles()
		f.requireNoServiceCalls()
	})

	t.Run("declined share creates nothing", func(t *testing.T) {
		f := newGuidedFixture(t)
		f.writeConfigRaw(`{"device_name":"desk","shared_dirs":["/old"]}` + "\n")
		before := f.readConfigBytes()
		newDir := filepath.Join(f.root, "not-approved")
		out := f.runOK("2\n" + newDir + "\nn\n")
		requireContains(t, out,
			"Folders to share:\n  "+newDir+"\n",
			"Share these folders? [y/N] ",
			"No changes made.",
		)
		requireNotContainsNoEditGuidance(t, out)
		f.requireConfigBytes(before)
		f.requireMissing(newDir)
		f.requireNoServiceCalls()
	})

	t.Run("same folders makes no changes", func(t *testing.T) {
		f := newGuidedFixture(t)
		f.writeConfig(daemon.ConfigFile{DeviceName: "desk", SharedDirs: []string{f.root}})
		before := f.readConfigBytes()
		out := f.runOK("2\n" + f.root + "\ny\n")
		requireContains(t, out, "No changes made.")
		requireNotContainsNoEditGuidance(t, out)
		f.requireConfigBytes(before)
		f.requireNoServiceCalls()
	})

	t.Run("clear when already empty makes no changes", func(t *testing.T) {
		f := newGuidedFixture(t)
		f.writeConfigRaw(`{"device_name":"desk"}` + "\n")
		before := f.readConfigBytes()
		out := f.runOK("2\n\ny\n")
		requireContains(t, out, "Stop sharing all folders? [y/N] ", "No changes made.")
		requireNotContainsNoEditGuidance(t, out)
		f.requireConfigBytes(before)
		f.requireNoServiceCalls()
	})
}

func requireNotContainsNoEditGuidance(t *testing.T, out string) {
	t.Helper()
	requireNotContains(t, out,
		"Saved settings to ",
		"Restart the daemon to apply",
		"Removed folders may still be shared",
		"Check lantern service status",
		"For a foreground daemon",
		"For a custom service",
		"Run lantern status to check the active name",
		"For the Linux user service",
		"For the macOS LaunchAgent",
		"For Windows startup",
	)
}

func TestGuidedRepeatSavedEditRestartInstructions(t *testing.T) {
	const (
		linuxInstruction   = "For the Linux user service, run systemctl --user restart lanternd.service."
		macInstruction     = "For the loaded macOS LaunchAgent, run launchctl kickstart -k gui/$(id -u)/com.lantern.lanternd."
		windowsInstruction = "For Windows startup, save your work, sign out and sign back in."
		checkInstruction   = "Check lantern service status to identify how Lantern starts."
	)
	always := []string{
		"For a foreground daemon, press Ctrl+C in its terminal and rerun the same command.",
		"For a custom service, restart it with its service manager.",
		"Run lantern status to check the active name and lantern ls to check shared folders.",
	}
	platformInstructions := []string{linuxInstruction, macInstruction, windowsInstruction}
	cases := []struct {
		name      string
		configure func(*guidedFixture)
		want      string
	}{
		{"systemd", func(f *guidedFixture) { f.installed = true; f.platform = "systemd" }, linuxInstruction},
		{"launchd", func(f *guidedFixture) { f.installed = true; f.platform = "launchd" }, macInstruction},
		{"windows-startup", func(f *guidedFixture) { f.installed = true; f.platform = "windows-startup" }, windowsInstruction},
		{"unknown platform", func(f *guidedFixture) { f.installed = true; f.platform = "unknown" }, checkInstruction},
		{"inspection error", func(f *guidedFixture) { f.inspectErr = errors.New("service manager unavailable") }, checkInstruction},
		{"manual not installed", func(f *guidedFixture) { f.installed = false; f.platform = "systemd" }, checkInstruction},
		{"unsupported", func(f *guidedFixture) { f.supported = false; f.installed = false }, checkInstruction},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Run("name edit", func(t *testing.T) {
				f := newGuidedFixture(t)
				tc.configure(f)
				f.writeConfigRaw(`{"device_name":"desk","shared_dirs":["/one"]}` + "\n")
				out := f.runOK("1\nnew name\ny\n")
				requireContains(t, out, append([]string{
					"Saved settings to " + f.configPath + ".",
					"Restart the daemon to apply saved settings. Service flags can override them.",
					tc.want,
				}, always...)...)
				requireNotContains(t, out, "Removed folders may still be shared until the daemon restarts.")
				for _, instruction := range platformInstructions {
					if instruction != tc.want {
						requireNotContains(t, out, instruction)
					}
				}
				if f.inspectCalls != 1 || f.probeCalls != 0 {
					t.Errorf("name edit inspect=%d probe=%d, want 1/0", f.inspectCalls, f.probeCalls)
				}
				f.requireNoServiceCalls()
				f.requireNoTempFiles()
				cfg := loadSetupConfig(t, f.configPath)
				if cfg.DeviceName != "new name" || !slices.Equal(cfg.SharedDirs, []string{"/one"}) {
					t.Errorf("config = %+v, want new name and preserved shared_dirs", cfg)
				}
			})

			t.Run("folder edit", func(t *testing.T) {
				f := newGuidedFixture(t)
				tc.configure(f)
				f.writeConfigRaw(`{"device_name":"desk","shared_dirs":["/old"]}` + "\n")
				newDir := filepath.Join(f.root, "new-share")
				out := f.runOK("2\n" + newDir + "\ny\n")
				requireContains(t, out, append([]string{
					"Saved settings to " + f.configPath + ".",
					"Restart the daemon to apply saved settings. Service flags can override them.",
					"Removed folders may still be shared until the daemon restarts.",
					tc.want,
				}, always...)...)
				for _, instruction := range platformInstructions {
					if instruction != tc.want {
						requireNotContains(t, out, instruction)
					}
				}
				if f.inspectCalls != 1 || f.probeCalls != 0 {
					t.Errorf("folder edit inspect=%d probe=%d, want 1/0", f.inspectCalls, f.probeCalls)
				}
				f.requireNoServiceCalls()
				f.requireNoTempFiles()
				cfg := loadSetupConfig(t, f.configPath)
				if cfg.DeviceName != "desk" || !slices.Equal(cfg.SharedDirs, []string{newDir}) {
					t.Errorf("config = %+v, want desk and %s", cfg, newDir)
				}
				f.requireDirectory(newDir)
			})
		})
	}
}

func TestGuidedConfigKeyVariants(t *testing.T) {
	t.Run("editing name removes inverse-case variants", func(t *testing.T) {
		f := newGuidedFixture(t)
		f.writeConfigRaw("{\n  \"Device_Name\": \"old\",\n  \"Shared_Dirs\": [\"/one\"],\n  \"custom_future\": true\n}\n")
		out := f.runOK("1\nnew\ny\n")
		requireContains(t, out, "Saved settings to "+f.configPath+".")
		doc := decodeConfigDoc(t, f.readConfigBytes())
		if _, ok := doc["Device_Name"]; ok {
			t.Errorf("stale Device_Name remained:\n%s", f.readConfigBytes())
		}
		if got := string(doc["device_name"]); got != `"new"` {
			t.Errorf("device_name = %s, want \"new\"", got)
		}
		cfg := loadSetupConfig(t, f.configPath)
		if cfg.DeviceName != "new" || !slices.Equal(cfg.SharedDirs, []string{"/one"}) {
			t.Errorf("config = %+v, want name new and preserved share", cfg)
		}
	})

	t.Run("editing folders removes inverse-case variants", func(t *testing.T) {
		f := newGuidedFixture(t)
		f.writeConfigRaw("{\n  \"device_name\": \"desk\",\n  \"Shared_Dirs\": [\"/old\"],\n  \"custom_future\": 1\n}\n")
		newDir := filepath.Join(f.root, "new-share")
		out := f.runOK("2\n" + newDir + "\ny\n")
		requireContains(t, out, "Saved settings to "+f.configPath+".")
		doc := decodeConfigDoc(t, f.readConfigBytes())
		if _, ok := doc["Shared_Dirs"]; ok {
			t.Errorf("stale Shared_Dirs remained:\n%s", f.readConfigBytes())
		}
		cfg := loadSetupConfig(t, f.configPath)
		if cfg.DeviceName != "desk" || !slices.Equal(cfg.SharedDirs, []string{newDir}) {
			t.Errorf("config = %+v, want desk and %s", cfg, newDir)
		}
		if _, ok := doc["custom_future"]; !ok {
			t.Errorf("unknown config key was dropped:\n%s", f.readConfigBytes())
		}
	})

	t.Run("unknown near-match keys survive name and folder edits", func(t *testing.T) {
		f := newGuidedFixture(t)
		f.writeConfigRaw("{\n  \"device_name\": \"desk\",\n  \"shared_dirs\": [\"/old\"],\n  \"deviceName\": \"keep\",\n  \"sharedDirs\": [\"/keep\"],\n  \"shared__dirs\": [\"/also-keep\"]\n}\n")
		requireNearMatches := func(stage string) {
			t.Helper()
			doc := decodeConfigDoc(t, f.readConfigBytes())
			for key, want := range map[string]any{
				"deviceName":   "keep",
				"sharedDirs":   []any{"/keep"},
				"shared__dirs": []any{"/also-keep"},
			} {
				var got any
				if err := json.Unmarshal(doc[key], &got); err != nil {
					t.Fatalf("%s after %s: %v", key, stage, err)
				}
				if !reflect.DeepEqual(got, want) {
					t.Errorf("%s = %v after %s, want %v:\n%s", key, got, stage, want, f.readConfigBytes())
				}
			}
		}
		f.runOK("1\nnew\ny\n")
		requireNearMatches("name edit")
		if got := string(decodeConfigDoc(t, f.readConfigBytes())["device_name"]); got != `"new"` {
			t.Errorf("device_name = %s, want \"new\"", got)
		}
		newDir := filepath.Join(f.root, "new-share")
		f.runOK("2\n" + newDir + "\ny\n")
		requireNearMatches("folder edit")
		cfg := loadSetupConfig(t, f.configPath)
		if cfg.DeviceName != "new" || !slices.Equal(cfg.SharedDirs, []string{newDir}) {
			t.Errorf("config = %+v, want name new and share %s", cfg, newDir)
		}
	})

	t.Run("clearing folders removes inverse-case variants", func(t *testing.T) {
		f := newGuidedFixture(t)
		f.writeConfigRaw(`{"device_name":"desk","Shared_Dirs":["/old"]}` + "\n")
		f.runOK("2\n\ny\n")
		for key := range decodeConfigDoc(t, f.readConfigBytes()) {
			if canonical, ok := canonicalConfigKey(key); ok && canonical == "shared_dirs" {
				t.Errorf("shared_dirs variant %q was not removed:\n%s", key, f.readConfigBytes())
			}
		}
	})

	for _, tc := range []struct{ name, raw, key string }{
		{"conflicting shared folders", `{"device_name":"desk","shared_dirs":["/new"],"Shared_Dirs":["/stale"]}` + "\n", "shared_dirs"},
		{"conflicting device names", `{"device_name":"desk","Device_Name":"old"}` + "\n", "device_name"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newGuidedFixture(t)
			f.writeConfigRaw(tc.raw)
			before := f.readConfigBytes()
			out, err := f.run("1\nnew\ny\n")
			if err == nil || !strings.Contains(err.Error(), "config contains conflicting spellings of "+tc.key) {
				t.Fatalf("err = %v, want conflicting spellings of %s", err, tc.key)
			}
			f.requireConfigBytes(before)
			requireNotContains(t, out, "Saved settings to ")
			if f.inspectCalls != 0 {
				t.Errorf("ambiguous config was acted on: %+v\n%s", f, out)
			}
			f.requireNoServiceCalls()
		})
	}
}

func decodeConfigDoc(t *testing.T, data []byte) map[string]json.RawMessage {
	t.Helper()
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	return doc
}

func TestGuidedRepeatManagesStartupRegistration(t *testing.T) {
	t.Run("register", func(t *testing.T) {
		f := newGuidedFixture(t)
		f.writeConfigRaw(`{"device_name":"desk"}` + "\n")
		before := f.readConfigBytes()
		out := f.runOK("3\ny\n")
		if f.inspectCalls != 2 || f.installCalls != 1 || f.startCalls != 0 || f.uninstallCalls != 0 {
			t.Fatalf("service calls: inspect=%d install=%d start=%d uninstall=%d, want 2/1/0/0", f.inspectCalls, f.installCalls, f.startCalls, f.uninstallCalls)
		}
		if want := []string{"--config=" + f.configPath}; !slices.Equal(f.lastInstall.DaemonArgs, want) {
			t.Errorf("install DaemonArgs = %v, want %v", f.lastInstall.DaemonArgs, want)
		}
		if strings.Contains(strings.Join(f.lastInstall.DaemonArgs, " "), "writes") {
			t.Errorf("startup registration enabled writes: %v", f.lastInstall.DaemonArgs)
		}
		f.requireConfigBytes(before)
		requireContains(t, out,
			"Register Lantern to start at sign-in? This may start it now. [y/N] ",
			"Startup registered. Run lantern service status to check the service.",
		)
	})

	t.Run("register declined", func(t *testing.T) {
		f := newGuidedFixture(t)
		f.writeConfigRaw(`{"device_name":"desk"}` + "\n")
		out := f.runOK("3\nn\n")
		requireContains(t, out, "No changes made.")
		f.requireNoServiceCalls()
	})

	t.Run("unregister", func(t *testing.T) {
		f := newGuidedFixture(t)
		f.installed = true
		f.writeConfigRaw(`{"device_name":"desk"}` + "\n")
		before := f.readConfigBytes()
		out := f.runOK("3\ny\n")
		if f.inspectCalls != 2 || f.uninstallCalls != 1 || f.installCalls != 0 || f.startCalls != 0 {
			t.Fatalf("service calls: inspect=%d uninstall=%d install=%d start=%d, want 2/1/0/0", f.inspectCalls, f.uninstallCalls, f.installCalls, f.startCalls)
		}
		f.requireConfigBytes(before)
		requireContains(t, out,
			"Removing the startup registration may stop Lantern and removes any custom service flags.",
			"Remove the startup registration? [y/N] ",
			"Startup registration removed.",
		)
	})

	t.Run("unregister declined", func(t *testing.T) {
		f := newGuidedFixture(t)
		f.installed = true
		f.writeConfigRaw(`{"device_name":"desk"}` + "\n")
		out := f.runOK("3\nn\n")
		requireContains(t, out, "No changes made.")
		if f.uninstallCalls != 0 || f.installCalls != 0 || f.startCalls != 0 {
			t.Errorf("declined uninstall touched the service: uninstall=%d install=%d start=%d", f.uninstallCalls, f.installCalls, f.startCalls)
		}
	})

	t.Run("install failure is reported", func(t *testing.T) {
		f := newGuidedFixture(t)
		f.writeConfigRaw(`{"device_name":"desk"}` + "\n")
		f.installErr = errors.New("install failed")
		out, err := f.run("3\ny\n")
		if err == nil || !strings.Contains(err.Error(), "install failed") {
			t.Fatalf("err = %v, want install failure", err)
		}
		requireNotContains(t, out, "Startup registered.")
	})

	t.Run("changes to existing registration are rechecked", func(t *testing.T) {
		f := newGuidedFixture(t)
		f.writeConfigRaw(`{"device_name":"desk"}` + "\n")
		calls := 0
		f.inspectFn = func(context.Context) (service.Status, error) {
			calls++
			return service.Status{Supported: true, Platform: "systemd", Installed: calls > 1, UnitPath: f.unitPath}, nil
		}
		if _, err := f.run("3\ny\n"); !errors.Is(err, errGuidedSettingsChanged) {
			t.Fatalf("err = %v, want errGuidedSettingsChanged", err)
		}
		f.requireNoServiceCalls()
	})

	t.Run("inspect failure blocks startup action", func(t *testing.T) {
		f := newGuidedFixture(t)
		f.writeConfigRaw(`{"device_name":"desk"}` + "\n")
		f.inspectErr = errors.New("service manager unavailable")
		out, err := f.run("3\n")
		if !errors.Is(err, errGuidedStartupUnknown) || err.Error() != "cannot determine startup settings, run lantern service status" {
			t.Fatalf("err = %v, want errGuidedStartupUnknown", err)
		}
		requireContains(t, out, "Start at sign-in: unknown")
		f.requireNoServiceCalls()
	})

	t.Run("unsupported platform blocks startup action", func(t *testing.T) {
		f := newGuidedFixture(t)
		f.supported = false
		f.writeConfigRaw(`{"device_name":"desk"}` + "\n")
		out, err := f.run("3\n")
		if !errors.Is(err, errGuidedStartupUnsupported) || err.Error() != "startup at sign-in is unavailable on this platform" {
			t.Fatalf("err = %v, want errGuidedStartupUnsupported", err)
		}
		requireContains(t, out, "Start at sign-in: unsupported")
		f.requireNoServiceCalls()
	})
}

func TestGuidedRepeatStartsAndChecksActiveSettings(t *testing.T) {
	t.Run("reports active settings that differ from saved", func(t *testing.T) {
		f := newGuidedFixture(t)
		f.writeConfigRaw(`{"device_name":"desk","shared_dirs":["/saved"]}` + "\n")
		before := f.readConfigBytes()
		f.probeFn = func(context.Context, string, string) (lanternclient.Status, error) {
			return f.status("active-name", []string{"/active"}), nil
		}
		out := f.runOK("4\n")
		requireContains(t, out,
			"Device name: desk",
			"Shared folders: /saved",
			"Lantern is ready.",
			"Active device name: active-name",
			"Active shared folders: /active",
			"Run lantern pair to connect another device.",
		)
		f.requireConfigBytes(before)
		if f.inspectCalls != 1 || f.startCalls != 0 || f.installCalls != 0 {
			t.Errorf("running daemon should be checked without service changes: inspect=%d start=%d install=%d, want 1/0/0", f.inspectCalls, f.startCalls, f.installCalls)
		}
		if f.probeCalls != 1 || f.lastProbeBearer != "guided-token" {
			t.Errorf("probe calls=%d bearer=%q", f.probeCalls, f.lastProbeBearer)
		}
	})

	t.Run("starts an existing registered service", func(t *testing.T) {
		f := newGuidedFixture(t)
		f.installed = true
		f.writeConfigRaw(`{"device_name":"desk","shared_dirs":["/saved"]}` + "\n")
		before := f.readConfigBytes()
		started := false
		f.startFn = func(context.Context) error {
			started = true
			return nil
		}
		f.probeFn = func(context.Context, string, string) (lanternclient.Status, error) {
			if !started {
				return lanternclient.Status{}, syscall.ECONNREFUSED
			}
			return f.status("desk", []string{"/saved"}), nil
		}
		out := f.runOK("4\n")
		if f.inspectCalls != 2 || f.startCalls != 1 || f.installCalls != 0 {
			t.Errorf("service calls: inspect=%d start=%d install=%d, want 2/1/0", f.inspectCalls, f.startCalls, f.installCalls)
		}
		if f.probeCalls != 2 {
			t.Errorf("probe calls = %d, want 2", f.probeCalls)
		}
		requireContains(t, out, "Lantern is ready.", "Active device name: desk", "Active shared folders: /saved")
		f.requireConfigBytes(before)
	})

	t.Run("missing registration is reported without installing", func(t *testing.T) {
		f := newGuidedFixture(t)
		f.writeConfigRaw(`{"device_name":"desk","shared_dirs":["/saved"]}` + "\n")
		before := f.readConfigBytes()
		out, err := f.run("4\n")
		want := "startup at sign-in is not registered. Run lantern setup and choose option 3 to register it, or run lantern daemon in a terminal"
		if !errors.Is(err, errGuidedNotRegistered) || err.Error() != want {
			t.Fatalf("err = %v, want %q", err, want)
		}
		if f.installCalls != 0 || f.startCalls != 0 || f.inspectCalls != 2 || f.probeCalls != 1 {
			t.Errorf("service calls: install=%d start=%d inspect=%d probes=%d, want 0/0/2/1", f.installCalls, f.startCalls, f.inspectCalls, f.probeCalls)
		}
		f.requireConfigBytes(before)
		requireNotContains(t, out, "Lantern is ready.")
	})

	t.Run("unregistered startup is not reinstalled by action 4", func(t *testing.T) {
		f := newGuidedFixture(t)
		f.installed = true
		f.writeConfigRaw(`{"device_name":"desk"}` + "\n")
		out := f.runOK("3\ny\n")
		requireContains(t, out, "Startup registration removed.")
		out, err := f.run("4\n")
		if !errors.Is(err, errGuidedNotRegistered) {
			t.Fatalf("action 4 err = %v, want errGuidedNotRegistered", err)
		}
		if f.uninstallCalls != 1 || f.installCalls != 0 || f.startCalls != 0 {
			t.Errorf("service calls: uninstall=%d install=%d start=%d, want 1/0/0", f.uninstallCalls, f.installCalls, f.startCalls)
		}
		requireNotContains(t, out, "Lantern is ready.")
	})

	t.Run("older daemon reports unknown shared folders", func(t *testing.T) {
		f := newGuidedFixture(t)
		f.writeConfigRaw(`{"device_name":"desk"}` + "\n")
		f.probeFn = func(context.Context, string, string) (lanternclient.Status, error) {
			return f.status("desk", nil), nil
		}
		out := f.runOK("4\n")
		requireContains(t, out, "Active shared folders: unknown")
		requireNotContains(t, out, "Active shared folders: none")
	})

	t.Run("start failure is reported", func(t *testing.T) {
		f := newGuidedFixture(t)
		f.installed = true
		f.writeConfigRaw(`{"device_name":"desk"}` + "\n")
		f.startErr = errors.New("start failed")
		out, err := f.run("4\n")
		if err == nil || !strings.Contains(err.Error(), "start failed") {
			t.Fatalf("err = %v, want start failure", err)
		}
		requireNotContains(t, out, "Lantern is ready.")
	})

	t.Run("probe mismatch is reported", func(t *testing.T) {
		f := newGuidedFixture(t)
		f.writeConfigRaw(`{"device_name":"desk"}` + "\n")
		f.probeFn = func(context.Context, string, string) (lanternclient.Status, error) {
			st := f.status("desk", nil)
			st.StateDir = filepath.Join(f.root, "other-state")
			return st, nil
		}
		out, err := f.run("4\n")
		if err == nil || !strings.Contains(err.Error(), "running daemon does not use the selected state directory") {
			t.Fatalf("err = %v, want state directory mismatch", err)
		}
		requireNotContains(t, out, "Lantern is ready.")
	})
}

func TestGuidedFirstRunSafeguardsAndFailureReporting(t *testing.T) {
	t.Run("existing service is not overwritten", func(t *testing.T) {
		f := newGuidedFixture(t)
		f.installed = true
		f.unitPath = filepath.Join(f.root, "existing.service")
		out, err := f.run("\n\n\n")
		if err == nil || !strings.Contains(err.Error(), "service already registered at "+f.unitPath+"; select its existing configuration") {
			t.Fatalf("err = %v, want existing-service error", err)
		}
		f.requireNoServiceCalls()
		f.requireMissing(f.configPath)
		requireNotContains(t, out, "Saved settings", "Lantern is ready.")
	})

	t.Run("install failure after saving reports both", func(t *testing.T) {
		f := newGuidedFixture(t)
		f.installErr = errors.New("install exploded")
		out, err := f.run("desk\n\n\n")
		if err == nil || !strings.Contains(err.Error(), "install exploded") {
			t.Fatalf("err = %v, want install failure", err)
		}
		requireContains(t, out, "Saved settings to "+f.configPath+".")
		requireNotContains(t, out, "Lantern is ready.")
		if cfg := loadSetupConfig(t, f.configPath); cfg.DeviceName != "desk" {
			t.Errorf("device_name = %q, want desk", cfg.DeviceName)
		}
		if f.installCalls != 1 || f.inspectCalls != 1 {
			t.Errorf("calls: install=%d inspect=%d, want 1/1", f.installCalls, f.inspectCalls)
		}
	})

	t.Run("readiness failure after saving reports both", func(t *testing.T) {
		f := newGuidedFixture(t)
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		var out bytes.Buffer
		err := runGuidedSetup(ctx, strings.NewReader("\n\n\n"), &out)
		if err == nil || !strings.Contains(err.Error(), "daemon did not become ready at http://"+daemon.DefaultAddr) {
			t.Fatalf("err = %v, want readiness failure; output:\n%s", err, out.String())
		}
		requireContains(t, out.String(), "Saved settings to "+f.configPath+".")
		requireNotContains(t, out.String(), "Lantern is ready.", "Setup cancelled.")
		if _, statErr := os.Stat(f.configPath); statErr != nil {
			t.Errorf("config was not saved before the readiness wait: %v", statErr)
		}
		if f.installCalls != 1 || f.inspectCalls != 1 {
			t.Errorf("calls: install=%d inspect=%d, want 1/1", f.installCalls, f.inspectCalls)
		}
	})

	t.Run("concurrent create before fresh write is preserved", func(t *testing.T) {
		f := newGuidedFixture(t)
		concurrent := []byte(`{"device_name":"someone-else"}` + "\n")
		f.probeFn = func(context.Context, string, string) (lanternclient.Status, error) {
			if err := os.MkdirAll(filepath.Dir(f.configPath), 0o700); err != nil {
				t.Error(err)
			}
			if err := os.WriteFile(f.configPath, concurrent, 0o600); err != nil {
				t.Error(err)
			}
			return lanternclient.Status{}, syscall.ECONNREFUSED
		}
		out, err := f.run("desk\n\n\n")
		if !errors.Is(err, errGuidedSettingsChanged) {
			t.Fatalf("err = %v, want errGuidedSettingsChanged; output:\n%s", err, out)
		}
		f.requireConfigBytes(concurrent)
		f.requireNoServiceCalls()
		requireNotContains(t, out, "Saved settings", "Lantern is ready.")
	})

	t.Run("concurrent create after probe is preserved", func(t *testing.T) {
		f := newGuidedFixture(t)
		hostname := defaultDeviceName()
		concurrent := []byte(`{"device_name":"someone-else"}` + "\n")
		f.probeFn = func(context.Context, string, string) (lanternclient.Status, error) {
			if err := os.MkdirAll(filepath.Dir(f.configPath), 0o700); err != nil {
				t.Error(err)
			}
			if err := os.WriteFile(f.configPath, concurrent, 0o600); err != nil {
				t.Error(err)
			}
			return f.status(hostname, []string{}), nil
		}
		out, err := f.run("\n\n\n")
		if !errors.Is(err, errGuidedSettingsChanged) {
			t.Fatalf("err = %v, want errGuidedSettingsChanged; output:\n%s", err, out)
		}
		f.requireConfigBytes(concurrent)
		requireNotContains(t, out, "Saved settings", "Lantern is ready.")
	})

	for _, tc := range []struct {
		name    string
		disturb func(string) error
	}{
		{"delete", func(path string) error { return os.Remove(path) }},
		{"overwrite", func(path string) error {
			return os.WriteFile(path, []byte(`{"device_name":"other"}`+"\n"), 0o600)
		}},
	} {
		t.Run("concurrent "+tc.name+" after save is detected", func(t *testing.T) {
			f := newGuidedFixture(t)
			started := false
			f.installFn = func(context.Context, service.Options) (service.Status, error) {
				started = true
				return service.Status{Supported: true, Platform: "systemd", Installed: true, UnitPath: f.unitPath}, nil
			}
			disturbed := false
			f.probeFn = func(context.Context, string, string) (lanternclient.Status, error) {
				if !started {
					return lanternclient.Status{}, syscall.ECONNREFUSED
				}
				if !disturbed {
					disturbed = true
					if err := tc.disturb(f.configPath); err != nil {
						t.Error(err)
					}
				}
				return f.status("desk", []string{}), nil
			}
			out, err := f.run("desk\n\n\n")
			if !errors.Is(err, errGuidedSettingsChanged) {
				t.Fatalf("err = %v, want errGuidedSettingsChanged; output:\n%s", err, out)
			}
			if tc.name == "delete" {
				f.requireMissing(f.configPath)
			} else {
				f.requireConfigBytes([]byte(`{"device_name":"other"}` + "\n"))
			}
			requireNotContains(t, out, "Saved settings", "Lantern is ready.")
		})
	}
}
func runSetupCommandOutput(t *testing.T, args, argv []string, input string) string {
	t.Helper()
	out := tempOutputFile(t)
	if err := runSetupCommandArgv(context.Background(), args, tempInputFile(t, input), out, argv); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(out.Name())
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestGuidedSetupDispatchCompatibility(t *testing.T) {
	t.Run("shouldGuideSetup requires exact plain setup and terminals", func(t *testing.T) {
		for _, tc := range []struct {
			name       string
			argv       []string
			stdin      bool
			stdout     bool
			wantGuided bool
		}{
			{"plain terminal", []string{"setup"}, true, true, true},
			{"stdin redirected", []string{"setup"}, false, true, false},
			{"stdout redirected", []string{"setup"}, true, false, false},
			{"config flag", []string{"setup", "--config", "x"}, true, true, false},
			{"config-only", []string{"setup", "--config-only"}, true, true, false},
			{"start false", []string{"setup", "--start=false"}, true, true, false},
			{"json flag", []string{"setup", "--json"}, true, true, false},
			{"help", []string{"setup", "--help"}, true, true, false},
			{"extra argument", []string{"setup", "extra"}, true, true, false},
			{"leading global flag", []string{"--json", "setup"}, true, true, false},
			{"leading daemon flag", []string{"--daemon", "setup"}, true, true, false},
			{"help command", []string{"help", "setup"}, true, true, false},
			{"empty argv", nil, true, true, false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				withTerminalSeams(t, tc.stdin, tc.stdout)
				if got := shouldGuideSetup(tc.argv, nil, nil); got != tc.wantGuided {
					t.Errorf("shouldGuideSetup(%v, terminals=%v/%v) = %v, want %v", tc.argv, tc.stdin, tc.stdout, got, tc.wantGuided)
				}
			})
		}
	})

	t.Run("plain terminal routes to guide", func(t *testing.T) {
		f := newGuidedFixture(t)
		withTerminalSeams(t, true, true)
		text := runSetupCommandOutput(t, nil, []string{"setup"}, "TestDevice\n\nn\n")
		requireContains(t, text, "Set up Lantern on this device", "Setup cancelled.")
		f.requireMissing(f.configPath)
		f.requireNoServiceCalls()
	})

	t.Run("flags skip guide even in terminal", func(t *testing.T) {
		f := newGuidedFixture(t)
		withTerminalSeams(t, true, true)
		custom := filepath.Join(f.root, "flag-config", "lanternd.json")
		share := filepath.Join(f.root, "flag-share")
		args := []string{"--config-only", "--config", custom, "--device-name", "flag-name", "--shared-dirs", share}
		text := runSetupCommandOutput(t, args, append([]string{"setup"}, args...), "")
		requireNotContains(t, text, "Set up Lantern on this device")
		requireContains(t, text, "wrote "+custom)
		cfg := loadSetupConfig(t, custom)
		if cfg.DeviceName != "flag-name" || !slices.Equal(cfg.SharedDirs, []string{share}) {
			t.Errorf("flagged config = %+v", cfg)
		}
		f.requireMissing(f.configPath)
	})

	t.Run("start false skips guide in terminal", func(t *testing.T) {
		f := newGuidedFixture(t)
		withTerminalSeams(t, true, true)
		custom := filepath.Join(f.root, "start-false", "lanternd.json")
		share := filepath.Join(f.root, "start-false-share")
		args := []string{"--start=false", "--config", custom, "--device-name", "off-name", "--shared-dirs", share}
		runSetupCommandOutput(t, args, append([]string{"setup"}, args...), "")
		cfg := loadSetupConfig(t, custom)
		if cfg.DeviceName != "off-name" || !slices.Equal(cfg.SharedDirs, []string{share}) {
			t.Errorf("--start=false config = %+v", cfg)
		}
		if f.inspectCalls != 0 || f.startCalls != 0 || f.installCalls != 0 || f.probeCalls != 0 {
			t.Errorf("--start=false touched the daemon or service: %+v", f)
		}
		f.requireMissing(f.configPath)
	})

	t.Run("redirected plain setup uses non-guided contract", func(t *testing.T) {
		f := newGuidedFixture(t)
		hostname := defaultDeviceName()
		f.probeFn = func(context.Context, string, string) (lanternclient.Status, error) {
			return f.status(hostname, []string{}), nil
		}
		withTerminalSeams(t, false, false)
		text := runSetupCommandOutput(t, nil, []string{"setup"}, "")
		requireNotContains(t, text, "Set up Lantern on this device")
		requireContains(t, text, "Lantern is ready on "+hostname)
		if f.installCalls != 0 || f.startCalls != 0 || f.inspectCalls != 0 || f.probeCalls != 1 {
			t.Errorf("redirected setup calls: install=%d start=%d inspect=%d probe=%d, want 0/0/0/1", f.installCalls, f.startCalls, f.inspectCalls, f.probeCalls)
		}
		f.requireMissing(f.configPath)
	})

	t.Run("json setup uses fake running daemon", func(t *testing.T) {
		f := newGuidedFixture(t)
		hostname := defaultDeviceName()
		f.probeFn = func(context.Context, string, string) (lanternclient.Status, error) {
			return f.status(hostname, []string{}), nil
		}
		withTerminalSeams(t, false, false)
		args := []string{"--json"}
		data := []byte(runSetupCommandOutput(t, args, append([]string{"setup"}, args...), ""))
		var result struct {
			Ready  bool                 `json:"daemon_ready"`
			Daemon lanternclient.Status `json:"daemon"`
		}
		if err := json.Unmarshal(data, &result); err != nil {
			t.Fatalf("invalid setup JSON: %v\n%s", err, data)
		}
		if !result.Ready || result.Daemon.PeerID != "active-peer" || result.Daemon.DeviceName != hostname {
			t.Errorf("unexpected setup JSON: %s", data)
		}
		if f.installCalls != 0 || f.startCalls != 0 || f.inspectCalls != 0 || f.probeCalls != 1 {
			t.Errorf("json setup calls: install=%d start=%d inspect=%d probe=%d, want 0/0/0/1", f.installCalls, f.startCalls, f.inspectCalls, f.probeCalls)
		}
		f.requireMissing(f.configPath)
	})

	t.Run("setup usage describes the guide and start flag", func(t *testing.T) {
		requireContains(t, setupUsage,
			"lantern setup [flags]",
			"Run lantern setup in a terminal",
			"skips the guide",
			"--config-only",
			"--start=false",
			`default shared directory is ~/Share`,
			`"lantern service install" separately`,
		)
	})
}

func TestGuidedSetupRunsOnCurrentPlatform(t *testing.T) {
	// The guide uses no platform-specific branches of its own; this smoke test
	// keeps it compiling and runnable on every platform the CLI ships to.
	f := newGuidedFixture(t)
	hostname := defaultDeviceName()
	f.probeFn = func(context.Context, string, string) (lanternclient.Status, error) {
		return f.status(hostname, []string{}), nil
	}
	out := f.runOK("\n\n\n")
	requireContains(t, out, "Lantern is ready.", "Saved settings to "+f.configPath+".")
}
