// Package daemonapp runs the Lantern daemon: the background service that
// pairs devices, serves shared directories, and serves the HTTP API that the
// CLI, agents, and SDKs talk to.
//
// It lives in an internal package rather than a main package so the single
// lantern binary can expose it as a subcommand, and so it can be started and
// stopped from a test without spawning a process.
package daemonapp

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/shx-dow/lantern-go/internal/daemon"
	"github.com/shx-dow/lantern-go/internal/p2p"
	"github.com/shx-dow/lantern-go/internal/paths"
	"github.com/shx-dow/lantern-go/internal/storage"
	"github.com/shx-dow/lantern-go/pkg/lantern"

	"github.com/libp2p/go-libp2p/core/peer"
)

// Usage is the daemon's help text, also shown by `lantern help daemon`.
const Usage = `lantern daemon [flags]

Runs the background service: pairs devices, serves shared directories, and
serves the local HTTP API that the CLI, agents, and SDKs use.

It listens on localhost only. Writes are refused unless --allow-writes is
passed, so pairing a device is never by itself enough to change anything here.

Flags:
  --addr string               localhost HTTP listen address (default 127.0.0.1:43782)
  --allow-remote              bind the HTTP API beyond localhost; the bearer
                              token then crosses the network in cleartext
  --p2p-port int              libp2p listen port (0 = random)
  --data-dir string           identity, pairings, and token live here
                              (default: per-user data dir, never a temp dir)
  --device-name string        human name for this device (default hostname)
  --shared-dirs string        comma-separated dirs exposed to paired devices
  --writable-dirs string      comma-separated dirs paired devices may write to
                              (default: same as --shared-dirs)
  --allow-writes              let paired devices write files here (default false)
  --max-write-bytes int       largest single file a paired device may push (default 512 MiB)
  --lan                       LAN-only: no public DHT bootstraps (default true)
  --no-lan                    use the global DHT instead
  --bootstrap string          comma-separated bootstrap multiaddrs
  --relay-assist              reserve circuits automatically via configured relays
  --relay string              comma-separated static relay multiaddrs
  --peer string               comma-separated full peer multiaddrs (/p2p/<id>)
                              for devices discovery cannot introduce (WSL2,
                              Docker, multicast-blocking networks)
  --token string              bearer token (default $LANTERND_TOKEN, else persisted)
  --default-ttl int           default share lifetime in seconds (0 = no expiry)
  --config string             config file (default $XDG_CONFIG_HOME/lantern/lanternd.json)
`

const (
	// httpReadHeaderTimeout bounds a client that connects and then stalls
	// before finishing its request headers. Without it one connection can
	// occupy a handler forever. IdleTimeout bounds the gap between requests
	// on a kept-alive connection; it does not cap a long-lived SSE response.
	httpReadHeaderTimeout = 10 * time.Second
	httpIdleTimeout       = 60 * time.Second
)

// mdnsFilter swallows the mDNS multicast warning. A node on a busy network
// can receive stray announcements for other services, and the warning says
// so every time; it is noise rather than a fault the operator can act on.
type mdnsFilter struct{ w io.Writer }

func (f mdnsFilter) Write(p []byte) (int, error) {
	if bytes.Contains(p, []byte("[WARN] mdns:")) {
		return len(p), nil
	}
	return f.w.Write(p)
}

// Run starts the daemon and blocks until ctx is cancelled, then shuts down
// gracefully. All failure modes are returned rather than fatal, so a caller
// decides how to exit.
func Run(ctx context.Context, args []string, stderr io.Writer) error {
	return run(ctx, args, stderr, false)
}

// RunWithLocalPeers runs the daemon with a localhost-only peer listener.
func RunWithLocalPeers(ctx context.Context, args []string, stderr io.Writer) error {
	return run(ctx, args, stderr, true)
}

