package lantern

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/protocol"
	mocknet "github.com/libp2p/go-libp2p/p2p/net/mock"
	"github.com/libp2p/go-libp2p/p2p/protocol/identify"
	"github.com/libp2p/go-libp2p/p2p/protocol/ping"
	"github.com/multiformats/go-multiaddr"
	"github.com/multiformats/go-multistream"
	"github.com/shx-dow/lantern-go/internal/p2p"
	"github.com/shx-dow/lantern-go/internal/testutil"
)

func newProbeMockPair(t *testing.T) (*Lantern, host.Host, peer.ID) {
	t.Helper()
	net := mocknet.New()
	t.Cleanup(func() { _ = net.Close() })
	caller, err := net.GenPeer()
	if err != nil {
		t.Fatal(err)
	}
	server, err := net.GenPeer()
	if err != nil {
		t.Fatal(err)
	}
	// Stop background Identify pushes before dialing. Mocknet still runs
	// the initial Identify exchange in both directions on connect.
	for _, h := range []host.Host{caller, server} {
		if err := h.(interface{ IDService() identify.IDService }).IDService().Close(); err != nil {
			t.Fatal(err)
		}
	}
	if err := net.LinkAll(); err != nil {
		t.Fatal(err)
	}
	caller.Peerstore().AddAddrs(server.ID(), server.Addrs(), time.Minute)
	return &Lantern{node: &p2p.Node{Host: caller}}, server, server.ID()
}

func resolveProbePair(t *testing.T, ctx context.Context, ln *Lantern, server host.Host) {
	t.Helper()
	if _, err := ln.resolvePeer(ctx, server.ID().String()); err != nil {
		t.Fatal(err)
	}
	// Connect waits for local Identify only. The reverse stream can still
	// look like a transfer while its protocol is being negotiated.
	conns := server.Network().ConnsToPeer(ln.node.Host.ID())
	if len(conns) != 1 {
		t.Fatalf("server connections = %d, want 1", len(conns))
	}
	ids := server.(interface{ IDService() identify.IDService }).IDService()
	select {
	case <-ids.IdentifyWait(conns[0]):
	case <-ctx.Done():
		t.Fatalf("waiting for server identify: %v", ctx.Err())
	}
}

func countingPingHandler(count *atomic.Int64) network.StreamHandler {
	return func(s network.Stream) {
		count.Add(1)
		defer s.Close()
		buf := make([]byte, ping.PingSize)
		for {
			if _, err := io.ReadFull(s, buf); err != nil {
				return
			}
			if _, err := s.Write(buf); err != nil {
				return
			}
		}
	}
}

func TestResolvePeerCachesHealthyConnectionAcrossAddressChanges(t *testing.T) {
	ln, server, id := newProbeMockPair(t)
	var pings atomic.Int64
	server.SetStreamHandler(pingProtocol, countingPingHandler(&pings))

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	resolveProbePair(t, ctx, ln, server)
	conns := ln.node.Host.Network().ConnsToPeer(id)
	if len(conns) != 1 {
		t.Fatalf("connections = %d, want 1", len(conns))
	}
	connID := conns[0].ID()
	for i := 0; i < 5; i++ {
		if _, err := ln.resolvePeer(ctx, id.String()); err != nil {
			t.Fatal(err)
		}
	}
	if got := pings.Load(); got != 0 {
		t.Fatalf("healthy reuse probed %d times, want 0", got)
	}

	// A newly learned address alone is not proof of a stale connection. It
	// triggers one validation, which succeeds and leaves the connection alone.
	extra, err := multiaddr.NewMultiaddr("/ip4/192.0.2.77/tcp/4001")
	if err != nil {
		t.Fatal(err)
	}
	ln.node.Host.Peerstore().AddAddr(id, extra, time.Minute)
	if _, err := ln.resolvePeer(ctx, id.String()); err != nil {
		t.Fatal(err)
	}
	if got := pings.Load(); got != 1 {
		t.Fatalf("address change probes = %d, want 1", got)
	}
	conns = ln.node.Host.Network().ConnsToPeer(id)
	if len(conns) != 1 || conns[0].ID() != connID {
		t.Fatalf("healthy connection was replaced after an address addition")
	}
	for i := 0; i < 3; i++ {
		if _, err := ln.resolvePeer(ctx, id.String()); err != nil {
			t.Fatal(err)
		}
	}
	if got := pings.Load(); got != 1 {
		t.Fatalf("cached healthy connection was re-probed: %d", got)
	}
}

