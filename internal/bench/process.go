package bench

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ProcessSpec is everything the harness needs to start one daemon process.
// The launcher seam exists so unit tests can substitute an in-process fake
// without ever spawning the real product binary.
type ProcessSpec struct {
	Binary string
	Args   []string
	Env    []string
	Dir    string
	Stdout io.Writer
	Stderr io.Writer
}

// Process is a running child process.
type Process interface {
	PID() int
	Wait() error
	Kill() error
}

// Launcher starts a child process.
type Launcher interface {
	Start(spec ProcessSpec) (Process, error)
}

type execLauncher struct{}

func (execLauncher) Start(spec ProcessSpec) (Process, error) {
	cmd := exec.Command(spec.Binary, spec.Args...)
	cmd.Dir = spec.Dir
	cmd.Env = spec.Env
	cmd.Stdout = spec.Stdout
	cmd.Stderr = spec.Stderr
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &execProcess{cmd: cmd}, nil
}

type execProcess struct {
	cmd *exec.Cmd
}

func (p *execProcess) PID() int { return p.cmd.Process.Pid }

func (p *execProcess) Wait() error { return p.cmd.Wait() }

func (p *execProcess) Kill() error {
	err := p.cmd.Process.Kill()
	if errors.Is(err, os.ErrProcessDone) {
		return nil
	}
	return err
}

const logTailSize = 16 << 10
const listeningMarker = "lantern daemon listening on http://"

// logSink keeps the failure tail in memory and writes the full stream to disk.
type logSink struct {
	mu   sync.Mutex
	buf  [logTailSize]byte
	size int
	addr string
	file *os.File
}

func newLogSink(path string) (*logSink, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open daemon log %s: %w", path, err)
	}
	return &logSink{file: f}, nil
}

func (s *logSink) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	// Scan before eviction, even when a single write exceeds the entire tail.
	for remaining := p; len(remaining) > 0; {
		n := min(len(remaining), logTailSize/2)
		keep := min(s.size, logTailSize-n)
		copy(s.buf[:keep], s.buf[s.size-keep:s.size])
		copy(s.buf[keep:], remaining[:n])
		s.size = keep + n
		remaining = remaining[n:]
		if s.addr == "" {
			// Include enough overlap for a split marker and loopback host:port.
			window := s.buf[max(0, keep-128):s.size]
			for {
				i := bytes.Index(window, []byte(listeningMarker))
				if i < 0 {
					break
				}
				rest := window[i+len(listeningMarker):]
				end := bytes.IndexAny(rest, " \t\r\n")
				if end < 0 {
					break
				}
				if addr := parseListeningAddr(string(window[i : i+len(listeningMarker)+end])); addr != "" {
					s.addr = addr
					break
				}
				window = rest[end:]
			}
		}
	}
	if s.file != nil {
		if _, err := s.file.Write(p); err != nil {
			return len(p), nil
		}
	}
	return len(p), nil
}

func (s *logSink) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return string(s.buf[:s.size])
}

func (s *logSink) listeningAddr() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.addr
}

func (s *logSink) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.file == nil {
		return nil
	}
	err := s.file.Close()
	s.file = nil
	return err
}

type nodeProfile struct {
	Root         string
	DataDir      string
	ConfigPath   string
	Token        string
	Home         string
	AppData      string
	LocalAppData string
	XDGConfig    string
	XDGData      string
	XDGCache     string
	Temp         string
	WorkDir      string
	LogPath      string
}

func createProfile(root, name string) (*nodeProfile, error) {
	root = filepath.Join(root, name)
	p := &nodeProfile{
		Root:         root,
		DataDir:      filepath.Join(root, "data"),
		ConfigPath:   filepath.Join(root, "config", "lanternd.json"),
		Home:         filepath.Join(root, "home"),
		AppData:      filepath.Join(root, "appdata"),
		LocalAppData: filepath.Join(root, "localappdata"),
		XDGConfig:    filepath.Join(root, "xdg", "config"),
		XDGData:      filepath.Join(root, "xdg", "data"),
		XDGCache:     filepath.Join(root, "xdg", "cache"),
		Temp:         filepath.Join(root, "tmp"),
		WorkDir:      filepath.Join(root, "work"),
		LogPath:      filepath.Join(root, "logs", "daemon.log"),
	}
	for _, dir := range []string{
		p.Root, p.DataDir, filepath.Dir(p.ConfigPath), p.Home, p.AppData,
		p.LocalAppData, p.XDGConfig, p.XDGData, p.XDGCache, p.Temp,
		p.WorkDir, filepath.Dir(p.LogPath),
	} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, fmt.Errorf("create profile directory %s: %w", dir, err)
		}
	}
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return nil, fmt.Errorf("generate profile token: %w", err)
	}
	p.Token = hex.EncodeToString(raw[:])
	return p, nil
}