func run(ctx context.Context, args []string, stderr io.Writer, localPeers bool) error {
	fs := flag.NewFlagSet("daemon", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, Usage) }

	var (
		addr        = fs.String("addr", "", "localhost HTTP listen address (default from config file or 127.0.0.1:43782)")
		allowRemote = fs.Bool("allow-remote", false, "bind the HTTP API beyond localhost; the bearer token then crosses the network in cleartext")
		p2pPort     = fs.Int("p2p-port", -1, "libp2p listen port (0 = random, -1 = config default)")
		dataDir     = fs.String("data-dir", "", "state directory for identity, pairings, and token (default: per-user data dir)")
		lan         = fs.Bool("lan", true, "LAN-only mode: no public DHT bootstraps, mDNS plus local adverts")
		lanNeg      = fs.Bool("no-lan", false, "disable LAN-only mode (global DHT)")
		configPath  = fs.String("config", "", "config file path (default $XDG_CONFIG_HOME/lantern/lanternd.json)")
		tokenFlag   = fs.String("token", "", "bearer token (default $LANTERND_TOKEN, else persisted in data dir)")
		defaultTTL  = fs.Int64("default-ttl", -1, "default share lifetime in seconds (0 = no expiry, -1 = config default)")
		deviceName  = fs.String("device-name", "", "human alias for this device (default config device_name or OS hostname)")
		sharedDirs  = fs.String("shared-dirs", "", "comma-separated dirs exposed via GET /v1/files (default config shared_dirs)")
		bootstrapF  = fs.String("bootstrap", "", "comma-separated bootstrap multiaddrs (default config bootstrap_peers; 'none' = LAN-only)")
		relayAssist = fs.Bool("relay-assist", false, "reserve circuits automatically via configured relays")
		relayF      = fs.String("relay", "", "comma-separated static relay multiaddrs for NAT traversal (default config relay_addrs)")
		peerF       = fs.String("peer", "", "comma-separated full peer multiaddrs ending in /p2p/<peer-id> (default config peer_addrs)")
		allowWrite  = fs.Bool("allow-writes", false, "let paired devices write files into shared-dirs (default: this device is read-only)")
		writableF   = fs.String("writable-dirs", "", "comma-separated dirs paired devices may write to (default: same as --shared-dirs)")
		maxWriteF   = fs.Int64("max-write-bytes", -1, "largest single file a paired device may push here (0 = 512 MiB, -1 = default)")
	)
	if err := fs.Parse(args); err != nil {
		return err
	}

	logger := log.New(mdnsFilter{w: stderr}, "", log.LstdFlags)

	cfgPath := *configPath
	if cfgPath == "" {
		cfgPath = daemon.DefaultConfigPath()
	}
	cfg, err := daemon.LoadConfigFile(cfgPath)
	if err != nil {
		return fmt.Errorf("config: %w", err)
	}

	r := daemon.Resolve(cfg, daemon.Flags{
		Addr: *addr, P2PPort: *p2pPort, DataDir: *dataDir,
		DeviceName: *deviceName, SharedDirs: *sharedDirs,
		Bootstrap: *bootstrapF, Relay: *relayF, Peer: *peerF, Token: *tokenFlag,
		DefaultTTL: *defaultTTL, LAN: *lan, LANNeg: *lanNeg,
		LANSet: flagSet(fs, "lan"),
	})
	listenAddr, port, dir := r.Addr, r.P2PPort, r.DataDir
	lanOnly, ttl := r.LANOnly, r.DefaultTTL
	name := r.DeviceName

	// Decide the bind policy before touching the state directory: a refused
	// address must not take the identity lock or mint a token first.
	if err := requireLoopbackAddr(listenAddr, *allowRemote); err != nil {
		return err
	}

	// Resolve the state directory once, here, rather than letting each
	// call site fall back on its own. Everything below then works on the same
	// resolved path, and the path can be shown to the operator instead of
	// being an empty string they have to guess at.
	//
	// Empty means default. An explicit ".", though, means this directory:
	// that was the behaviour before the identity lock existed and it stays,
	// because silently redirecting an explicit choice to the default
	// directory loads the wrong identity, or refuses one that used to work.
	dir = resolveDataDir(dir)

	// Status reports an absolute state directory. A client running from a
	// different working directory cannot resolve a relative --data-dir, and
	// doctor derives the token path from this value.
	stateDir := dir
	if abs, err := filepath.Abs(dir); err == nil {
		stateDir = abs
	}

	// One identity per directory, and no two daemons on the same one. The
	// lock is taken before lantern.New loads or mints the key, so a refused
	// second daemon leaves the identity files and the token exactly as the
	// running daemon wrote them.
	releaseLock, err := storage.AcquireDirLock(dir)
	if err != nil {
		if errors.Is(err, storage.ErrDirLocked) {
			return fmt.Errorf("another lantern daemon already owns the identity in %s\n"+
				"  for a second lantern on this machine: pass a different --data-dir and\n"+
				"  connect it with --peer, the full multiaddr printed by the running daemon", dir)
		}
		return fmt.Errorf("state directory: %w", err)
	}
	defer releaseLock()

	// The same writable roots are used for startup recovery and for serving
	// writes below. Reconcile interrupted directory replacements now, while the
	// state directory is exclusively ours and before the listener, node, or
	// HTTP API can accept a write.
	writableRoots := r.SharedDirs
	if s := strings.TrimSpace(*writableF); s != "" {
		writableRoots = daemon.SplitCSV(s)
	}
	journal, err := p2p.OpenRecoveryJournal(dir)
	if err != nil {
		return fmt.Errorf("recovery journal: %w", err)
	}
	report, err := journal.Recover(writableRoots)
	for _, action := range report.Actions {
		logger.Printf("directory recovery: %s", action.String())
	}
	if err != nil {
		return fmt.Errorf("recover interrupted directory replacements (journal %s): %w", journal.Path(), err)
	}

	// Bind here, after the identity lock, so a second daemon on the same
	// state directory is still refused for that reason rather than for the
	// port the first one happens to hold. Port 0 resolves to the port the
	// kernel chose, which is what the startup line and status report.
	listener, err := net.Listen("tcp", listenAddr)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", listenAddr, err)
	}
	defer listener.Close()
	httpAddr := listener.Addr().String()

	ln, err := lantern.New(lantern.Config{LoopbackOnly: localPeers, Port: port, DataDir: dir, Bootstrap: r.BootstrapPeers, Relay: r.RelayAddrs, RelayAssist: *relayAssist, StaticPeers: r.PeerAddrs})
	if err != nil {
		return fmt.Errorf("init p2p: %w", err)
	}
	defer ln.Close()

	token, err := daemon.LoadOrCreateToken(dir, r.TokenSeed)
	if err != nil {
		return fmt.Errorf("token: %w", err)
	}

	d := daemon.New(ln)
	d.SharedDirs = r.SharedDirs
	trust, err := daemon.NewTrustStore(dir)
	if err != nil {
		return fmt.Errorf("trust store: %w", err)
	}
	d.Trust = trust
	// Let the session layer borrow the trust store's address cache, so a
	// restart can reach a paired device before the network has announced it
	// again.
	ln.WithKnownAddrs(d.PeerAddrs)
	// When even the cache has nothing usable — a laptop that moved networks —
	// the pairing's rendezvous on the DHT is the last source. The daemon
	// supplies it so the session layer never looks up a device that is not
	// paired with this one.
	ln.WithPairedLookup(d.FindPairedPeer)

	// Static peers (--peer) are dialed in the background with retries: the
	// other side is routinely not up yet when this daemon starts. Seeding
	// the trust cache too means a restart reaches them without the flag.
	if len(r.PeerAddrs) > 0 {
		if node := ln.Node(); node != nil && node.Host != nil {
			// lantern.New already recorded these in the peerstore; parse
			// again here for the dial list and the trust cache.
			static := node.AddStaticPeers(r.PeerAddrs)
			if len(static) == 0 {
				logger.Printf("no valid --peer addresses (want full multiaddrs ending in /p2p/<peer-id>)")
			}
			for _, ai := range static {
				strs := make([]string, 0, len(ai.Addrs))
				for _, a := range ai.Addrs {
					strs = append(strs, a.String())
				}
				_ = trust.UpdateAddrs(ai.ID.String(), strs)
			}
			go dialStaticPeers(ctx, logger, node, static)
		}
	}

	// The daemon owns both halves of the access decision: the trust store says
	// what each paired device may do, and these fields say what this device
	// offers. The transport asks, per request.
	d.WritableRoots = writableRoots
	d.WritesEnabled = *allowWrite
	d.MaxWriteBytes = *maxWriteF
	d.PairingName = name
	d.RecoveryJournal = journal

	if node := ln.Node(); node != nil && node.Host != nil {
		// Reads and writes are gated per peer, not by pairing alone. A device
		// paired at tier "none" stays paired and gets nothing.
		node.SetRecoveryJournal(journal)
		node.SetReadAccess(d.ReadableRootsFor)
		node.RegisterListHandler()
		node.RegisterFSHandler()

		// An invitation pairs a peer at read. The decision, and the tier it
		// records, stay on the device accepting it; the transport only checks
		// that the secret was this device's and had not been spent.
		node.SetPairAcceptor(d.AcceptPairing)
		node.RegisterPairHandler()

		// Writes are opt-in twice over: this device must allow writes at all,
		// and the peer must be at read-write. Without --allow-writes the
		// device serves reads and refuses every write, so pairing a device is
		// never by itself enough to change anything here.
		node.SetWriteAccess(d.WritePolicyFor)
		if *allowWrite {
			var writers []string
			for _, e := range trust.List() {
				if e.Tier.CanWrite() {
					writers = append(writers, aliasOrID(e))
				}
			}
			logger.Printf("writes enabled, limited to %v; peers at tier %q may write: %s",
				d.WritableRoots, daemon.TierReadWrite, orNone(writers))
		} else {
			logger.Printf("writes are disabled; pass --allow-writes to let a peer at tier %q write here", daemon.TierReadWrite)
		}

		// A paired device that is not on this LAN and has no cached address is
		// found through the DHT under a name only the two can derive. Advertise
		// for the pairings this daemon has now and reconcile as they change, so
		// a pairing added later needs no restart.
		go advertisePairings(ctx, logger, node, trust)
	}

	var addrs []string
	var peerID string
	// Host stays exported for dialing until the transport seam is extracted.
	if node := ln.Node(); node != nil && node.Host != nil {
		peerID = node.Host.ID().String()
		for _, a := range node.Host.Addrs() {
			addrs = append(addrs, a.String())
		}
	}

	mux := http.NewServeMux()
	// port is the resolved --p2p-port: 0 means random, and reporting that is
	// what lets `lantern doctor` warn that --peer addresses go stale on
	// restart rather than leaving it to be discovered the hard way.
	handler := daemon.NewHandler(d, peerID, addrs, lanOnly, ttl, dir).
		WithDeviceName(name).
		WithP2PPort(port).
		WithHTTPAddr(httpAddr).
		WithStateDir(stateDir)
	// Uploads are only useful while their share exists. Remove any that a
	// previous run left behind before serving new ones, and keep sweeping so
	// an idle daemon cannot hold one past its retention window.
	handler.SweepUploads()
	handler.StartUploadSweeper(ctx)
	handler.Routes(mux)

	top := http.NewServeMux()
	top.Handle("/v1/", daemon.RequireAuth(mux, token))

	srv := &http.Server{
		Handler:           daemon.CORS(top),
		ReadHeaderTimeout: httpReadHeaderTimeout,
		IdleTimeout:       httpIdleTimeout,
	}

	serveErr := make(chan error, 1)
	go func() {
		if !isLoopbackAddr(httpAddr) {
			fmt.Fprintf(stderr, "warning: HTTP API is not loopback-only at %s; the bearer token crosses the network in cleartext\n", httpAddr)
		}
		fmt.Fprintf(stderr, "lantern daemon listening on http://%s (lan_only=%v)\n", httpAddr, lanOnly)
		fmt.Fprintf(stderr, "  identity and pairings: %s\n", dir)
		// An agent client needs this token and nothing else reveals it, so
		// say where it is rather than making people search the filesystem.
		fmt.Fprintf(stderr, "  daemon token:          %s\n", daemon.TokenPath(dir))
		// What is shared, and whether each root can actually be read, is the
		// one piece of configuration whose absence is invisible later: the
		// listing simply omits the root and a read looks like a missing file.
		printSharedDirs(stderr, d.SharedDirs)
		// Two daemons on one machine keep failing the same way: the second
		// run is the same identity, so it dials itself. The way out is a
		// separate --data-dir and a --peer to the first, so give both,
		// ready to paste, rather than letting the collision be discovered.
		//
		// The HTTP address gets port 0 deliberately: the default is fixed
		// and the first daemon is holding it, so the pasted command must
		// bind its own. Everything is quoted because directory names carry
		// spaces more often than not.
		if peerID != "" {
			ma := staticPeerAddr(addrs, peerID)
			if ma != "" {
				fmt.Fprintf(stderr,
					"  second lantern on this machine:\n"+
						"    lantern daemon --data-dir %s --addr 127.0.0.1:0 --peer %s\n",
					ShellQuote(dir+"-2"), ShellQuote(ma))
			}
		}
		if err := srv.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serveErr <- err
			return
		}
		serveErr <- nil
	}()

	select {
	case err := <-serveErr:
		return err
	case <-ctx.Done():
	}

	fmt.Fprintln(stderr, "\nshutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		logger.Printf("shutdown: %v", err)
	}
	return nil
}