func TestResolvePeerLeavesActiveStreamConnectionAlone(t *testing.T) {
	ln, server, id := newProbeMockPair(t)
	var pings atomic.Int64
	server.SetStreamHandler(pingProtocol, countingPingHandler(&pings))
	holdProtocol := protocol.ID("/lantern/test/hold")
	server.SetStreamHandler(holdProtocol, func(s network.Stream) {
		_, _ = io.Copy(io.Discard, s)
		_ = s.Close()
	})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	resolveProbePair(t, ctx, ln, server)
	conns := ln.node.Host.Network().ConnsToPeer(id)
	if len(conns) != 1 {
		t.Fatalf("connections = %d, want 1", len(conns))
	}
	conn := conns[0]
	active, err := conn.NewStream(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := multistream.SelectOneOf([]protocol.ID{holdProtocol}, active); err != nil {
		t.Fatal(err)
	}
	defer active.Reset()

	extra, err := multiaddr.NewMultiaddr("/ip4/192.0.2.78/tcp/4001")
	if err != nil {
		t.Fatal(err)
	}
	ln.node.Host.Peerstore().AddAddr(id, extra, time.Minute)
	if _, err := ln.resolvePeer(ctx, id.String()); err != nil {
		t.Fatal(err)
	}
	if got := pings.Load(); got != 0 {
		t.Fatalf("connection with active stream was probed %d times, want 0", got)
	}
	if conn.IsClosed() {
		t.Fatal("connection carrying an active stream was closed")
	}

	_ = active.Reset()
	if _, err := ln.resolvePeer(ctx, id.String()); err != nil {
		t.Fatal(err)
	}
	if got := pings.Load(); got != 1 {
		t.Fatalf("idle suspect connection probes = %d, want 1", got)
	}
	if conn.IsClosed() {
		t.Fatal("healthy connection was closed after validation")
	}
}

func TestResolvePeerHonorsCanceledProbeWithoutClosingConnection(t *testing.T) {
	ln, server, id := newProbeMockPair(t)
	var pings atomic.Int64
	server.SetStreamHandler(pingProtocol, countingPingHandler(&pings))

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	resolveProbePair(t, ctx, ln, server)
	conns := ln.node.Host.Network().ConnsToPeer(id)
	if len(conns) != 1 {
		t.Fatalf("connections = %d, want 1", len(conns))
	}
	conn := conns[0]

	extra, err := multiaddr.NewMultiaddr("/ip4/192.0.2.79/tcp/4001")
	if err != nil {
		t.Fatal(err)
	}
	ln.node.Host.Peerstore().AddAddr(id, extra, time.Minute)
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	server.SetStreamHandler(pingProtocol, func(s network.Stream) {
		<-release
		_ = s.Reset()
	})

	shortCtx, shortCancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer shortCancel()
	start := time.Now()
	_, err = ln.resolvePeer(shortCtx, id.String())
	elapsed := time.Since(start)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("resolvePeer error = %v, want context deadline exceeded", err)
	}
	if elapsed >= connectionProbeTimeout {
		t.Fatalf("canceled probe waited %s, want less than %s", elapsed, connectionProbeTimeout)
	}
	if conn.IsClosed() {
		t.Fatal("canceled probe closed an unproven connection")
	}
	if got := ln.node.Host.Network().Connectedness(id); got != network.Connected {
		t.Fatalf("connectedness after canceled probe = %s, want connected", got)
	}
}

