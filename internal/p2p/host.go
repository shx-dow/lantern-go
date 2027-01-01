package p2p

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/libp2p/go-libp2p"
	"github.com/libp2p/go-libp2p-kad-dht"
	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/peerstore"
	"github.com/libp2p/go-libp2p/p2p/discovery/mdns"
	"github.com/libp2p/go-libp2p/p2p/muxer/yamux"
	"github.com/libp2p/go-libp2p/p2p/net/swarm"
	"github.com/multiformats/go-multiaddr"
	"github.com/shx-dow/lantern-go/internal/paths"
	"github.com/shx-dow/lantern-go/internal/storage"
	"golang.org/x/sync/singleflight"
)

// ProtocolID is the libp2p stream protocol for transfers; bump it for
// any wire-incompatible handshake or framing change.
const ProtocolID = "/lantern/transfer/2.0.0"

// DefaultBootstrapPeers are the public libp2p DHT bootstraps used when
// the caller supplies none.
var DefaultBootstrapPeers = []string{
	"/dnsaddr/bootstrap.libp2p.io/p2p/QmNnooDu7bfjPFoTZYxMNLWUQJyrVwtbZg5gBMjTezGAJN",
	"/dnsaddr/bootstrap.libp2p.io/p2p/QmQCU2EcMqAqQPR2i9bChDtGNJchTbq5TbXJJ16u19uLTa",
	"/dnsaddr/bootstrap.libp2p.io/p2p/QmbLHAnMoJPWSCR5Zhtx6BHJX9KiKNN6tpvbUcqanj75Nb",
	"/dnsaddr/bootstrap.libp2p.io/p2p/QmcZf59bWwK5XFi76CZX8cbJ4BhTzzA3gU1ZjYZcYW3dwt",
}

// Node is a libp2p host with DHT discovery and transfer handlers.
// Construct via NewNode; Host and DHT stay exported for dialing and
// providing until the transport seam is extracted.
type Node struct {
	// Bounded hint only. A hit always requires a fresh version check.
	lastTrees [32]struct {
		key [32]byte
		sum string
	}
	Host        host.Host
	DHT         *dht.IpfsDHT
	ctx         context.Context
	cancel      context.CancelFunc
	localDir    string
	mdnsService mdns.Service
	mdnsDone    chan struct{}
	closeOnce   sync.Once
	closeErr    error

	customSeeds   bool
	bootstrapMu   sync.Mutex
	nextBootstrap time.Time

	mu          sync.Mutex
	shares      map[string]*shareState
	shareSeq    uint64
	handlerOnce sync.Once

	listOnce  sync.Once
	readRoots func(peerID string) []string

	fsOnce          sync.Once
	writeGrant      WriteGrant
	recoveryJournal *RecoveryJournal

	// downloads holds the in-flight download keys, so two downloads that resolve
	// to the same partial file cannot overlap. See claimDownload.
	downloadsMu sync.Mutex
	downloads   map[string]struct{}

	// pair holds this node's outstanding invitations and its pairing decision.
	// See pairing.go.
	pair pairState

	pairedLookups singleflight.Group
}

// NodeOption configures a Node at construction.
type NodeOption func(*nodeOptions)

type nodeOptions struct {
	relays      []peer.AddrInfo
	relayErr    error
	dialTimeout time.Duration
	noMDNS      bool
	loopback    bool
}

// WithoutMDNS brings the node up with no multicast announcement.
//
// A node normally announces itself on the LAN so other devices can find it,
// which is what mDNS is for. That is wrong for a host a test brings up: it
// advertises a throwaway identity on whatever network the machine running the
// tests happens to be on, and it competes for the same multicast traffic as
// every other test process. Two consequences, both observed -- tests that pass
// alone failing in a loop, and a laptop running the suite visible to the rest
// of the office.
//
// Nothing that does not already announce can find this node, so a caller using
// this is expected to address the node directly, by a known address or by a
// share code.
func WithoutMDNS() NodeOption {
	return func(o *nodeOptions) { o.noMDNS = true }
}

// ListenOnLoopback limits the node's listeners to this machine and disables
// relay, router port mapping, and hole punching. Use WithoutMDNS for local fixtures.
func ListenOnLoopback() NodeOption {
	return func(o *nodeOptions) { o.loopback = true }
}

