//go:build darwin

package service

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

type launchctlStep struct {
	verb, output string
	err          error
}

// The file list "go test service.go unit.go service_darwin.go service_darwin_test.go"
// also runs these tests on hosts without launchd. Keep both search paths isolated.
func fakeLaunchd(t *testing.T, steps ...launchctlStep) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	oldDir, oldRunner := systemLaunchAgentsDir, commandRunner
	systemLaunchAgentsDir = t.TempDir()
	t.Cleanup(func() {
		systemLaunchAgentsDir, commandRunner = oldDir, oldRunner
		if len(steps) != 0 {
			t.Errorf("missing launchctl calls: %v", steps)
		}
	})
	domain := "gui/" + strconv.Itoa(os.Getuid())
	commandRunner = func(_ context.Context, name string, args ...string) ([]byte, error) {
		t.Helper()
		if len(steps) == 0 {
			t.Fatalf("unexpected command: %s %q", name, args)
		}
		step := steps[0]
		steps = steps[1:]
		want := []string{step.verb, domain + "/" + launchdLabel}
		if step.verb == "bootstrap" {
			want = []string{step.verb, domain, plistPath()}
		}
		if name != "launchctl" || !slices.Equal(args, want) {
			t.Fatalf("got %s %q, want launchctl %q", name, args, want)
		}
		return []byte(step.output), step.err
	}
}

func writeLaunchdFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestLaunchdInstallReinstallUninstall(t *testing.T) {
	absent := launchctlStep{"bootout", "Boot-out failed: 3: No such process", errors.New("exit status 3")}
	running := launchctlStep{"print", "\tstate = running\n", nil}
	bootstrap := launchctlStep{"bootstrap", "", nil}
	fakeLaunchd(t, bootstrap, running,
		launchctlStep{"bootout", "", nil}, bootstrap, running,
		absent, bootstrap, running, absent)
	for _, arg := range []string{"--p2p-port=41000", "--p2p-port=41001", "--p2p-port=41002"} {
		st, err := Install(t.Context(), Options{DaemonArgs: []string{arg}})
		if err != nil || !st.Installed || !st.Running || st.Fix != "" || st.UnitPath != plistPath() {
			t.Fatalf("install: %+v, %v", st, err)
		}
		body, err := os.ReadFile(st.UnitPath)
		if err != nil || !strings.Contains(string(body), "<string>"+arg+"</string>") {
			t.Fatalf("plist missing %q: %s, %v", arg, body, err)
		}
	}
	for _, want := range []bool{true, false} {
		if removed, err := Uninstall(t.Context()); err != nil || removed != want {
			t.Fatalf("uninstall: %v, %v, want %v", removed, err, want)
		}
	}
}

func TestLaunchdFailedBootoutPreservesRegistration(t *testing.T) {
	for _, action := range []string{"reinstall", "uninstall"} {
		t.Run(action, func(t *testing.T) {
			denied := errors.New("exit status 1")
			fakeLaunchd(t, launchctlStep{"bootout", "Operation not permitted", denied})
			old := launchdPlist("/opt/lantern", os.Getenv("HOME"), []string{"--allow-writes"})
			writeLaunchdFile(t, plistPath(), old)
			var err error
			if action == "reinstall" {
				_, err = Install(t.Context(), Options{})
			} else {
				var removed bool
				removed, err = Uninstall(t.Context())
				if removed {
					t.Fatal("reported removal despite failed bootout")
				}
			}
			if !errors.Is(err, denied) || !strings.Contains(err.Error(), "launchctl bootout") || !strings.Contains(err.Error(), "Operation not permitted") {
				t.Fatalf("lost bootout failure: %v", err)
			}
			if body, err := os.ReadFile(plistPath()); err != nil || string(body) != old {
				t.Fatalf("registration changed: %s, %v", body, err)
			}
		})
	}
}

