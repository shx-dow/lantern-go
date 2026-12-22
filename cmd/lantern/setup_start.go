package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/gofrs/flock"
	"time"

	"github.com/shx-dow/lantern-go/internal/daemon"
	"github.com/shx-dow/lantern-go/internal/paths"
	"github.com/shx-dow/lantern-go/internal/service"
	"github.com/shx-dow/lantern-go/pkg/lanternclient"
)

// setupResult is the JSON response read by both setup callers and onboard over SSH.
type setupResult struct {
	Daemon    *lanternclient.Status `json:"daemon,omitempty"`
	Ready     bool                  `json:"daemon_ready"`
	Error     string                `json:"error,omitempty"`
	ErrorCode string                `json:"error_code,omitempty"`
}

func reportSetup(out io.Writer, jsonOut bool, ensure func() (lanternclient.Status, error)) error {
	st, err := ensure()
	if jsonOut {
		result := setupResult{Ready: err == nil}
		if err != nil {
			result.ErrorCode = "setup_failed"
			result.Error = err.Error()
		} else {
			result.Daemon = &st
		}
		if encodeErr := json.NewEncoder(out).Encode(result); encodeErr != nil {
			return encodeErr
		}
		if err != nil {
			return errSilent
		}
	} else if err == nil {
		fmt.Fprintf(out, "Lantern is ready on %s (%s) at %s\n", st.DeviceName, st.PeerID, st.HTTPAddr)
		for _, root := range st.SharedDirs {
			fmt.Fprintf(out, "  sharing %s\n", root)
		}
	}
	return err
}

// These wrappers keep the setup tests isolated from the real per-user service
// registration and from any daemon that happens to be listening.
var (
	setupServiceInspect   = service.Inspect
	setupServiceStart     = service.Start
	setupServiceInstall   = service.Install
	setupServiceUninstall = service.Uninstall
	setupStatusProbe      = func(ctx context.Context, base, bearer string) (lanternclient.Status, error) {
		return lanternclient.New(base, bearer).StatusContext(ctx)
	}
)

func lockSetup(ctx context.Context) (func(), error) {
	// Serialize setup on this account: different config files can still
	// target the same per-user registration.
	lockDir := paths.Config()
	if err := os.MkdirAll(lockDir, 0o700); err != nil {
		return nil, err
	}
	lock := flock.New(filepath.Join(lockDir, ".setup.lock"))
	lockCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	locked, err := lock.TryLockContext(lockCtx, 100*time.Millisecond)
	if err != nil {
		_ = lock.Close()
		return nil, fmt.Errorf("acquire setup lock: %w", err)
	}
	if !locked {
		_ = lock.Close()
		return nil, errors.New("another Lantern setup is in progress")
	}
	return func() { _ = lock.Close() }, nil
}

func ensureDaemon(ctx context.Context, configPath, name, dirs string) (lanternclient.Status, error) {
	release, err := lockSetup(ctx)
	if err != nil {
		return lanternclient.Status{}, err
	}
	defer release()
	rootsSet := dirs != ""
	var roots []string
	if rootsSet {
		roots = daemon.SplitCSV(dirs)
	}
	st, _, err := ensureDaemonLocked(ctx, configPath, name, roots, rootsSet, true)
	return st, err
}