// WithDialTimeout sets how long a single dial to one address may take.
//
// Zero, the default, leaves go-libp2p's own limits alone: 15 seconds, and 5
// for a private address. Those limits apply inside the swarm and no context the
// caller passes can raise them, because every FS operation already caps its
// own context at fsiOTimeout — and context.WithTimeout with a later deadline
// than its parent does nothing. So a caller that needs longer has to change
// the option, not the context.
func WithDialTimeout(d time.Duration) NodeOption {
	return func(o *nodeOptions) { o.dialTimeout = d }
}

// NewNode brings up a TCP+QUIC host with relay, hole punching, DHT in
// server mode, and mDNS. key is the host identity: pass a persisted key
// (LoadOrCreatePrivKey) for a stable peer ID, or nil for an ephemeral
// in-memory identity. dataDir holds local advertisements.
func NewNode(port int, bootstrapPeers []string, key crypto.PrivKey, dataDir string, opts ...NodeOption) (*Node, error) {
	var o nodeOptions
	for _, fn := range opts {
		fn(&o)
	}
	if o.relayErr != nil {
		return nil, o.relayErr
	}
	if o.loopback && len(o.relays) > 0 {
		return nil, errors.New("relay assistance is unavailable in loopback-only mode")
	}
	ctx, cancel := context.WithCancel(context.Background())
	localDir := dataDir
	if localDir == "" {
		localDir = paths.Data()
	}
	if err := os.MkdirAll(localDir, storage.PrivateDirPerm); err != nil {
		cancel()
		return nil, fmt.Errorf("create data directory: %w", err)
	}
	journal, err := OpenRecoveryJournal(localDir)
	if err != nil {
		cancel()
		return nil, fmt.Errorf("recovery journal: %w", err)
	}

	priv := key
	if priv == nil {
		var err error
		priv, _, err = crypto.GenerateEd25519Key(rand.Reader)
		if err != nil {
			cancel()
			return nil, fmt.Errorf("generate ephemeral identity: %w", err)
		}
	}

	// One 256 KiB block plus its digest exceeds the default initial
	// window. Advertise room for several frames on a fresh TCP stream.
	// Keep the libp2p cap, resource accounting and QUIC settings intact.
	mux := *yamux.DefaultTransport
	mux.InitialStreamWindowSize = 1 << 20
	hostOpts := []libp2p.Option{
		libp2p.Muxer(yamux.ID, &mux),
		libp2p.Identity(priv),
		libp2p.NoListenAddrs,
	}
	if o.loopback {
		hostOpts = append(hostOpts, libp2p.DisableRelay())
	} else {
		hostOpts = append(hostOpts, libp2p.EnableRelay(), libp2p.EnableHolePunching(), libp2p.NATPortMap())
	}
	if len(o.relays) > 0 {
		hostOpts = append(hostOpts, libp2p.EnableAutoRelayWithStaticRelays(o.relays))
	}
	if o.dialTimeout > 0 {
		// Both, not just the general timeout: the swarm picks the shorter of
		// the two for a private address, and every device on the same LAN —
		// which is the case Lantern is built for — has only private addresses.
		hostOpts = append(hostOpts, libp2p.SwarmOpts(
			swarm.WithDialTimeout(o.dialTimeout),
			swarm.WithDialTimeoutLocal(o.dialTimeout),
		))
	}

	h, err := libp2p.New(hostOpts...)
	if err != nil {
		cancel()
		return nil, fmt.Errorf("create host: %w", err)
	}
	sw, ok := h.Network().(*swarm.Swarm)
	if !ok {
		cancel()
		return nil, errors.Join(fmt.Errorf("host network is %T, want *swarm.Swarm", h.Network()), h.Close())
	}
	if err := listenDualStack(o.loopback, port, sw.AddListenAddr); err != nil {
		cancel()
		return nil, errors.Join(fmt.Errorf("listen: %w", err), h.Close())
	}

	var dhtOpts []dht.Option
	dhtOpts = append(dhtOpts, dht.Mode(dht.ModeServer))

	// The sentinel BootstrapPeers{"none"} selects LAN-only mode: no public
	// bootstraps, mDNS plus local advertisements only. An empty slice
	// keeps the historical default of the public bootstraps.
	lanOnly := len(bootstrapPeers) == 1 && bootstrapPeers[0] == "none"
	if lanOnly {
		bootstrapPeers = nil
	} else if len(bootstrapPeers) == 0 {
		bootstrapPeers = DefaultBootstrapPeers
	}

	customSeeds := false
	var peers []peer.AddrInfo
	for _, bp := range bootstrapPeers {
		ma, err := multiaddr.NewMultiaddr(bp)
		if err != nil {
			continue
		}
		ai, err := peer.AddrInfoFromP2pAddr(ma)
		if err != nil {
			continue
		}
		peers = append(peers, *ai)
		customSeeds = customSeeds || !slices.Contains(DefaultBootstrapPeers, bp)
	}

	// Each BootstrapPeers option replaces the entire list.
	dhtOpts = append(dhtOpts, dht.BootstrapPeers(peers...))

	// dht.New stopped taking a context in v0.43: the DHT derives its own from
	// context.Background and cancels it in Close. Node.Close still closes the
	// DHT before the host, so the lifecycle is unchanged.
	d, err := dht.New(h, dhtOpts...)
	if err != nil {
		cancel()
		return nil, errors.Join(fmt.Errorf("create dht: %w", err), h.Close())
	}

	if err := d.Bootstrap(ctx); err != nil {
		cancel()
		return nil, errors.Join(fmt.Errorf("bootstrap dht: %w", err), h.Close())
	}

	node := &Node{
		Host:            h,
		DHT:             d,
		customSeeds:     customSeeds,
		ctx:             ctx,
		cancel:          cancel,
		localDir:        localDir,
		recoveryJournal: journal,
	}

	if !o.noMDNS {
		node.startMDNS()
	}
	return node, nil
}

