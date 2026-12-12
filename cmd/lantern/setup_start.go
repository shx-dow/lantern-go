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

func ensureDaemon(ctx context.Context, configPath, name, dirs string) (lanternclient.Status, error) {
	var st lanternclient.Status
	configPath, err := filepath.Abs(configPath)
	if err != nil {
		return st, err
	}
	// Serialize setup on this account: different config files can still
	// target the same per-user registration.
	lockDir := paths.Config()
	if err := os.MkdirAll(lockDir, 0o700); err != nil {
		return st, err
	}
	lock := flock.New(filepath.Join(lockDir, ".setup.lock"))
	lockCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	locked, err := lock.TryLockContext(lockCtx, 100*time.Millisecond)
	if err != nil {
		return st, fmt.Errorf("acquire setup lock: %w", err)
	}
	if !locked {
		return st, errors.New("another Lantern setup is in progress")
	}
	defer lock.Close()

	_, err = os.Stat(configPath)
	fresh := errors.Is(err, os.ErrNotExist)
	if err != nil && !fresh {
		return st, err
	}
	cfg, err := daemon.LoadConfigFile(configPath)
	if err != nil {
		return st, err
	}
	if fresh {
		cfg.DeviceName = name
		if name == "" {
			cfg.DeviceName = defaultDeviceName()
		}
		if dirs != "" {
			cfg.SharedDirs, err = prepareSharedDirs(daemon.SplitCSV(dirs))
			if err != nil {
				return st, err
			}
		}
	} else {
		roots, err := configuredSetupDirs(dirs)
		if err != nil {
			return st, err
		}
		if (name != "" && name != daemon.Resolve(cfg, daemon.Flags{}).DeviceName) ||
			(dirs != "" && !slices.Equal(roots, cfg.SharedDirs)) {
			return st, fmt.Errorf("requested settings differ from %s; update the existing configuration explicitly", configPath)
		}
	}

	resolved := daemon.Resolve(cfg, daemon.Flags{})
	addr := resolved.Addr
	base := "http://" + addr
	_, port, err := net.SplitHostPort(addr)
	portNumber, portErr := strconv.ParseUint(port, 10, 16)
	if err != nil || portErr != nil || portNumber == 0 || !lanternclient.IsLoopbackURL(base) {
		return st, errors.New("setup requires a fixed loopback daemon address")
	}
	stateDir := cfg.DataDir
	if stateDir == "" {
		stateDir = paths.Data()
	}
	if !filepath.IsAbs(stateDir) {
		return st, errors.New("setup requires an absolute daemon data directory")
	}
	probe := func(ctx context.Context) (lanternclient.Status, error) {
		// Read on each attempt because startup can create the token.
		token, err := os.ReadFile(daemon.TokenPath(stateDir))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return st, err
		}
		bearer := strings.TrimSpace(string(token))
		got, err := lanternclient.New(base, bearer).StatusContext(ctx)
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
			((fresh || dirs != "") && !slices.Equal(got.SharedDirs, cfg.SharedDirs)) {
			return st, errors.New("running daemon does not match the requested device name or shared directories")
		}
		return got, err
	}

	probeCtx, cancel := context.WithTimeout(ctx, time.Second)
	st, err = probe(probeCtx)
	cancel()
	if err == nil {
		return st, nil
	}
	// A responding but misconfigured daemon needs operator attention. Only a
	// refused connection indicates that it is safe to attempt a service start.
	if !connectionRefused(err) {
		return st, err
	}

	registration, err := service.Inspect(ctx)
	if err != nil {
		return st, err
	}
	if fresh && registration.Installed {
		return st, fmt.Errorf("service already registered at %s; select its existing configuration", registration.UnitPath)
	}
	if fresh {
		if err := daemon.WriteConfigFile(configPath, cfg); err != nil {
			return st, err
		}
	}

	if registration.Installed {
		err = service.Start(ctx)
	} else {
		registration, err = service.Install(ctx, service.Options{DaemonArgs: []string{"--config=" + configPath}})
		if err == nil && registration.Platform == "windows-startup" {
			err = service.Start(ctx)
		}
	}
	if err != nil {
		return st, err
	}

	waitCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	ticker := time.NewTicker(150 * time.Millisecond)
	defer ticker.Stop()
	for {
		st, err = probe(waitCtx)
		var apiErr *lanternclient.APIError
		if err == nil || (!connectionRefused(err) && !(errors.As(err, &apiErr) && apiErr.Code == http.StatusUnauthorized)) {
			return st, err
		}
		select {
		case <-waitCtx.Done():
			return st, fmt.Errorf("daemon did not become ready at %s; check lantern service status and lantern doctor: %w", base, err)
		case <-ticker.C:
		}
	}
}

func configuredSetupDirs(value string) ([]string, error) {
	var result []string
	for _, dir := range daemon.SplitCSV(value) {
		abs, err := filepath.Abs(expandHome(dir))
		if err != nil {
			return nil, err
		}
		if !slices.Contains(result, abs) {
			result = append(result, abs)
		}
	}
	return result, nil
}

func connectionRefused(err error) bool {
	// Winsock reports WSAECONNREFUSED as errno 10061.
	return errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.Errno(10061))
}
