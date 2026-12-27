package p2p

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/protocol"
	"github.com/libp2p/go-libp2p/p2p/net/swarm"
	circuitclient "github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/client"
	circuitrelay "github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/relay"
	"github.com/multiformats/go-multiaddr"
)

// newRelayTestNode builds a loopback-only Node with the relay transport
// enabled. This is test-only wiring: production NewNode disables relay when
// ListenOnLoopback is set, and has no loopback listener with relay enabled.
// It lets the tests exercise production ConnectStaticRelays, ReadFS, and the
// FS handler against a real local relay without touching any non-loopback
// interface.
func newRelayTestNode(t *testing.T) *Node {
	t.Helper()
	h, err := libp2p.New(
		libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"),
		libp2p.EnableRelay(),
		libp2p.SwarmOpts(
			swarm.WithDialTimeout(testDialTimeout),
			swarm.WithDialTimeoutLocal(testDialTimeout),
		),
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close() })

	journal, err := OpenRecoveryJournal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	n := &Node{Host: h}
	n.SetRecoveryJournal(journal)
	return n
}

// loopbackRelay is a real libp2p circuit-v2 relay bound only to IPv4 loopback.
// The reservation address filter accepts loopback so the reservation response
// contains a dialable address; production relays normally filter to public
// addresses. Every option here is test-only.
type loopbackRelay struct {
	host    host.Host
	relay   *circuitrelay.Relay
	addr    string
	tcpPort string
	once    sync.Once
}

func newLoopbackRelay(t *testing.T, opts ...circuitrelay.Option) *loopbackRelay {
	t.Helper()
	h, err := libp2p.New(
		libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"),
		libp2p.DisableRelay(),
		libp2p.SwarmOpts(
			swarm.WithDialTimeout(testDialTimeout),
			swarm.WithDialTimeoutLocal(testDialTimeout),
		),
	)
	if err != nil {
		t.Fatal(err)
	}
	relayOpts := []circuitrelay.Option{
		circuitrelay.WithReservationAddressFilter(func(multiaddr.Multiaddr) bool { return true }),
	}
	relayOpts = append(relayOpts, opts...)
	r, err := circuitrelay.New(h, relayOpts...)
	if err != nil {
		_ = h.Close()
		t.Fatal(err)
	}
	full, err := peer.AddrInfoToP2pAddrs(&peer.AddrInfo{ID: h.ID(), Addrs: h.Addrs()})
	if err != nil || len(full) == 0 {
		_ = r.Close()
		_ = h.Close()
		t.Fatalf("relay has no dialable address: %v", err)
	}
	port, err := h.Addrs()[0].ValueForProtocol(multiaddr.P_TCP)
	if err != nil {
		_ = r.Close()
		_ = h.Close()
		t.Fatal(err)
	}
	fx := &loopbackRelay{host: h, relay: r, addr: full[0].String(), tcpPort: port}
	t.Cleanup(fx.Close)
	return fx
}

func (r *loopbackRelay) Close() {
	r.once.Do(func() {
		_ = r.relay.Close()
		_ = r.host.Close()
	})
}

func (r *loopbackRelay) peerInfo() peer.AddrInfo {
	return peer.AddrInfo{ID: r.host.ID(), Addrs: r.host.Addrs()}
}