type nodeSpec struct {
	Name         string
	DeviceName   string
	SharedDirs   []string
	WritableDirs []string
	AllowWrites  bool
	Peers        []string
	// TokenFile uses a token already persisted in the disposable profile.
	TokenFile bool
	// P2PPort is passed to --p2p-port. Zero keeps the harness default of a
	// fresh random listen port on every start.
	P2PPort int
}

func buildDaemonArgs(p *nodeProfile, spec nodeSpec) []string {
	name := spec.DeviceName
	if name == "" {
		name = spec.Name
	}
	args := []string{
		"daemon",
		"--config", p.ConfigPath,
		"--data-dir", p.DataDir,
		"--addr", "127.0.0.1:0",
		"--p2p-port", strconv.Itoa(spec.P2PPort),
		"--lan=true",
		"--bootstrap", "none",
		"--device-name", name,
	}
	if !spec.TokenFile {
		args = append(args, "--token", p.Token)
	}
	if len(spec.SharedDirs) > 0 {
		args = append(args, "--shared-dirs", strings.Join(spec.SharedDirs, ","))
	}
	if len(spec.WritableDirs) > 0 {
		args = append(args, "--writable-dirs", strings.Join(spec.WritableDirs, ","))
	}
	if spec.AllowWrites {
		args = append(args, "--allow-writes")
	}
	if len(spec.Peers) > 0 {
		args = append(args, "--peer", strings.Join(spec.Peers, ","))
	}
	return args
}

// buildDaemonEnv starts from the host environment but strips every Lantern
// daemon/token variable and redirects every per-user or temporary location
// into the disposable profile. The child therefore cannot find or mutate the
// operator's config, identity, token, or data directory.
func buildDaemonEnv(p *nodeProfile) []string {
	overrides := []struct{ key, val string }{
		{"HOME", p.Home},
		{"USERPROFILE", p.Home},
		{"APPDATA", p.AppData},
		{"LOCALAPPDATA", p.LocalAppData},
		{"XDG_CONFIG_HOME", p.XDGConfig},
		{"XDG_DATA_HOME", p.XDGData},
		{"XDG_CACHE_HOME", p.XDGCache},
		{"TMP", p.Temp},
		{"TEMP", p.Temp},
		{"TMPDIR", p.Temp},
	}
	overrideByUpper := make(map[string]string, len(overrides))
	keyByUpper := make(map[string]string, len(overrides))
	for _, o := range overrides {
		upper := strings.ToUpper(o.key)
		overrideByUpper[upper] = o.val
		keyByUpper[upper] = o.key
	}
	out := make([]string, 0, len(os.Environ())+len(overrides))
	seen := make(map[string]bool, len(overrides))
	for _, kv := range os.Environ() {
		key, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		upper := strings.ToUpper(key)
		if strings.HasPrefix(upper, "LANTERN_") || strings.HasPrefix(upper, "LANTERND_") {
			continue
		}
		if _, replaced := overrideByUpper[upper]; replaced {
			continue
		}
		out = append(out, kv)
		seen[upper] = true
	}
	for upper, val := range overrideByUpper {
		if seen[upper] {
			continue
		}
		out = append(out, keyByUpper[upper]+"="+val)
	}
	return out
}

type daemonNode struct {
	name            string
	spec            nodeSpec
	profile         *nodeProfile
	proc            Process
	sink            *logSink
	done            chan struct{}
	waitErr         error
	api             *apiClient
	status          Status
	startedAt       time.Time
	readyAt         time.Time
	startupDuration time.Duration

	stopOnce sync.Once
	stopErr  error
}

