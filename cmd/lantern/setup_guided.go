package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/term"

	"github.com/shx-dow/lantern-go/internal/daemon"
	"github.com/shx-dow/lantern-go/internal/service"
	"github.com/shx-dow/lantern-go/internal/storage"
	"github.com/shx-dow/lantern-go/pkg/lanternclient"
)

var (
	errSetupInputEnded          = errors.New("setup input ended before confirmation")
	errGuidedSettingsChanged    = errors.New("settings changed during setup, run lantern setup again")
	errGuidedStartupUnknown     = errors.New("cannot determine startup settings, run lantern service status")
	errGuidedStartupUnsupported = errors.New("startup at sign-in is unavailable on this platform")
	errGuidedNotRegistered      = errors.New("startup at sign-in is not registered. Run lantern setup and choose option 3 to register it, or run lantern daemon in a terminal")
)

var (
	setupStdinIsTerminal  = setupTerminalFile
	setupStdoutIsTerminal = setupTerminalFile
)

func setupTerminalFile(f *os.File) bool {
	return f != nil && term.IsTerminal(int(f.Fd()))
}

// runSetupCommand routes plain `lantern setup` in a terminal to the guide.
// Any flag, redirect, or leading global flag keeps the non-interactive flags
// contract, including when the owned-subcommand scan drops the leading flag.
func runSetupCommand(ctx context.Context, args []string, in, out *os.File) error {
	return runSetupCommandArgv(ctx, args, in, out, os.Args[1:])
}

func runSetupCommandArgv(ctx context.Context, args []string, in, out *os.File, argv []string) error {
	if shouldGuideSetup(argv, in, out) {
		return runGuidedSetup(ctx, in, out)
	}
	return runSetupContext(ctx, args, in, out)
}

func shouldGuideSetup(argv []string, in, out *os.File) bool {
	return len(argv) == 1 && argv[0] == "setup" &&
		setupStdinIsTerminal(in) && setupStdoutIsTerminal(out)
}

func runGuidedSetup(ctx context.Context, in io.Reader, out io.Writer) error {
	err := runGuidedSetupSession(ctx, in, out)
	if err != nil && ctx.Err() != nil &&
		(errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
		_ = writeLine(out, "Setup cancelled.")
	}
	return err
}

func runGuidedSetupSession(ctx context.Context, in io.Reader, out io.Writer) error {
	path, err := filepath.Abs(daemon.DefaultConfigPath())
	if err != nil {
		return err
	}
	release, err := lockSetup(ctx)
	if err != nil {
		return err
	}
	defer release()

	snap, err := loadGuidedConfigSnapshot(path)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	p := &guidedPrompter{ctx: ctx, reader: bufio.NewReader(in), out: out}
	if !snap.exists {
		return runGuidedFirst(p, snap)
	}
	return runGuidedRepeat(p, snap)
}

type guidedPrompter struct {
	ctx    context.Context
	reader *bufio.Reader
	out    io.Writer
}

func (p *guidedPrompter) prompt(label string) (string, error) {
	if err := p.ctx.Err(); err != nil {
		return "", err
	}
	if err := writeText(p.out, label); err != nil {
		return "", err
	}
	type result struct {
		line string
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		line, err := p.reader.ReadString('\n')
		ch <- result{line: line, err: err}
	}()
	select {
	case <-p.ctx.Done():
		return "", p.ctx.Err()
	case r := <-ch:
		if err := p.ctx.Err(); err != nil {
			return "", err
		}
		if r.err != nil {
			if errors.Is(r.err, io.EOF) {
				return "", errSetupInputEnded
			}
			return "", r.err
		}
		return strings.TrimRight(r.line, "\r\n"), nil
	}
}

func (p *guidedPrompter) confirm(label string, defaultYes bool) (bool, error) {
	for {
		raw, err := p.prompt(label)
		if err != nil {
			return false, err
		}
		switch strings.ToLower(strings.TrimSpace(raw)) {
		case "":
			return defaultYes, nil
		case "y", "yes":
			return true, nil
		case "n", "no":
			return false, nil
		default:
			if err := writeLine(p.out, "Please answer yes or no."); err != nil {
				return false, err
			}
		}
	}
}