func relayCircuitAddr(t *testing.T, relayFull string, target peer.ID) multiaddr.Multiaddr {
	t.Helper()
	addr, err := multiaddr.NewMultiaddr(fmt.Sprintf("%s/p2p-circuit/p2p/%s", relayFull, target))
	if err != nil {
		t.Fatalf("build circuit addr: %v", err)
	}
	return addr
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func singleConnTo(t *testing.T, n *Node, id peer.ID) network.Conn {
	t.Helper()
	conns := n.Host.Network().ConnsToPeer(id)
	if len(conns) != 1 {
		t.Fatalf("%s has %d connections to %s, want 1", n.Host.ID(), len(conns), id)
	}
	return conns[0]
}

func assertCircuitConn(t *testing.T, conn network.Conn, relay *loopbackRelay, wantData uint64, wantDuration time.Duration, wantTransport string) {
	t.Helper()
	addr := conn.RemoteMultiaddr()
	if _, err := addr.ValueForProtocol(multiaddr.P_CIRCUIT); err != nil {
		t.Fatalf("remote multiaddr %s did not report p2p-circuit: %v", addr, err)
	}
	port, err := addr.ValueForProtocol(multiaddr.P_TCP)
	if err != nil || port != relay.tcpPort {
		t.Fatalf("remote multiaddr %s has relay TCP port %q, want %s (err=%v)", addr, port, relay.tcpPort, err)
	}
	relayID, err := addr.ValueForProtocol(multiaddr.P_P2P)
	if err != nil || relayID != relay.host.ID().String() {
		t.Fatalf("remote multiaddr %s has relay peer %q, want %s (err=%v)", addr, relayID, relay.host.ID(), err)
	}
	if got := conn.ConnState().Transport; got != wantTransport {
		t.Fatalf("connection transport = %q, want %q", got, wantTransport)
	}
	stat := conn.Stat()
	if !stat.Limited {
		t.Fatal("circuit connection was not marked limited despite relay limits")
	}
	gotDuration, ok := stat.Extra[circuitclient.StatLimitDuration].(time.Duration)
	if !ok || gotDuration != wantDuration {
		t.Fatalf("connection duration limit = %v (present=%v), want %v", stat.Extra[circuitclient.StatLimitDuration], ok, wantDuration)
	}
	gotData, ok := stat.Extra[circuitclient.StatLimitData].(uint64)
	if !ok || gotData != wantData {
		t.Fatalf("connection data limit = %v (present=%v), want %d", stat.Extra[circuitclient.StatLimitData], ok, wantData)
	}
}

// ConnectStaticRelays only dials the relay. It neither reserves a slot nor
// makes a circuit dial work, even on a host with the relay transport enabled.
func TestConnectStaticRelaysDialsWithoutReservingCircuit(t *testing.T) {
	relay := newLoopbackRelay(t, circuitrelay.WithInfiniteLimits())
	requester := newRelayTestNode(t)
	observer := newRelayTestNode(t)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	requester.ConnectStaticRelays(ctx, []string{"not-a-peer", relay.addr})

	conn := singleConnTo(t, requester, relay.host.ID())
	if _, err := conn.RemoteMultiaddr().ValueForProtocol(multiaddr.P_CIRCUIT); err == nil {
		t.Fatalf("relay connection unexpectedly used a circuit: %s", conn.RemoteMultiaddr())
	}
	if _, err := conn.RemoteMultiaddr().ValueForProtocol(multiaddr.P_TCP); err != nil {
		t.Fatalf("relay connection %s is not a direct TCP connection: %v", conn.RemoteMultiaddr(), err)
	}
	if got := conn.ConnState().Transport; got != "tcp" {
		t.Fatalf("relay connection transport = %q, want tcp", got)
	}
	if conn.Stat().Limited {
		t.Fatal("direct connection to the relay should not be limited")
	}

	circuitAddr := relayCircuitAddr(t, relay.addr, requester.Host.ID())
	dialCtx, dialCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer dialCancel()
	err := observer.Host.Connect(dialCtx, peer.AddrInfo{
		ID:    requester.Host.ID(),
		Addrs: []multiaddr.Multiaddr{circuitAddr},
	})
	if err == nil {
		t.Fatal("circuit dial succeeded even though ConnectStaticRelays never reserved a slot")
	}
	if !strings.Contains(err.Error(), "NO_RESERVATION") {
		t.Fatalf("circuit dial error = %v, want NO_RESERVATION", err)
	}
}

// Explicit test-only client.Reserve and circuit dialing show the actual relay
// transport on both ends: loopback relay address and ID in RemoteMultiaddr,
// the dialing side's p2p-circuit transport state, and the relay's duration/data
// limits carried on the limited connection at both ends.
func TestExplicitReservationCircuitDialObservesTransportAndLimit(t *testing.T) {
	const limitData uint64 = 32 * 1024
	const limitDuration = 30 * time.Second
	rc := circuitrelay.DefaultResources()
	rc.Limit = &circuitrelay.RelayLimit{Duration: limitDuration, Data: int64(limitData)}
	relay := newLoopbackRelay(t, circuitrelay.WithResources(rc))
	provider := newRelayTestNode(t)
	requester := newRelayTestNode(t)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Product code does not call Reserve; this explicit call is test-only.
	rsvp, err := circuitclient.Reserve(ctx, provider.Host, relay.peerInfo())
	if err != nil {
		t.Fatalf("reserve circuit slot: %v", err)
	}
	if rsvp.Voucher == nil {
		t.Fatal("reservation has no voucher")
	}
	if !rsvp.Expiration.After(time.Now()) {
		t.Fatalf("reservation expiration %s is not in the future", rsvp.Expiration)
	}
	reportedRelay := false
	for _, addr := range rsvp.Addrs {
		if id, err := peer.IDFromP2PAddr(addr); err == nil && id == relay.host.ID() {
			reportedRelay = true
			break
		}
	}
	if !reportedRelay {
		t.Fatalf("reservation addresses %v do not include relay %s", rsvp.Addrs, relay.host.ID())
	}

	requester.ConnectStaticRelays(ctx, []string{relay.addr})
	circuitAddr := relayCircuitAddr(t, relay.addr, provider.Host.ID())
	if err := requester.Host.Connect(ctx, peer.AddrInfo{
		ID:    provider.Host.ID(),
		Addrs: []multiaddr.Multiaddr{circuitAddr},
	}); err != nil {
		t.Fatalf("circuit dial to reserved provider: %v", err)
	}

	reqConn := singleConnTo(t, requester, provider.Host.ID())
	// The dialing side reports the circuit transport in ConnState.
	assertCircuitConn(t, reqConn, relay, limitData, limitDuration, "p2p-circuit")
	if got := requester.Host.Network().Connectedness(provider.Host.ID()); got != network.Limited {
		t.Fatalf("requester connectedness = %s, want %s", got, network.Limited)
	}

	providerConn := singleConnTo(t, provider, requester.Host.ID())
	// The accepting side still reports the relay's address and limits, while
	// this libp2p version's ConnState inherits the underlying TCP transport.
	assertCircuitConn(t, providerConn, relay, limitData, limitDuration, "tcp")
	if got := provider.Host.Network().Connectedness(requester.Host.ID()); got != network.Limited {
		t.Fatalf("provider connectedness = %s, want %s", got, network.Limited)
	}
}

func TestVerifiedFSReadOverCircuitAndDirectRecovery(t *testing.T) {
	rc := circuitrelay.DefaultResources()
	rc.Limit = &circuitrelay.RelayLimit{Duration: 30 * time.Second, Data: 32 * 1024}
	relay := newLoopbackRelay(t, circuitrelay.WithResources(rc))
	provider := newRelayTestNode(t)
	requester := newRelayTestNode(t)

	root := t.TempDir()
	small := bytes.Repeat([]byte("0123456789abcdef"), 64) // 1 KiB
	large := bytes.Repeat(small, 64)                      // 64 KiB, over relay data cap
	smallPath := filepath.Join(root, "small.bin")
	largePath := filepath.Join(root, "large.bin")
	if err := os.WriteFile(smallPath, small, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(largePath, large, 0600); err != nil {
		t.Fatal(err)
	}
	provider.SetReadAccess(allowRootsFor([]string{root}, requester.Host.ID().String()))
	// Keep the remote side passive so its reset cannot race local refusal.
	protocols := []protocol.ID{FSProtocolID, ListProtocolID, ProtocolID}
	for _, proto := range protocols {
		provider.Host.SetStreamHandler(proto, func(s network.Stream) {
			defer s.Close()
			_ = s.SetDeadline(time.Now().Add(2 * time.Second))
			var b [1]byte
			if n, _ := s.Read(b[:]); n != 0 {
				t.Errorf("received request on limited %s stream", proto)
			}
		})
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := circuitclient.Reserve(ctx, provider.Host, relay.peerInfo()); err != nil {
		t.Fatalf("reserve circuit slot: %v", err)
	}
	requester.ConnectStaticRelays(ctx, []string{relay.addr})
	circuitAddr := relayCircuitAddr(t, relay.addr, provider.Host.ID())
	if err := requester.Host.Connect(ctx, peer.AddrInfo{
		ID:    provider.Host.ID(),
		Addrs: []multiaddr.Multiaddr{circuitAddr},
	}); err != nil {
		t.Fatalf("circuit dial to reserved provider: %v", err)
	}
	pi := peer.AddrInfo{ID: provider.Host.ID(), Addrs: []multiaddr.Multiaddr{circuitAddr}}

	// Unmodified production ReadFS context: only a limited relay connection
	// exists, so opening the FS stream waits for a direct connection and times
	// out. No product feature is enabled here.
	blockedCtx, blockedCancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	_, _, _, _, blockedErr := requester.ReadFS(blockedCtx, pi, FSRequest{Op: OpRead, Path: smallPath})
	blockedCancel()
	if blockedErr == nil {
		t.Fatal("unmodified ReadFS unexpectedly read over a limited circuit connection")
	}
	if !errors.Is(blockedErr, context.DeadlineExceeded) && !strings.Contains(blockedErr.Error(), "limited") {
		t.Fatalf("unmodified ReadFS error = %v, want waiting for direct/limited refusal", blockedErr)
	}

	allowedCtx := network.WithAllowLimitedConn(ctx, "exercise limited payload guards")
	_, err := requester.ReadFSResult(allowedCtx, pi, FSRequest{Op: OpRead, Path: smallPath})
	if !errors.Is(err, errLimitedPayload) {
		t.Fatalf("explicitly allowed circuit read: %v, want local refusal", err)
	}

	if _, _, err := requester.WriteFS(allowedCtx, pi, filepath.Join(root, "push.bin"), small, false); !errors.Is(err, errLimitedPayload) {
		t.Fatalf("push: %v, want local refusal", err)
	}
	if _, err := requester.ListRemote(allowedCtx, pi, root); !errors.Is(err, errLimitedPayload) {
		t.Fatalf("list: %v, want local refusal", err)
	}
	if _, err := requester.ResolveShare(allowedCtx, pi, "test-code"); !errors.Is(err, errLimitedPayload) {
		t.Fatalf("resolve share: %v, want local refusal", err)
	}
	if err := requester.receiveFile(allowedCtx, pi, "test-code", t.TempDir(), nil); !errors.Is(err, errLimitedPayload) {
		t.Fatalf("download: %v, want local refusal", err)
	}

	// Bypass the outbound guard. Each handler must reset before receiving a request.
	provider.RegisterFSHandler()
	provider.RegisterListHandler()
	provider.Host.SetStreamHandler(ProtocolID, provider.serveShare)
	for _, proto := range protocols {
		s, err := requester.Host.NewStream(allowedCtx, pi.ID, proto)
		if err != nil {
			t.Fatalf("open raw %s: %v", proto, err)
		}
		if err := s.SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
			t.Fatal(err)
		}
		var b [1]byte
		_, err = s.Read(b[:])
		_ = s.Close()
		if !errors.Is(err, network.ErrReset) {
			t.Fatalf("%s before request: %v, want reset", proto, err)
		}
	}

	// Remove the relay and its circuit connection, then recover with a direct
	// static peer address. This path uses normal production contexts.
	relay.Close()
	_ = requester.Host.Network().ClosePeer(provider.Host.ID())
	deadline := time.Now().Add(2 * time.Second)
	for len(requester.Host.Network().ConnsToPeer(provider.Host.ID())) > 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if conns := requester.Host.Network().ConnsToPeer(provider.Host.ID()); len(conns) != 0 {
		t.Fatalf("circuit connection still present after relay close: %d", len(conns))
	}

	requester.Host.Peerstore().ClearAddrs(provider.Host.ID())
	directFull, err := peer.AddrInfoToP2pAddrs(&peer.AddrInfo{ID: provider.Host.ID(), Addrs: provider.Host.Addrs()})
	if err != nil || len(directFull) == 0 {
		t.Fatalf("provider has no direct address: %v", err)
	}
	added := requester.AddStaticPeers([]string{directFull[0].String()})
	if len(added) != 1 {
		t.Fatalf("direct static peer was not accepted: %+v", added)
	}

	directCtx, directCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer directCancel()
	res, err := requester.ReadFSResult(directCtx, added[0], FSRequest{Op: OpRead, Path: largePath})
	if err != nil {
		t.Fatalf("direct recovery read failed: %v", err)
	}
	if !bytes.Equal(res.Data, large) {
		t.Fatalf("direct recovery read returned %d bytes, want %d", len(res.Data), len(large))
	}
	if res.SHA256 != sha256Hex(large) {
		t.Fatalf("direct recovery digest = %q, want %q", res.SHA256, sha256Hex(large))
	}
	if !res.EOF {
		t.Fatal("direct recovery read did not reach EOF")
	}

	conn := singleConnTo(t, requester, provider.Host.ID())
	if _, err := conn.RemoteMultiaddr().ValueForProtocol(multiaddr.P_CIRCUIT); err == nil {
		t.Fatalf("direct recovery still used a circuit: %s", conn.RemoteMultiaddr())
	}
	if conn.Stat().Limited {
		t.Fatal("direct recovery connection is limited")
	}
	if got := conn.ConnState().Transport; got != "tcp" {
		t.Fatalf("direct recovery transport = %q, want tcp", got)
	}
}