// listenDualStack binds IPv4 and IPv6 TCP and QUIC listeners where the host
// supports them. The swarm's own Listen succeeds when any address works, which
// would hide a conflict on one family; binding each address explicitly lets
// unavailable families be skipped while real bind failures still fail the node.
func listenDualStack(loopback bool, port int, addListenAddr func(multiaddr.Multiaddr) error) error {
	ip4, ip6 := "0.0.0.0", "::"
	if loopback {
		ip4, ip6 = "127.0.0.1", "::1"
	}
	addrs := []string{
		fmt.Sprintf("/ip4/%s/tcp/%d", ip4, port),
		fmt.Sprintf("/ip4/%s/udp/%d/quic-v1", ip4, port),
		fmt.Sprintf("/ip6/%s/tcp/%d", ip6, port),
		fmt.Sprintf("/ip6/%s/udp/%d/quic-v1", ip6, port),
	}
	bound := 0
	var unavailable []error
	for _, addr := range addrs {
		ma, err := multiaddr.NewMultiaddr(addr)
		if err != nil {
			return err
		}
		if err := addListenAddr(ma); err != nil {
			if unavailableAddressFamily(err) {
				unavailable = append(unavailable, fmt.Errorf("%s: %w", addr, err))
				continue
			}
			return fmt.Errorf("listen %s: %w", addr, err)
		}
		bound++
	}
	if bound == 0 {
		return fmt.Errorf("no listeners succeeded: %w", errors.Join(unavailable...))
	}
	return nil
}

// unavailableAddressFamily reports whether a bind error means this host lacks
// the address family rather than that a listener could not be opened. Windows
// sockets return raw Winsock codes, which do not compare equal to the
// invented syscall.E* values in Go's syscall package.
func unavailableAddressFamily(err error) bool {
	if errors.Is(err, syscall.EAFNOSUPPORT) ||
		errors.Is(err, syscall.EPROTONOSUPPORT) ||
		errors.Is(err, syscall.EADDRNOTAVAIL) {
		return true
	}
	if runtime.GOOS == "windows" {
		var errno syscall.Errno
		if errors.As(err, &errno) {
			switch uintptr(errno) {
			case 10047, // WSAEAFNOSUPPORT
				10043, // WSAEPROTONOSUPPORT
				10049: // WSAEADDRNOTAVAIL
				return true
			}
		}
	}
	return false
}

// Tests substitute a service to exercise startup and shutdown without multicast.
var newMDNSService = func(n *Node) mdns.Service {
	return mdns.NewMdnsService(mdnsHost{n.Host}, "lantern", &mdnsDiscovery{node: n})
}

// SeenAddressTTL bounds how long an address learned from a network
// announcement is trusted without being seen again. It is short on
// purpose: a sighting is cheap to repeat, and a stale address wastes a dial
// that then has to time out.
const SeenAddressTTL = 10 * time.Minute

type mdnsDiscovery struct {
	node *Node
}