func (p *guidedPrompter) askName(def string) (string, error) {
	for {
		raw, err := p.prompt(fmt.Sprintf("Device name [%s]: ", def))
		if err != nil {
			return "", err
		}
		if hasControlChars(raw) {
			if err := writeLine(p.out, "Enter a device name without control characters."); err != nil {
				return "", err
			}
			continue
		}
		name := strings.TrimSpace(raw)
		if name == "" {
			name = def
		}
		return name, nil
	}
}

func (p *guidedPrompter) promptFolders(label string) (string, error) {
	for {
		raw, err := p.prompt(label)
		if err != nil {
			return "", err
		}
		if hasControlChars(raw) {
			if err := writeLine(p.out, "Enter folder paths without control characters."); err != nil {
				return "", err
			}
			continue
		}
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return "", nil
		}
		if !hasEveryFolderSegment(trimmed) {
			if err := writeLine(p.out, "Enter a folder path between commas."); err != nil {
				return "", err
			}
			continue
		}
		return trimmed, nil
	}
}

func (p *guidedPrompter) noChanges() error {
	return writeLine(p.out, "No changes made.")
}

func (p *guidedPrompter) savedEdits(path string, startup guidedStartupState, foldersChanged bool) error {
	if err := writeLine(p.out, "Saved settings to %s.", path); err != nil {
		return err
	}
	if err := writeLine(p.out, "Restart the daemon to apply saved settings. Service flags can override them."); err != nil {
		return err
	}
	if foldersChanged {
		if err := writeLine(p.out, "Removed folders may still be shared until the daemon restarts."); err != nil {
			return err
		}
	}
	if err := writeLine(p.out, "%s", startup.restartInstruction()); err != nil {
		return err
	}
	if err := writeLine(p.out, "For a foreground daemon, press Ctrl+C in its terminal and rerun the same command."); err != nil {
		return err
	}
	if err := writeLine(p.out, "For a custom service, restart it with its service manager."); err != nil {
		return err
	}
	return writeLine(p.out, "Run lantern status to check the active name and lantern ls to check shared folders.")
}