// ensureDaemonLocked ensures the daemon is running. When it writes a fresh
// config, it returns the bytes written so callers can verify the save was
// theirs rather than another writer's. roots are already-separated paths and
// are never re-split as CSV.
func ensureDaemonLocked(ctx context.Context, configPath, name string, roots []string, rootsSet, allowInstall bool) (lanternclient.Status, []byte, error) {
	var st lanternclient.Status
	configPath, err := filepath.Abs(configPath)
	if err != nil {
		return st, nil, err
	}
	_, err = os.Stat(configPath)
	fresh := errors.Is(err, os.ErrNotExist)
	if err != nil && !fresh {
		return st, nil, err
	}
	cfg, err := daemon.LoadConfigFile(configPath)
	if err != nil {
		return st, nil, err
	}
	if fresh {
		cfg.DeviceName = name
		if name == "" {
			cfg.DeviceName = defaultDeviceName()
		}
		if rootsSet {
			cfg.SharedDirs, err = prepareSharedDirs(roots)
			if err != nil {
				return st, nil, err
			}
		}
	} else {
		if rootsSet {
			roots, err = normalizeSharedDirs(roots)
			if err != nil {
				return st, nil, err
			}
		}
		if (name != "" && name != daemon.Resolve(cfg, daemon.Flags{}).DeviceName) ||
			(rootsSet && !slices.Equal(roots, cfg.SharedDirs)) {
			return st, nil, fmt.Errorf("requested settings differ from %s; update the existing configuration explicitly", configPath)
		}
	}

	resolved := daemon.Resolve(cfg, daemon.Flags{})
	addr := resolved.Addr
	base := "http://" + addr
	_, port, err := net.SplitHostPort(addr)
	portNumber, portErr := strconv.ParseUint(port, 10, 16)
	if err != nil || portErr != nil || portNumber == 0 || !lanternclient.IsLoopbackURL(base) {
		return st, nil, errors.New("setup requires a fixed loopback daemon address")
	}
	stateDir := cfg.DataDir
	if stateDir == "" {
		stateDir = paths.Data()
	}
	if !filepath.IsAbs(stateDir) {
		return st, nil, errors.New("setup requires an absolute daemon data directory")
	}
	probe := func(ctx context.Context) (lanternclient.Status, error) {
		// Read on each attempt because startup can create the token.
		token, err := os.ReadFile(daemon.TokenPath(stateDir))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return st, err
		}
		bearer := strings.TrimSpace(string(token))
		got, err := setupStatusProbe(ctx, base, bearer)
		if err != nil {
			return got, err
		}
		if bearer == "" {
			return st, errors.New("running daemon has no token in the selected state directory")
		}
		if got.PeerID == "" || filepath.Clean(got.StateDir) != filepath.Clean(stateDir) {
			return st, errors.New("running daemon does not use the selected state directory")
		}
		if ((fresh || name != "") && got.DeviceName != resolved.DeviceName) ||
			((fresh || rootsSet) && !slices.Equal(got.SharedDirs, cfg.SharedDirs)) {
			return st, errors.New("running daemon does not match the requested device name or shared directories")
		}
		return got, err
	}

	probeCtx, cancel := context.WithTimeout(ctx, time.Second)
	st, err = probe(probeCtx)
	cancel()
	if err == nil {
		return st, nil, nil
	}
	// A responding but misconfigured daemon needs operator attention. Only a
	// refused connection indicates that it is safe to attempt a service start.
	if !connectionRefused(err) {
		return st, nil, err
	}

	registration, err := setupServiceInspect(ctx)
	if err != nil {
		return st, nil, err
	}
	if fresh && registration.Installed {
		return st, nil, fmt.Errorf("service already registered at %s; select its existing configuration", registration.UnitPath)
	}
	if !registration.Installed && !allowInstall {
		return st, nil, errGuidedNotRegistered
	}
	var saved []byte
	if fresh {
		// A concurrent writer may have created the config while the probe or
		// service inspection was running. Never overwrite an unrelated file.
		if _, statErr := os.Stat(configPath); statErr == nil {
			return st, nil, errGuidedSettingsChanged
		} else if !errors.Is(statErr, os.ErrNotExist) {
			return st, nil, statErr
		}
		if err := daemon.WriteConfigFile(configPath, cfg); err != nil {
			return st, nil, err
		}
		saved, err = os.ReadFile(configPath)
		if err != nil {
			return st, nil, err
		}
	}

	if registration.Installed {
		err = setupServiceStart(ctx)
	} else {
		registration, err = setupServiceInstall(ctx, service.Options{DaemonArgs: []string{"--config=" + configPath}})
		if err == nil && registration.Platform == "windows-startup" {
			err = setupServiceStart(ctx)
		}
	}
	if err != nil {
		return st, saved, err
	}

	waitCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	ticker := time.NewTicker(150 * time.Millisecond)
	defer ticker.Stop()
	for {
		st, err = probe(waitCtx)
		var apiErr *lanternclient.APIError
		if err == nil || (!connectionRefused(err) && !(errors.As(err, &apiErr) && apiErr.Code == http.StatusUnauthorized)) {
			return st, saved, err
		}
		select {
		case <-waitCtx.Done():
			return st, saved, fmt.Errorf("daemon did not become ready at %s; check lantern service status and lantern doctor: %w", base, err)
		case <-ticker.C:
		}
	}
}

func connectionRefused(err error) bool {
	// Winsock reports WSAECONNREFUSED as errno 10061.
	return errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.Errno(10061))
}