func (n *daemonNode) PID() int {
	if n.proc == nil {
		return 0
	}
	return n.proc.PID()
}

func (n *daemonNode) logs() string {
	if n.sink == nil {
		return ""
	}
	return n.sink.String()
}

func (n *daemonNode) exited() bool {
	select {
	case <-n.done:
		return true
	default:
		return false
	}
}

func (n *daemonNode) stop() error {
	n.stopOnce.Do(func() {
		var errs []error
		if n.proc != nil && !n.exited() {
			if err := n.proc.Kill(); err != nil {
				errs = append(errs, fmt.Errorf("kill daemon %s: %w", n.name, err))
			}
			select {
			case <-n.done:
			case <-time.After(5 * time.Second):
				errs = append(errs, fmt.Errorf("daemon %s did not exit after kill", n.name))
			}
		}
		if n.sink != nil {
			if err := n.sink.Close(); err != nil {
				errs = append(errs, fmt.Errorf("close daemon %s log: %w", n.name, err))
			}
		}
		n.stopErr = errors.Join(errs...)
	})
	return n.stopErr
}

func (e *scenarioEnv) startNode(ctx context.Context, spec nodeSpec) (*daemonNode, error) {
	if strings.TrimSpace(spec.Name) == "" {
		return nil, &scenarioError{Stage: "setup", Kind: FailSetup, Message: "daemon name must not be empty"}
	}
	profile, err := createProfile(e.dir, spec.Name)
	if err != nil {
		return nil, &scenarioError{Stage: "setup", Kind: FailSetup, Message: err.Error()}
	}
	return e.startNodeOnProfile(ctx, spec, profile)
}

// restartNode stops a daemon and starts it again from the same isolated
// profile, preserving the identity, token, config, and data directory. spec
// controls runtime flags such as a changed P2P port; its Name must match the
// existing node.
func (e *scenarioEnv) restartNode(ctx context.Context, old *daemonNode, spec nodeSpec) (*daemonNode, error) {
	if old == nil || old.profile == nil {
		return nil, &scenarioError{Stage: "setup", Kind: FailSetup, Message: "cannot restart a node without a profile"}
	}
	if strings.TrimSpace(spec.Name) == "" {
		spec.Name = old.name
	}
	if spec.Name != old.name {
		return nil, &scenarioError{Stage: "setup", Kind: FailSetup, Message: fmt.Sprintf("restart name %q does not match existing node %q", spec.Name, old.name)}
	}
	if strings.TrimSpace(spec.DeviceName) == "" {
		spec.DeviceName = old.spec.DeviceName
	}
	if !pathWithinRoot(old.profile.Root, e.dir) {
		return nil, &scenarioError{Stage: "setup", Kind: FailSetup, Message: fmt.Sprintf("daemon profile %s is outside scenario directory %s", old.profile.Root, e.dir)}
	}
	if err := old.stop(); err != nil {
		return nil, &scenarioError{Stage: "restart", Kind: FailProcess, Message: err.Error()}
	}
	return e.startNodeOnProfile(ctx, spec, old.profile)
}

func (e *scenarioEnv) startNodeOnProfile(ctx context.Context, spec nodeSpec, profile *nodeProfile) (*daemonNode, error) {
	if spec.P2PPort < 0 {
		return nil, &scenarioError{Stage: "setup", Kind: FailSetup, Message: fmt.Sprintf("p2p port must not be negative: %d", spec.P2PPort)}
	}
	sink, err := newLogSink(profile.LogPath)
	if err != nil {
		return nil, &scenarioError{Stage: "setup", Kind: FailSetup, Message: err.Error()}
	}
	args := buildDaemonArgs(profile, spec)
	env := buildDaemonEnv(profile)
	startedAt := time.Now()
	proc, err := e.launcher.Start(ProcessSpec{
		Binary: e.cfg.LanternBinary,
		Args:   args,
		Env:    env,
		Dir:    profile.WorkDir,
		Stdout: sink,
		Stderr: sink,
	})
	if err != nil {
		_ = sink.Close()
		return nil, &scenarioError{
			Stage:   "startup",
			Kind:    FailProcess,
			Message: fmt.Sprintf("start daemon %s: %v", spec.Name, err),
		}
	}
	node := &daemonNode{
		name:      spec.Name,
		spec:      spec,
		profile:   profile,
		proc:      proc,
		sink:      sink,
		done:      make(chan struct{}),
		startedAt: startedAt,
	}
	go func() {
		node.waitErr = proc.Wait()
		close(node.done)
	}()
	e.mu.Lock()
	e.nodes = append(e.nodes, node)
	e.mu.Unlock()

	if err := e.waitReady(ctx, node); err != nil {
		return nil, err
	}
	return node, nil
}