// HandlePeerFound records where a peer is; it does not connect to it.
//
// Connecting to every peer that announces itself made the number of
// connections grow with the square of the number of Lantern devices on the
// network — about 3 MB each, so hundreds of megabytes at twenty devices.
// It also meant a stranger running Lantern on the same Wi-Fi got a
// connection from us whether or not we had ever paired with them.
//
// Instead the address is cached for SeenAddressTTL, which is enough for
// resolvePeer to dial on demand, and the connection only happens when
// something is actually asked for. Recurring announcements keep the entry
// fresh for as long as the device is on the network.
func (m *mdnsDiscovery) HandlePeerFound(pi peer.AddrInfo) {
	if pi.ID == m.node.Host.ID() {
		return
	}
	if len(pi.Addrs) == 0 {
		return
	}
	m.node.Host.Peerstore().AddAddrs(pi.ID, pi.Addrs, SeenAddressTTL)
	_ = m.node.Host.Peerstore().Put(pi.ID, mdnsExpiryKey, time.Now().Add(SeenAddressTTL))
}

// Close cancels discovery, then closes the DHT and host, joining errors.
// A zero-value Node (as built in tests) is safe to close.
func (n *Node) Close() error {
	n.closeOnce.Do(func() {
		if n.cancel != nil {
			n.cancel()
		}
		var mdnsErr, dhtErr, hostErr error
		if n.mdnsDone != nil {
			<-n.mdnsDone
		}
		if n.mdnsService != nil {
			mdnsErr = n.mdnsService.Close()
		}
		if n.DHT != nil {
			dhtErr = n.DHT.Close()
		}
		if n.Host != nil {
			hostErr = n.Host.Close()
		}
		n.closeErr = errors.Join(mdnsErr, dhtErr, hostErr)
	})
	return n.closeErr
}

// GenerateCode mints a CodeBytes-entropy hex share code.
func GenerateCode() (string, error) {
	b := make([]byte, CodeBytes)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate code: %w", err)
	}
	return hex.EncodeToString(b), nil
}

// CodeHexLen is the length of a generated share code in characters.
const CodeHexLen = CodeBytes * 2

// NormalizeCode removes the spaces and dashes people add when reading a code
// aloud, and lowercases it. It does not decide whether the result is valid.
func NormalizeCode(code string) string {
	code = strings.TrimSpace(code)
	code = strings.ReplaceAll(code, "-", "")
	code = strings.ReplaceAll(code, " ", "")
	return strings.ToLower(code)
}

// ValidateCode reports whether code is a generated share code: exactly
// CodeHexLen lowercase hex characters. Anything else cannot name a share, so
// callers refuse it before starting a lookup that would wait for a peer that
// cannot exist.
func ValidateCode(code string) error {
	valid := len(code) == CodeHexLen
	for _, c := range code {
		if !('0' <= c && c <= '9') && !('a' <= c && c <= 'f') {
			valid = false
		}
	}
	if !valid {
		return fmt.Errorf("invalid share code %q: share codes are %d hex characters", code, CodeHexLen)
	}
	return nil
}

// AddStaticPeers records operator-configured peer addresses (the --peer
// flag) in the peerstore with a permanent TTL, and returns the ones that
// parsed. Each entry must be a full multiaddr ending in /p2p/<peer-id>;
// anything else is skipped.
//
// Unlike mDNS sightings, these come from the operator and are never expired,
// so resolvePeer can dial them on demand even on networks where discovery
// cannot cross (WSL2 NAT, Docker, corporate Wi-Fi that blocks multicast).
// Recording never connects: like HandlePeerFound, the connection happens
// only when something is actually asked for, or via the daemon's dial retry.
func (n *Node) AddStaticPeers(addrs []string) []peer.AddrInfo {
	var out []peer.AddrInfo
	for _, a := range addrs {
		ma, err := multiaddr.NewMultiaddr(strings.TrimSpace(a))
		if err != nil {
			continue
		}
		ai, err := peer.AddrInfoFromP2pAddr(ma)
		if err != nil {
			continue
		}
		n.Host.Peerstore().AddAddrs(ai.ID, ai.Addrs, peerstore.PermanentAddrTTL)
		out = append(out, *ai)
	}
	return out
}

// ConnectStaticRelays dials relay/bootstrap multiaddrs so nodes behind NAT
// can reserve circuits. Invalid entries are skipped; a nil/empty list is a
// no-op. Callers should pass a timeout context.
func (n *Node) ConnectStaticRelays(ctx context.Context, addrs []string) {
	for _, a := range addrs {
		ma, err := multiaddr.NewMultiaddr(a)
		if err != nil {
			continue
		}
		ai, err := peer.AddrInfoFromP2pAddr(ma)
		if err != nil {
			continue
		}
		_ = n.Host.Connect(ctx, *ai)
	}
}