// printSharedDirs prints what this device shares and, per root, why it will
// serve nothing. It does not fail startup: a root on removable media is
// legitimately absent at boot, and taking the daemon down would also take
// down pushes and share codes. The line is here because silence is what made
// this hard to find -- the daemon started, pairing worked, and every read
// failed at the other end as if the file were not there.
func printSharedDirs(w io.Writer, dirs []string) {
	if len(dirs) == 0 {
		fmt.Fprintln(w, "  shared dirs:           none; paired devices cannot read anything (pass --shared-dirs DIR)")
		return
	}
	fmt.Fprintf(w, "  shared dirs:           %s\n", strings.Join(dirs, ", "))
	for _, dir := range dirs {
		fi, err := os.Stat(dir)
		switch {
		case os.IsNotExist(err):
			fmt.Fprintf(w, "warning: shared dir %s does not exist, so reads from it will fail (mkdir -p %s)\n", dir, ShellQuote(dir))
		case err != nil:
			fmt.Fprintf(w, "warning: shared dir %s cannot be used: %v\n", dir, err)
		case !fi.IsDir():
			fmt.Fprintf(w, "warning: shared dir %s is not a directory, so reads from it will fail\n", dir)
		default:
			f, err := os.Open(dir)
			if err != nil {
				fmt.Fprintf(w, "warning: shared dir %s cannot be read: %v\n", dir, err)
				continue
			}
			_ = f.Close()
		}
	}
}