func TestLaunchdInspectAndStart(t *testing.T) {
	for _, tc := range []struct {
		name, output, action string
		err                  error
	}{
		{"running", "\tstate = running\n", "", nil},
		{"stopped", "\tstate = exited\n\tlast state = running\n", "kickstart", nil},
		{"unloaded", "Could not find service \"com.lantern.lanternd\" in domain for user gui: 501", "bootstrap", errors.New("exit status 113")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			print := launchctlStep{"print", tc.output, tc.err}
			steps := []launchctlStep{print, print}
			if tc.action != "" {
				steps = append(steps, launchctlStep{tc.action, "", nil})
			}
			fakeLaunchd(t, steps...)
			writeLaunchdFile(t, plistPath(), launchdPlist("/opt/lantern", os.Getenv("HOME"), nil))
			st, err := Inspect(t.Context())
			if err != nil || !st.Installed || st.Running != (tc.action == "") || !strings.Contains(st.Fix, tc.action) {
				t.Fatalf("inspect: %+v, %v", st, err)
			}
			if err := Start(t.Context()); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestLaunchdPrintFailureDoesNotBootstrap(t *testing.T) {
	for _, step := range []launchctlStep{
		{"print", "Could not find domain for user gui: 501", errors.New("exit status 125")},
		{"print", "", &exec.Error{Name: "launchctl", Err: exec.ErrNotFound}},
		{"print", "", context.Canceled},
	} {
		t.Run(step.err.Error(), func(t *testing.T) {
			fakeLaunchd(t, step, step)
			writeLaunchdFile(t, plistPath(), launchdPlist("/opt/lantern", os.Getenv("HOME"), nil))
			st, err := Inspect(t.Context())
			if err == nil || !st.Installed || st.Fix != "" || !strings.Contains(err.Error(), step.output) {
				t.Fatalf("inspect: %+v, %v", st, err)
			}
			if err := Start(t.Context()); err == nil || !strings.Contains(err.Error(), "launchctl") {
				t.Fatalf("start: %v", err)
			}
		})
	}
}

func TestLaunchdMissingRegistration(t *testing.T) {
	fakeLaunchd(t)
	st, err := Inspect(t.Context())
	if err != nil || st.Installed || st.Fix != "lantern service install" {
		t.Fatalf("inspect: %+v, %v", st, err)
	}
	if err := Start(t.Context()); err == nil {
		t.Fatal("started without a plist")
	}
	if err := os.MkdirAll(plistPath(), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Inspect(t.Context()); err == nil {
		t.Fatal("accepted a directory as the launch agent")
	}
	if removed, err := Uninstall(t.Context()); err == nil || removed {
		t.Fatal("uninstall accepted a directory as the launch agent")
	}
}

func TestLaunchdDuplicateDetection(t *testing.T) {
	fakeLaunchd(t)
	dir := filepath.Dir(plistPath())
	other := filepath.Join(dir, "legacy.plist")
	legacy := strings.Replace(launchdPlist("/opt/lantern", os.Getenv("HOME"), nil), launchdLabel, "org.legacy", 1)
	writeLaunchdFile(t, other, strings.Replace(legacy, "daemon</string>", "d&#97;emon</string>", 1))
	writeLaunchdFile(t, filepath.Join(systemLaunchAgentsDir, "unrelated.plist"), strings.Replace(legacy, "/opt/lantern", "/opt/backup", 1))
	writeLaunchdFile(t, filepath.Join(dir, "help.plist"), strings.Replace(legacy, "/opt/lantern", "/opt/lantern</string><string>help", 1))
	writeLaunchdFile(t, filepath.Join(systemLaunchAgentsDir, "env.plist"), strings.Replace(legacy, "/opt/lantern", "/usr/bin/env</string><string>lantern", 1))
	writeLaunchdFile(t, filepath.Join(systemLaunchAgentsDir, "same-label.plist"), launchdPlist("/opt/custom", os.Getenv("HOME"), nil))
	writeLaunchdFile(t, filepath.Join(dir, "flags.plist"), `<plist><dict>
		<key>Program</key><string>/Applications/Lantern Bin/lantern</string>
		<key>ProgramArguments</key><array><string>custom</string><string>--json</string><string>daemon</string></array>
		</dict></plist>`)
	_, err := Install(t.Context(), Options{})
	if err == nil || strings.Contains(err.Error(), "unrelated.plist") || strings.Contains(err.Error(), "help.plist") {
		t.Fatalf("wrong registration conflict: %v", err)
	}
	for _, want := range []string{other, "/org.legacy", "env.plist", "same-label.plist", "flags.plist"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("conflict missing %q: %v", want, err)
		}
	}
	if _, err := os.Stat(plistPath()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("refused install wrote the plist: %v", err)
	}
}

func TestLaunchdFailedStartLogTail(t *testing.T) {
	fakeLaunchd(t, launchctlStep{"bootstrap", "", nil}, launchctlStep{"print", "state = exited", nil})
	path := filepath.Join(logDir(), "lanternd.err.log")
	if tail := plistLogTail(); tail != "" {
		t.Fatalf("absent log: %q", tail)
	}
	writeLaunchdFile(t, path, strings.Repeat("x", 16<<10))
	if tail := plistLogTail(); len(tail) != 8<<10 {
		t.Fatalf("tail length: %d", len(tail))
	}
	writeLaunchdFile(t, path, strings.Repeat("line\n", 20)+"identity is locked\n")
	st, err := Install(t.Context(), Options{})
	if err != nil || st.Running || st.LogTail != strings.Repeat("line\n", 14)+"identity is locked" {
		t.Fatalf("failed start: %+v, %v", st, err)
	}
}