func TestResolvePeerWaitsForProbeAndKeepsResetConnection(t *testing.T) {
	ln, server, id := newProbeMockPair(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	resolveProbePair(t, ctx, ln, server)
	conn := ln.directConnections(id)[0]
	ln.knownAddrs = func(string) []string { return []string{"/ip4/127.0.0.1/tcp/4001"} }
	started, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	server.SetStreamHandler(pingProtocol, func(s network.Stream) {
		once.Do(func() { close(started) })
		select {
		case <-release:
		case <-ctx.Done():
		}
		_ = s.Reset()
	})
	result := make(chan error, 1)
	go func() {
		_, err := ln.resolvePeer(ctx, id.String())
		result <- err
	}()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	waiter, stop := context.WithTimeout(ctx, 150*time.Millisecond)
	defer stop()
	if _, err := ln.resolvePeer(waiter, id.String()); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("waiter returned %v, want deadline exceeded", err)
	}
	close(release)
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	var pings atomic.Int64
	server.SetStreamHandler(pingProtocol, countingPingHandler(&pings))
	if _, err := ln.resolvePeer(ctx, id.String()); err != nil {
		t.Fatal(err)
	}
	if conn.IsClosed() || pings.Load() != 1 {
		t.Fatalf("after reset: original closed=%v, follow-up pings=%d", conn.IsClosed(), pings.Load())
	}
}

func TestResolvePeerReplacesStaleConnectionBeforeRead(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "notes.txt")
	const content = "recovered through fresh address"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	serverDir := t.TempDir()
	oldPort := testutil.FreeLoopbackPort(t, 0)
	oldServer, err := New(Config{
		Port:         oldPort,
		LoopbackOnly: true,
		DataDir:      serverDir,
		Bootstrap:    []string{"none"},
		DialTimeout:  10 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = oldServer.Close() })
	oldServer.Node().SetReadAccess(func(string) []string { return []string{root} })
	serverID := oldServer.Node().Host.ID()

	proxy := startUDPBlackholeProxy(t, oldPort)
	proxyAddr, err := multiaddr.NewMultiaddr(fmt.Sprintf("/ip4/127.0.0.1/udp/%d/quic-v1", proxy.port()))
	if err != nil {
		t.Fatal(err)
	}
	receiver, err := New(Config{
		LoopbackOnly: true,
		DataDir:      t.TempDir(),
		Bootstrap:    []string{"none"},
		DialTimeout:  10 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = receiver.Close() })
	receiver.WithKnownAddrs(func(peerID string) []string {
		if peerID == serverID.String() {
			return []string{proxyAddr.String()}
		}
		return nil
	})

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	for attempt := 0; attempt < 2; attempt++ {
		res, err := receiver.ReadRemote(ctx, serverID.String(), path, 0, 0)
		if err != nil || string(res.Data) != content {
			t.Fatalf("initial read %d: data=%q err=%v", attempt, res.Data, err)
		}
	}
	conns := receiver.Node().Host.Network().ConnsToPeer(serverID)
	if len(conns) == 0 {
		t.Fatal("receiver has no connection after initial read")
	}
	oldConn := conns[0]
	if at := remotePort(t, oldConn.RemoteMultiaddr()); at != proxy.port() {
		t.Fatalf("initial connection remote port = %d, want proxy port %d", at, proxy.port())
	}

	// Make the existing QUIC path silently dead while leaving its local
	// connection state connected, then bring the same identity back on a new
	// port and let discovery supply that fresh address.
	proxy.block()
	if err := oldServer.Close(); err != nil {
		t.Fatalf("close old server: %v", err)
	}
	newPort := testutil.FreeLoopbackPort(t, oldPort, proxy.port())
	newServer, err := New(Config{
		Port:         newPort,
		LoopbackOnly: true,
		DataDir:      serverDir,
		Bootstrap:    []string{"none"},
		DialTimeout:  10 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = newServer.Close() })
	newServer.Node().SetReadAccess(func(string) []string { return []string{root} })
	if newServer.Node().Host.ID() != serverID {
		t.Fatalf("restarted peer ID = %s, want %s", newServer.Node().Host.ID(), serverID)
	}
	receiver.Node().Host.Peerstore().AddAddrs(serverID, newServer.Node().Host.Addrs(), time.Minute)

	start := time.Now()
	res, err := receiver.ReadRemote(ctx, serverID.String(), path, 0, 0)
	elapsed := time.Since(start)
	if err != nil || string(res.Data) != content {
		t.Fatalf("read after restart: data=%q err=%v", res.Data, err)
	}
	if elapsed >= 15*time.Second {
		t.Fatalf("stale recovery took %s", elapsed)
	}
	if !oldConn.IsClosed() {
		t.Fatal("stale connection remained open after recovery")
	}
	conns = receiver.Node().Host.Network().ConnsToPeer(serverID)
	if len(conns) == 0 {
		t.Fatal("receiver did not reconnect after retiring stale connection")
	}
	for _, conn := range conns {
		if conn.ID() == oldConn.ID() {
			t.Fatal("receiver reused the stale connection")
		}
		if at := remotePort(t, conn.RemoteMultiaddr()); at != newPort {
			t.Fatalf("recovered connection remote port = %d, want %d", at, newPort)
		}
	}
}