// aliasOrID names a paired device for a log line.
func aliasOrID(e daemon.TrustEntry) string {
	if e.Alias != "" {
		return e.Alias
	}
	if len(e.PeerID) > 12 {
		return e.PeerID[:12] + "..."
	}
	return e.PeerID
}

// orNone renders an empty list as "none" so a startup line reads as a fact
// rather than as a blank.
func orNone(names []string) string {
	if len(names) == 0 {
		return "none"
	}
	return strings.Join(names, ", ")
}

// staticPeerAddr picks the address most likely to work for a daemon on the
// same machine: a non-loopback IPv4 address if there is one, else the first
// address, plus the peer ID -- the full form --peer wants. Empty when the
// host has no addresses at all.
func staticPeerAddr(addrs []string, peerID string) string {
	if len(addrs) == 0 {
		return ""
	}
	chosen := addrs[0]
	for _, a := range addrs {
		if strings.Contains(a, "/ip4/") && !strings.Contains(a, "/127.0.0.1/") && !strings.Contains(a, "/p2p/") {
			chosen = a
			break
		}
	}
	return chosen + "/p2p/" + peerID
}

// requireLoopbackAddr enforces the HTTP bind policy. The API authenticates
// with a bearer token over cleartext HTTP, so a bind beyond loopback shows the
// token to anyone on the path; an explicit opt-in is the only way to accept
// that exposure.
func requireLoopbackAddr(addr string, allowRemote bool) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		// Not a host:port at all. Let net.Listen report that with its own
		// message rather than suggesting an opt-in flag that would not help.
		return nil
	}
	if allowRemote || isLoopbackHost(host) {
		return nil
	}
	return fmt.Errorf("refusing to listen on %s: the HTTP API carries a bearer token in cleartext; pass --allow-remote to bind beyond localhost", addr)
}