func (e *scenarioEnv) waitReady(ctx context.Context, node *daemonNode) error {
	startupCtx, cancel := context.WithTimeout(ctx, e.cfg.StartupTimeout)
	defer cancel()
	poll := e.cfg.PollInterval
	if poll <= 0 || poll > 25*time.Millisecond {
		poll = 25 * time.Millisecond
	}
	for {
		select {
		case <-node.done:
			return &scenarioError{
				Stage:   "startup",
				Kind:    FailProcess,
				Message: fmt.Sprintf("daemon %s exited before becoming ready: %v", node.name, node.waitErr),
			}
		default:
		}
		if node.api == nil {
			if addr := node.sink.listeningAddr(); addr != "" {
				node.api = newAPI("http://"+addr, node.profile.Token)
			}
		}
		if node.api != nil {
			attemptCtx, attemptCancel := context.WithTimeout(startupCtx, 500*time.Millisecond)
			st, err := node.api.Status(attemptCtx)
			attemptCancel()
			if err == nil && st.PeerID != "" {
				node.status = st
				node.readyAt = time.Now()
				node.startupDuration = node.readyAt.Sub(node.startedAt)
				return nil
			}
		}
		select {
		case <-node.done:
			return &scenarioError{
				Stage:   "startup",
				Kind:    FailProcess,
				Message: fmt.Sprintf("daemon %s exited before becoming ready: %v", node.name, node.waitErr),
			}
		case <-startupCtx.Done():
			kind := FailTimeout
			if !errors.Is(startupCtx.Err(), context.DeadlineExceeded) {
				kind = FailError
			}
			return &scenarioError{
				Stage:   "startup",
				Kind:    kind,
				Message: fmt.Sprintf("daemon %s did not become ready within %s", node.name, e.cfg.StartupTimeout),
			}
		case <-time.After(poll):
		}
	}
}

func parseListeningAddr(logs string) string {
	idx := strings.Index(logs, listeningMarker)
	if idx < 0 {
		return ""
	}
	rest := logs[idx+len(listeningMarker):]
	end := strings.IndexAny(rest, " \t\r\n")
	if end >= 0 {
		rest = rest[:end]
	}
	// Alpha.8 logged its UI URL. The status API still lives at the origin.
	rest = strings.TrimSuffix(rest, "/ui")
	if rest == "" {
		return ""
	}
	if _, _, err := net.SplitHostPort(rest); err != nil {
		return ""
	}
	return rest
}

// staticPeerMultiaddr picks a dialable address for the same-host benchmark,
// preferring loopback TCP so the static-peer path does not depend on multicast
// or a routable interface.
func staticPeerMultiaddr(st Status) (string, error) {
	if strings.TrimSpace(st.PeerID) == "" {
		return "", errors.New("daemon status has no peer ID")
	}
	var chosen string
	for _, addr := range st.Addrs {
		if strings.Contains(addr, "/ip4/127.0.0.1/tcp/") {
			chosen = addr
			break
		}
	}
	if chosen == "" {
		for _, addr := range st.Addrs {
			if strings.Contains(addr, "/tcp/") && !strings.Contains(addr, "/p2p-circuit") {
				chosen = addr
				break
			}
		}
	}
	if chosen == "" && len(st.Addrs) > 0 {
		chosen = st.Addrs[0]
	}
	if chosen == "" {
		return "", errors.New("daemon status has no listen addresses")
	}
	return strings.TrimRight(chosen, "/") + "/p2p/" + st.PeerID, nil
}

func tailString(s string, max int) string {
	if max <= 0 || len(s) <= max {
		return s
	}
	return s[len(s)-max:]
}