func hasControlChars(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

func hasEveryFolderSegment(raw string) bool {
	for _, part := range strings.Split(raw, ",") {
		if strings.TrimSpace(part) == "" {
			return false
		}
	}
	return true
}

func normalizeFolderInput(raw string) ([]string, error) {
	dirs, err := normalizeSharedDirs(strings.Split(raw, ","))
	if err != nil {
		return nil, err
	}
	for _, dir := range dirs {
		if strings.Contains(dir, ",") {
			return nil, errors.New("choose a folder whose full path contains no commas")
		}
	}
	return dirs, nil
}

func formatFolderList(dirs []string) string {
	if len(dirs) == 0 {
		return "none"
	}
	return strings.Join(dirs, ", ")
}

func showFolders(out io.Writer, dirs []string) error {
	if _, err := fmt.Fprintln(out, "Folders to share:"); err != nil {
		return err
	}
	for _, dir := range dirs {
		if _, err := fmt.Fprintf(out, "  %s\n", dir); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintln(out, "Paired devices with read access can read files in these folders and their subfolders."); err != nil {
		return err
	}
	_, err := fmt.Fprintln(out, "If writes are already enabled, these folders may also accept writes.")
	return err
}

func writeLine(w io.Writer, format string, args ...any) error {
	_, err := fmt.Fprintf(w, format+"\n", args...)
	return err
}

func writeText(w io.Writer, text string) error {
	_, err := io.WriteString(w, text)
	return err
}

func runGuidedFirst(p *guidedPrompter, snap guidedConfigSnapshot) error {
	if err := writeLine(p.out, "Set up Lantern on this device"); err != nil {
		return err
	}
	name, err := p.askName(defaultDeviceName())
	if err != nil {
		return err
	}
	if err := writeLine(p.out, "To share files from this device, enter the full path to a folder. To read files from another device, press Enter to share nothing."); err != nil {
		return err
	}
	raw, err := p.promptFolders("Shared folders (comma-separated, Enter to skip): ")
	if err != nil {
		return err
	}
	var dirs []string
	if raw != "" {
		norm, err := normalizeFolderInput(raw)
		if err != nil {
			return err
		}
		if err := showFolders(p.out, norm); err != nil {
			return err
		}
		share, err := p.confirm("Share these folders? [y/N] ", false)
		if err != nil {
			return err
		}
		if share {
			dirs = norm
		}
	}
	if err := writeLine(p.out, "Setup registers Lantern to start at sign-in if it needs to install the service."); err != nil {
		return err
	}
	save, err := p.confirm("Save settings and start Lantern? [Y/n] ", true)
	if err != nil {
		return err
	}
	if !save {
		return writeLine(p.out, "Setup cancelled.")
	}
	if err := p.ctx.Err(); err != nil {
		return err
	}
	if err := snap.unchanged(); err != nil {
		return err
	}
	st, saved, err := ensureDaemonLocked(p.ctx, snap.path, name, dirs, len(dirs) > 0, true)
	if err != nil {
		if saved != nil {
			if !fileMatches(snap.path, saved) {
				return errGuidedSettingsChanged
			}
			if writeErr := writeLine(p.out, "Saved settings to %s.", snap.path); writeErr != nil {
				return writeErr
			}
		}
		return err
	}
	if saved != nil {
		if !fileMatches(snap.path, saved) {
			return errGuidedSettingsChanged
		}
	} else {
		if err := snap.unchanged(); err != nil {
			return err
		}
		if err := daemon.WriteConfigFile(snap.path, daemon.ConfigFile{DeviceName: name, SharedDirs: dirs}); err != nil {
			return err
		}
	}
	if err := writeLine(p.out, "Saved settings to %s.", snap.path); err != nil {
		return err
	}
	return writeGuidedReady(p.out, st)
}

func fileMatches(path string, want []byte) bool {
	data, err := os.ReadFile(path)
	return err == nil && bytes.Equal(data, want)
}

func runGuidedRepeat(p *guidedPrompter, snap guidedConfigSnapshot) error {
	startup := inspectGuidedStartup(p.ctx)
	if err := writeLine(p.out, "Saved settings: %s", snap.path); err != nil {
		return err
	}
	currentName := snap.cfg.DeviceName
	if currentName == "" {
		currentName = defaultDeviceName()
	}
	if err := writeLine(p.out, "Device name: %s", currentName); err != nil {
		return err
	}
	if err := writeLine(p.out, "Shared folders: %s", formatFolderList(snap.cfg.SharedDirs)); err != nil {
		return err
	}
	if err := writeLine(p.out, "Start at sign-in: %s", startup.label()); err != nil {
		return err
	}
	if err := writeLine(p.out, "Choose an action:\n  1  Change device name\n  2  Change shared folders\n  3  Change startup at sign-in\n  4  Start Lantern and check readiness"); err != nil {
		return err
	}
	for {
		choice, err := p.prompt("Press Enter to finish without changes, or enter a number: ")
		if err != nil {
			return err
		}
		switch strings.TrimSpace(choice) {
		case "":
			return p.noChanges()
		case "1":
			return p.changeName(snap, currentName, startup)
		case "2":
			return p.changeFolders(snap, startup)
		case "3":
			return p.changeStartup(snap, startup)
		case "4":
			return p.startAndCheck(snap)
		default:
			if err := writeLine(p.out, "Choose 1, 2, 3 or 4, or press Enter to finish."); err != nil {
				return err
			}
		}
	}
}

func (p *guidedPrompter) changeName(snap guidedConfigSnapshot, current string, startup guidedStartupState) error {
	name, err := p.askName(current)
	if err != nil {
		return err
	}
	ok, err := p.confirm("Save this device name? [y/N] ", false)
	if err != nil {
		return err
	}
	if !ok || name == current {
		return p.noChanges()
	}
	if err := snap.writeEdit(p.ctx, func(doc map[string]json.RawMessage) error {
		return setConfigString(doc, "device_name", name)
	}); err != nil {
		return err
	}
	return p.savedEdits(snap.path, startup, false)
}

func (p *guidedPrompter) changeFolders(snap guidedConfigSnapshot, startup guidedStartupState) error {
	raw, err := p.promptFolders("Shared folders (comma-separated, Enter to stop sharing all folders): ")
	if err != nil {
		return err
	}
	var newDirs []string
	if raw == "" {
		ok, err := p.confirm("Stop sharing all folders? [y/N] ", false)
		if err != nil {
			return err
		}
		if !ok || len(snap.cfg.SharedDirs) == 0 {
			return p.noChanges()
		}
	} else {
		norm, err := normalizeFolderInput(raw)
		if err != nil {
			return err
		}
		if err := showFolders(p.out, norm); err != nil {
			return err
		}
		share, err := p.confirm("Share these folders? [y/N] ", false)
		if err != nil {
			return err
		}
		if !share || slices.Equal(norm, snap.cfg.SharedDirs) {
			return p.noChanges()
		}
		newDirs = norm
	}
	if err := p.ctx.Err(); err != nil {
		return err
	}
	if err := snap.unchanged(); err != nil {
		return err
	}
	if len(newDirs) > 0 {
		if _, err := prepareSharedDirs(newDirs); err != nil {
			return err
		}
	}
	if err := snap.writeEdit(p.ctx, func(doc map[string]json.RawMessage) error {
		return setConfigSharedDirs(doc, newDirs)
	}); err != nil {
		return err
	}
	return p.savedEdits(snap.path, startup, true)
}

func (p *guidedPrompter) changeStartup(snap guidedConfigSnapshot, startup guidedStartupState) error {
	if startup.err != nil {
		return errGuidedStartupUnknown
	}
	if !startup.status.Supported {
		return errGuidedStartupUnsupported
	}
	if startup.status.Installed {
		if err := writeLine(p.out, "Removing the startup registration may stop Lantern and removes any custom service flags."); err != nil {
			return err
		}
		ok, err := p.confirm("Remove the startup registration? [y/N] ", false)
		if err != nil {
			return err
		}
		if !ok {
			return p.noChanges()
		}
		if err := p.ctx.Err(); err != nil {
			return err
		}
		if err := snap.unchanged(); err != nil {
			return err
		}
		if err := recheckGuidedStartup(p.ctx, true); err != nil {
			return err
		}
		removed, err := setupServiceUninstall(p.ctx)
		if err != nil {
			return err
		}
		if !removed {
			return errGuidedSettingsChanged
		}
		return writeLine(p.out, "Startup registration removed.")
	}
	ok, err := p.confirm("Register Lantern to start at sign-in? This may start it now. [y/N] ", false)
	if err != nil {
		return err
	}
	if !ok {
		return p.noChanges()
	}
	if err := p.ctx.Err(); err != nil {
		return err
	}
	if err := snap.unchanged(); err != nil {
		return err
	}
	if err := recheckGuidedStartup(p.ctx, false); err != nil {
		return err
	}
	if _, err := setupServiceInstall(p.ctx, service.Options{DaemonArgs: []string{"--config=" + snap.path}}); err != nil {
		return err
	}
	return writeLine(p.out, "Startup registered. Run lantern service status to check the service.")
}

func (p *guidedPrompter) startAndCheck(snap guidedConfigSnapshot) error {
	if err := p.ctx.Err(); err != nil {
		return err
	}
	if err := snap.unchanged(); err != nil {
		return err
	}
	st, _, err := ensureDaemonLocked(p.ctx, snap.path, "", nil, false, false)
	if err != nil {
		return err
	}
	return writeGuidedReady(p.out, st)
}

func writeGuidedReady(out io.Writer, st lanternclient.Status) error {
	if err := writeLine(out, "Lantern is ready."); err != nil {
		return err
	}
	if err := writeLine(out, "Active device name: %s", st.DeviceName); err != nil {
		return err
	}
	shared := "unknown"
	if st.SharedDirs != nil {
		shared = formatFolderList(st.SharedDirs)
	}
	if err := writeLine(out, "Active shared folders: %s", shared); err != nil {
		return err
	}
	switch {
	case st.SharedDirs == nil:
		return writeLine(out, "Check what this device shares with lantern ls before pairing.")
	case len(st.SharedDirs) == 0:
		return writeLine(out, "On the device with your files, run lantern setup and share a folder, then run lantern pair.\nHere, run lantern pair - and paste the invitation when prompted.")
	default:
		return writeLine(out, "Run lantern pair to connect another device.\nOn the other device, run lantern setup, then lantern pair - to paste the invitation.")
	}
}

type guidedStartupState struct {
	status service.Status
	err    error
}

func inspectGuidedStartup(ctx context.Context) guidedStartupState {
	st, err := setupServiceInspect(ctx)
	return guidedStartupState{status: st, err: err}
}

func (s guidedStartupState) label() string {
	switch {
	case s.err != nil:
		return "unknown"
	case !s.status.Supported:
		return "unsupported"
	case s.status.Installed:
		return "registered"
	default:
		return "not registered"
	}
}

func (s guidedStartupState) restartInstruction() string {
	if s.err == nil && s.status.Supported && s.status.Installed {
		switch s.status.Platform {
		case "systemd":
			return "For the Linux user service, run systemctl --user restart lanternd.service."
		case "launchd":
			return "For the loaded macOS LaunchAgent, run launchctl kickstart -k gui/$(id -u)/com.lantern.lanternd."
		case "windows-startup":
			return "For Windows startup, save your work, sign out and sign back in."
		}
	}
	return "Check lantern service status to identify how Lantern starts."
}

func recheckGuidedStartup(ctx context.Context, wantInstalled bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	st, err := setupServiceInspect(ctx)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		return errGuidedStartupUnknown
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if !st.Supported {
		return errGuidedStartupUnsupported
	}
	if st.Installed != wantInstalled {
		return errGuidedSettingsChanged
	}
	return nil
}

type guidedConfigSnapshot struct {
	path   string
	exists bool
	raw    []byte
	doc    map[string]json.RawMessage
	cfg    daemon.ConfigFile
}

func loadGuidedConfigSnapshot(path string) (guidedConfigSnapshot, error) {
	snap := guidedConfigSnapshot{path: path}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return snap, nil
	}
	if err != nil {
		return snap, fmt.Errorf("read config: %w", err)
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(data, &doc); err != nil {
		return snap, fmt.Errorf("parse config %s: %w", path, err)
	}
	if doc == nil {
		return snap, fmt.Errorf("parse config %s: expected a JSON object", path)
	}
	if err := validateConfigKeys(doc); err != nil {
		return snap, err
	}
	cfg := daemon.ConfigFile{}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return snap, fmt.Errorf("parse config %s: %w", path, err)
	}
	snap.exists = true
	snap.raw = data
	snap.doc = doc
	snap.cfg = cfg
	return snap, nil
}

func (s guidedConfigSnapshot) unchanged() error {
	data, err := os.ReadFile(s.path)
	if !s.exists {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read config: %w", err)
		}
		return errGuidedSettingsChanged
	}
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return errGuidedSettingsChanged
		}
		return fmt.Errorf("read config: %w", err)
	}
	if !bytes.Equal(data, s.raw) {
		return errGuidedSettingsChanged
	}
	return nil
}