func TestReadRemoteDoesNotReplayAfterRequestSent(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "notes.txt")
	if err := os.WriteFile(path, []byte("content"), 0o600); err != nil {
		t.Fatal(err)
	}
	sender, err := New(Config{
		LoopbackOnly: true,
		DataDir:      t.TempDir(),
		Bootstrap:    []string{"none"},
		DialTimeout:  10 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sender.Close() })
	sender.Node().SetReadAccess(func(string) []string { return []string{root} })

	var requests atomic.Int64
	sender.Node().Host.SetStreamHandler(p2p.FSProtocolID, func(s network.Stream) {
		_ = s.SetDeadline(time.Now().Add(5 * time.Second))
		var first [1]byte
		if _, err := s.Read(first[:]); err == nil {
			requests.Add(1)
		}
		_ = s.Reset()
	})

	receiver, err := New(Config{
		LoopbackOnly: true,
		DataDir:      t.TempDir(),
		Bootstrap:    []string{"none"},
		DialTimeout:  10 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = receiver.Close() })
	senderID := sender.Node().Host.ID()
	receiver.WithKnownAddrs(func(peerID string) []string {
		if peerID == senderID.String() {
			addrs := make([]string, 0, len(sender.Node().Host.Addrs()))
			for _, addr := range sender.Node().Host.Addrs() {
				addrs = append(addrs, addr.String())
			}
			return addrs
		}
		return nil
	})

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if _, err := receiver.ReadRemote(ctx, senderID.String(), path, 0, 0); err == nil {
		t.Fatal("read succeeded despite rejected request")
	}
	if got := requests.Load(); got != 1 {
		t.Fatalf("filesystem requests = %d, want exactly 1 without replay", got)
	}
}