// isLoopbackAddr reports whether addr names a loopback host.
func isLoopbackAddr(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	return err == nil && isLoopbackHost(host)
}

// isLoopbackHost accepts "localhost" and literal loopback IPs. A name other
// than "localhost" is not resolved here: DNS can change between this check and
// the bind, and a host that is not visibly loopback is treated as remote.
func isLoopbackHost(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// resolveDataDir maps the --data-dir flag to the directory everything below
// works on. Empty means the default; everything else -- including ".",
// which means this directory, as before the identity lock existed -- is
// used as given, cleaned. Redirecting an explicit choice to the default
// would load the wrong identity, or refuse one that used to work.
func resolveDataDir(dir string) string {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return paths.Data()
	}
	return filepath.Clean(dir)
}

// ShellQuote wraps s for pasting into a shell: single quotes on everything, so
// the sentence survives spaces -- the default macOS data dir contains
// "Application Support" and would otherwise split into separate arguments.
// An embedded single quote is doubled for PowerShell (the default shell on
// Windows, which reads single quotes literally but has no '\' escape) and
// '\”d for POSIX shells.
//
// Sharing produces a nearly identical form on both families; the difference
// only shows for a quote inside the value, which for a directory name is not
// a setup this project needs to make pretty, only correct.
func ShellQuote(s string) string {
	q := `'`
	if runtime.GOOS == "windows" {
		return q + strings.ReplaceAll(s, q, `''`) + q
	}
	return q + strings.ReplaceAll(s, q, `'\''`) + q
}

