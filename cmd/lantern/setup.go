package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/shx-dow/lantern-go/internal/daemon"
	"github.com/shx-dow/lantern-go/internal/daemonapp"
	"github.com/shx-dow/lantern-go/pkg/lanternclient"
)

// setupUsage is the help text for `lantern setup`.
const setupUsage = `lantern setup [flags]

Run lantern setup in a terminal to choose a device name and optional shared
folders. The first run starts the service and checks the local API. Run it
again to review saved settings, edit them or manage startup.

With flags or redirected input or output, setup skips the guide. By default
it starts or reuses the daemon and checks readiness. A new configuration
uses the hostname and shares no folders unless you specify them.

Flags:
  --config FILE        config file (default: the per-user lanternd.json)
  --device-name NAME   name other devices see (default: this machine's hostname)
  --shared-dirs DIRS   comma-separated directories to share
  --json               machine-readable readiness result
  --config-only        prompt and write config without starting the daemon
  --start=false        same as --config-only
  --force              update the name and shared directories with --config-only

With --config-only, the default shared directory is ~/Share. Run
"lantern service install" separately to register and start the daemon.
`

func runSetup(args []string, in io.Reader, out io.Writer) error {
	return runSetupContext(context.Background(), args, in, out)
}

func runSetupContext(ctx context.Context, args []string, in io.Reader, out io.Writer) error {
	flags := flag.NewFlagSet("setup", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	configPath := flags.String("config", "", "config file to write")
	deviceName := flags.String("device-name", "", "name other devices see")
	sharedDirs := flags.String("shared-dirs", "", "comma-separated directories to share")
	configOnly := flags.Bool("config-only", false, "write config without starting the daemon")
	start := flags.Bool("start", true, "start and check the per-user daemon")
	jsonOut := flags.Bool("json", false, "report the readiness result as JSON")
	force := flags.Bool("force", false, "update the name and shared directories in an existing config")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() > 0 {
		return errors.New("unexpected argument; see lantern help setup")
	}

	defaultPath := daemon.DefaultConfigPath()
	path := defaultPath
	if *configPath != "" {
		abs, err := filepath.Abs(*configPath)
		if err != nil {
			return err
		}
		path = abs
	}
	if *start && !*configOnly {
		return reportSetup(out, *jsonOut, func() (lanternclient.Status, error) {
			if *force {
				return lanternclient.Status{}, errors.New("--force requires --config-only")
			}
			return ensureDaemon(ctx, path, strings.TrimSpace(*deviceName), strings.TrimSpace(*sharedDirs))
		})
	}
	if *jsonOut {
		return errors.New("--json requires daemon startup")
	}
	if !*force {
		if _, err := os.Stat(path); err == nil {
			return fmt.Errorf("config already exists at %s\n"+
				"  re-run with --config-only --force to change the name or shared directories, or edit it directly", path)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}

	// --force changes the name and shared directories; every other setting in
	// the existing file (fixed p2p port, static peers, LAN mode, and so on) is
	// preserved. Replacing the whole file would silently drop them.
	cfg := daemon.ConfigFile{}
	if *force {
		existing, err := daemon.LoadConfigFile(path)
		if err != nil {
			return fmt.Errorf("%w\n  Back up %s privately, repair the JSON in the original file, then rerun setup.", err, path)
		}
		cfg = existing
	}

	reader := bufio.NewReader(in)

	name := strings.TrimSpace(*deviceName)
	if name == "" {
		def := defaultDeviceName()
		if cfg.DeviceName != "" {
			def = cfg.DeviceName
		}
		answer, err := ask(reader, out, fmt.Sprintf("Device name [%s]: ", def))
		if err != nil {
			return err
		}
		if answer == "" {
			answer = def
		}
		name = answer
	}

	roots := daemon.SplitCSV(*sharedDirs)
	if strings.TrimSpace(*sharedDirs) == "" {
		roots = cfg.SharedDirs
		if len(roots) == 0 {
			dir, err := defaultSharedDir()
			if err != nil {
				return err
			}
			roots = []string{dir}
		}
		answer, err := ask(reader, out, fmt.Sprintf("Shared directories [%s]: ", strings.Join(roots, ",")))
		if err != nil {
			return err
		}
		if answer != "" {
			roots = daemon.SplitCSV(answer)
		}
	}

	dirs, err := prepareSharedDirs(roots)
	if err != nil {
		return err
	}

	cfg.DeviceName = name
	cfg.SharedDirs = dirs
	if err := daemon.WriteConfigFile(path, cfg); err != nil {
		return err
	}

	fmt.Fprintf(out, "\nwrote %s\n  device name: %s\n  shared dirs: %s\n", path, name, strings.Join(dirs, ", "))

	var configArg string
	if path != defaultPath {
		configArg = " --config " + daemonapp.ShellQuote(path)
	}
	fmt.Fprintf(out, `
Next:
  lantern service install%s
      install and start the per-user service; it reads this config
  lantern doctor
      check the setup from another terminal

For a one-off foreground run, use: lantern daemon%s

Paired devices can read these directories. Writes stay off: start the daemon
with --allow-writes and --writable-dirs DIR to allow them. Write access is
deliberately not saved in the config file.
`, configArg, configArg)
	return nil
}

// ask writes a prompt and reads one line. A closed input is not an error: it
// means the caller is not interactive, and every question has a default.
func ask(r *bufio.Reader, out io.Writer, prompt string) (string, error) {
	if _, err := fmt.Fprint(out, prompt); err != nil {
		return "", err
	}
	line, err := r.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	return strings.TrimSpace(line), nil
}

func defaultDeviceName() string {
	if name, err := os.Hostname(); err == nil && strings.TrimSpace(name) != "" {
		return strings.TrimSpace(name)
	}
	return "lantern"
}

func defaultSharedDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "", errors.New("cannot find the home directory; pass --shared-dirs")
	}
	return filepath.Join(home, "Share"), nil
}

// normalizeSharedDirs expands, cleans, and de-duplicates shared directories
// without creating them. Absolute paths are written to the config because the
// daemon does not expand "~" and may run from a different working directory.
func normalizeSharedDirs(roots []string) ([]string, error) {
	var dirs []string
	seen := map[string]bool{}
	for _, raw := range roots {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		abs, err := filepath.Abs(expandHome(raw))
		if err != nil {
			return nil, fmt.Errorf("shared directory %s: %w", raw, err)
		}
		abs = filepath.Clean(abs)
		if seen[abs] {
			continue
		}
		seen[abs] = true
		dirs = append(dirs, abs)
	}
	return dirs, nil
}

// prepareSharedDirs expands, cleans, de-duplicates, and creates the directories
// the device will share.
func prepareSharedDirs(roots []string) ([]string, error) {
	dirs, err := normalizeSharedDirs(roots)
	if err != nil {
		return nil, err
	}
	if len(dirs) == 0 {
		return nil, errors.New("setup needs at least one shared directory")
	}
	for _, abs := range dirs {
		if err := os.MkdirAll(abs, 0o755); err != nil {
			return nil, fmt.Errorf("shared directory %s: %w", abs, err)
		}
	}
	return dirs, nil
}

// expandHome expands a leading "~" because the daemon treats a shared directory
// as a path, not as a shell word.
func expandHome(p string) string {
	if p != "~" && !strings.HasPrefix(p, "~/") && !strings.HasPrefix(p, `~\`) {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return p
	}
	if p == "~" {
		return home
	}
	return filepath.Join(home, p[2:])
}