func TestClassifyProbeErrorIsConservative(t *testing.T) {
	parent, cancelParent := context.WithTimeout(context.Background(), time.Minute)
	defer cancelParent()
	probe, cancelProbe := context.WithTimeout(parent, time.Minute)
	defer cancelProbe()
	canceled, cancel := context.WithCancel(parent)
	cancel()

	cases := []struct {
		name string
		ctx  context.Context
		err  error
		want probeVerdict
	}{
		{"healthy", parent, nil, probeHealthy},
		{"arbitrary local error", parent, errors.New("local stream failure"), probeInconclusive},
		{"resource limit", parent, network.ErrResourceLimitExceeded, probeInconclusive},
		{"resource scope closed", parent, network.ErrResourceScopeClosed, probeInconclusive},
		{"timeout", parent, context.DeadlineExceeded, probeStale},
		{"deadline", parent, os.ErrDeadlineExceeded, probeStale},
		{"eof", parent, io.EOF, probeInconclusive},
		{"short reply", parent, io.ErrUnexpectedEOF, probeInconclusive},
		{"reset", parent, network.ErrReset, probeInconclusive},
		{"protocol rejected", parent, multistream.ErrNotSupported[protocol.ID]{Protos: []protocol.ID{"x"}}, probeHealthy},
		{"unrecognized response", parent, multistream.ErrUnrecognizedResponse[protocol.ID]{Actual: "x", Expected: "y"}, probeHealthy},
		{"parent canceled", canceled, context.DeadlineExceeded, probeCanceled},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			probeCtx := probe
			if tc.name == "parent canceled" {
				probeCtx = canceled
			}
			if got := classifyProbeError(tc.ctx, probeCtx, tc.err); got != tc.want {
				t.Fatalf("classifyProbeError(%q) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}

func TestResolvePeerTreatsUnsupportedPingAsHealthyConnection(t *testing.T) {
	ln, server, id := newProbeMockPair(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	resolveProbePair(t, ctx, ln, server)
	conns := ln.node.Host.Network().ConnsToPeer(id)
	if len(conns) != 1 {
		t.Fatalf("connections = %d, want 1", len(conns))
	}
	connID := conns[0].ID()

	extra, err := multiaddr.NewMultiaddr("/ip4/192.0.2.80/tcp/4001")
	if err != nil {
		t.Fatal(err)
	}
	ln.node.Host.Peerstore().AddAddr(id, extra, time.Minute)
	if _, err := ln.resolvePeer(ctx, id.String()); err != nil {
		t.Fatal(err)
	}
	conns = ln.node.Host.Network().ConnsToPeer(id)
	if len(conns) != 1 || conns[0].ID() != connID {
		t.Fatal("protocol rejection replaced a healthy connection")
	}
}

func TestResolvePeerDoesNotStoreValidationForUnresolvedPeer(t *testing.T) {
	ln, _, _ := newProbeMockPair(t)
	_, _, unknown := newProbeMockPair(t)
	ln.WithKnownAddrs(func(string) []string { return nil })
	if _, err := ln.resolvePeer(context.Background(), unknown.String()); err == nil {
		t.Fatal("expected unresolved peer to fail")
	}
	if _, err := ln.node.Host.Peerstore().Get(unknown, connectionValidationKey); err == nil {
		t.Fatal("failed resolution stored per-peer validation state")
	}
}

func remotePort(t *testing.T, addr multiaddr.Multiaddr) int {
	t.Helper()
	for _, code := range []int{multiaddr.P_TCP, multiaddr.P_UDP} {
		raw, err := addr.ValueForProtocol(code)
		if err != nil {
			continue
		}
		var port int
		if _, err := fmt.Sscanf(raw, "%d", &port); err != nil || port <= 0 {
			t.Fatalf("address %s has invalid port %q", addr, raw)
		}
		return port
	}
	t.Fatalf("address %s has no TCP or UDP port", addr)
	return 0
}

type udpBlackholeProxy struct {
	listener  *net.UDPConn
	target    *net.UDPAddr
	mu        sync.Mutex
	blocked   bool
	upstreams map[string]*net.UDPConn
}

func startUDPBlackholeProxy(t *testing.T, targetPort int) *udpBlackholeProxy {
	t.Helper()
	listener, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	target, err := net.ResolveUDPAddr("udp4", fmt.Sprintf("127.0.0.1:%d", targetPort))
	if err != nil {
		_ = listener.Close()
		t.Fatal(err)
	}
	proxy := &udpBlackholeProxy{
		listener:  listener,
		target:    target,
		upstreams: make(map[string]*net.UDPConn),
	}
	go proxy.forwardClientToServer()
	t.Cleanup(proxy.close)
	return proxy
}

func (p *udpBlackholeProxy) port() int {
	return p.listener.LocalAddr().(*net.UDPAddr).Port
}

func (p *udpBlackholeProxy) block() {
	p.mu.Lock()
	p.blocked = true
	p.mu.Unlock()
}

func (p *udpBlackholeProxy) close() {
	_ = p.listener.Close()
	p.mu.Lock()
	for _, upstream := range p.upstreams {
		_ = upstream.Close()
	}
	p.upstreams = make(map[string]*net.UDPConn)
	p.mu.Unlock()
}

func (p *udpBlackholeProxy) forwardClientToServer() {
	buf := make([]byte, 1<<16)
	for {
		n, clientAddr, err := p.listener.ReadFromUDP(buf)
		if err != nil {
			return
		}
		key := clientAddr.String()
		p.mu.Lock()
		blocked := p.blocked
		var upstream *net.UDPConn
		if !blocked {
			upstream = p.upstreams[key]
			if upstream == nil {
				upstream, err = net.DialUDP("udp4", nil, p.target)
				if err == nil {
					p.upstreams[key] = upstream
					go p.forwardServerToClient(upstream, clientAddr)
				}
			}
		}
		p.mu.Unlock()
		if blocked || upstream == nil {
			continue
		}
		_, _ = upstream.Write(buf[:n])
	}
}

func (p *udpBlackholeProxy) forwardServerToClient(upstream *net.UDPConn, clientAddr *net.UDPAddr) {
	buf := make([]byte, 1<<16)
	for {
		n, err := upstream.Read(buf)
		if err != nil {
			return
		}
		p.mu.Lock()
		blocked := p.blocked
		p.mu.Unlock()
		if blocked {
			continue
		}
		_, _ = p.listener.WriteToUDP(buf[:n], clientAddr)
	}
}