// pairAdvertisementScan is how often the running DHT advertisements are
// compared with the trust store. A new pairing usually reaches its first
// command through the address learned while pairing, so a short delay before
// the rendezvous is advertised is harmless; the scan is what makes a pairing
// change take effect without a daemon restart.
const pairAdvertisementScan = 30 * time.Second

// advertisePairings keeps one DHT advertisement running per paired device
// until ctx ends, adding new pairings and withdrawing removed ones at each
// scan. The advertised name comes from both peer IDs (p2p.PairedLookupKey), so
// it is a rendezvous for the pairing rather than a public listing.
func advertisePairings(ctx context.Context, logger *log.Logger, node *p2p.Node, trust *daemon.TrustStore) {
	// done closes when an advertisement loop exits, so the next scan can try
	// again instead of believing a pairing is still covered.
	type advertisement struct {
		cancel context.CancelFunc
		done   chan struct{}
	}
	running := make(map[peer.ID]*advertisement)
	defer func() {
		for _, a := range running {
			a.cancel()
		}
	}()

	scan := func() {
		paired := make(map[peer.ID]bool)
		for _, e := range trust.List() {
			id, err := peer.Decode(e.PeerID)
			if err != nil {
				continue
			}
			paired[id] = true
			if _, ok := running[id]; ok {
				continue
			}
			advCtx, cancel := context.WithCancel(ctx)
			a := &advertisement{cancel: cancel, done: make(chan struct{})}
			running[id] = a
			go func(id peer.ID) {
				defer close(a.done)
				if err := node.AdvertisePaired(advCtx, id); err != nil && advCtx.Err() == nil {
					logger.Printf("advertise pairing with %s: %v", id, err)
				}
			}(id)
		}
		for id, a := range running {
			if !paired[id] {
				a.cancel()
				delete(running, id)
				continue
			}
			select {
			case <-a.done:
				// The loop stopped without the pairing going away: a failed
				// advertisement, say. Let the next scan start it again.
				delete(running, id)
			default:
			}
		}
	}

	listenAddrs := func() []string {
		var addrs []string
		for _, addr := range node.Host.Addrs() {
			addrs = append(addrs, addr.String())
		}
		slices.Sort(addrs)
		return addrs
	}
	lastAddrs := listenAddrs()
	scan()
	ticker := time.NewTicker(pairAdvertisementScan)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			addrs := listenAddrs()
			if !slices.Equal(lastAddrs, addrs) {
				// Republish after a network change instead of waiting for
				// the ordinary hourly refresh or an old retry backoff.
				for _, a := range running {
					a.cancel()
				}
				clear(running)
				lastAddrs = addrs
			}
			scan()
		}
	}
}

// dialStaticPeers connects to --peer addresses, retrying every 20s until
// each is reached or ctx ends. A peer dialed once is dropped from the
// retry list; identify then teaches both sides the return path, so one
// direction configured is enough for both to talk.
func dialStaticPeers(ctx context.Context, logger *log.Logger, node *p2p.Node, static []peer.AddrInfo) {
	pending := append([]peer.AddrInfo(nil), static...)
	timer := time.NewTimer(0)
	defer timer.Stop()
	rounds := 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		if len(pending) == 0 {
			return
		}
		rounds++
		var next []peer.AddrInfo
		for _, ai := range pending {
			dialCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			err := node.Host.Connect(dialCtx, ai)
			cancel()
			if err != nil {
				if rounds == 1 {
					logger.Printf("static peer %s not reachable yet, will retry: %v", ai.ID, err)
				}
				next = append(next, ai)
			} else {
				logger.Printf("static peer connected: %s", ai.ID)
			}
		}
		pending = next
		if len(pending) == 0 {
			return
		}
		timer.Reset(20 * time.Second)
	}
}

// flagSet reports whether name was given explicitly, so a config file can
// override the flag default without fighting it.
func flagSet(fs *flag.FlagSet, name string) bool {
	set := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == name {
			set = true
		}
	})
	return set
}

// Stderr is where the daemon writes when it is run as a subcommand.
var Stderr io.Writer = os.Stderr