func (s guidedConfigSnapshot) writeEdit(ctx context.Context, edit func(map[string]json.RawMessage) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := s.unchanged(); err != nil {
		return err
	}
	doc := make(map[string]json.RawMessage, len(s.doc)+1)
	for key, value := range s.doc {
		doc[key] = value
	}
	if err := edit(doc); err != nil {
		return err
	}
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return fmt.Errorf("encode config: %w", err)
	}
	data = append(data, '\n')
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return fmt.Errorf("create config directory: %w", err)
	}
	if err := storage.WritePrivateFile(s.path, data); err != nil {
		return fmt.Errorf("write config: %w", err)
	}
	return nil
}

// canonicalConfigKey reports whether key is one of the daemon's JSON config
// tags, ignoring letter case but not underscores. Keys such as deviceName or
// shared__dirs are not tags and must be left untouched.
func canonicalConfigKey(key string) (string, bool) {
	for _, tag := range []string{
		"addr",
		"p2p_port",
		"data_dir",
		"device_name",
		"shared_dirs",
		"bootstrap_peers",
		"relay_addrs",
		"peer_addrs",
		"lan_only",
		"default_ttl_seconds",
	} {
		if strings.EqualFold(key, tag) {
			return tag, true
		}
	}
	return "", false
}

func validateConfigKeys(doc map[string]json.RawMessage) error {
	seen := map[string]string{}
	for key := range doc {
		canonical, ok := canonicalConfigKey(key)
		if !ok {
			continue
		}
		if previous, exists := seen[canonical]; exists && previous != key {
			return fmt.Errorf("config contains conflicting spellings of %s", canonical)
		}
		seen[canonical] = key
	}
	return nil
}

func removeConfigKeyVariants(doc map[string]json.RawMessage, canonical string) {
	for key := range doc {
		if strings.EqualFold(key, canonical) {
			delete(doc, key)
		}
	}
}

func setConfigString(doc map[string]json.RawMessage, key, value string) error {
	removeConfigKeyVariants(doc, key)
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	doc[key] = raw
	return nil
}

func setConfigSharedDirs(doc map[string]json.RawMessage, dirs []string) error {
	removeConfigKeyVariants(doc, "shared_dirs")
	if len(dirs) == 0 {
		return nil
	}
	raw, err := json.Marshal(dirs)
	if err != nil {
		return err
	}
	doc["shared_dirs"] = raw
	return nil
}
