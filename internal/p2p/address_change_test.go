package p2p

import (
	"context"
	"fmt"
	"net"
	"sort"
	"strconv"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/multiformats/go-multiaddr"
)

func mustMultiaddr(t *testing.T, raw string) multiaddr.Multiaddr {
	t.Helper()
	addr, err := multiaddr.NewMultiaddr(raw)
	if err != nil {
		t.Fatalf("parse multiaddr %q: %v", raw, err)
	}
	return addr
}

func sortedAddrKeys(set map[string]bool) []string {
	keys := make([]string, 0, len(set))
	for key := range set {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func assertPeerAddrs(t *testing.T, n *Node, id peer.ID, want ...multiaddr.Multiaddr) {
	t.Helper()
	gotSet := make(map[string]bool)
	for _, addr := range n.Host.Peerstore().Addrs(id) {
		gotSet[addr.String()] = true
	}
	wantSet := make(map[string]bool, len(want))
	for _, addr := range want {
		wantSet[addr.String()] = true
	}
	if len(gotSet) != len(wantSet) {
		t.Fatalf("peerstore addresses = %v, want %v", sortedAddrKeys(gotSet), sortedAddrKeys(wantSet))
	}
	for addr := range wantSet {
		if !gotSet[addr] {
			t.Fatalf("peerstore addresses = %v, want %v", sortedAddrKeys(gotSet), sortedAddrKeys(wantSet))
		}
	}
}

func assertNotConnected(t *testing.T, n *Node, id peer.ID) {
	t.Helper()
	if got := n.Host.Network().Connectedness(id); got == network.Connected {
		t.Fatalf("observer connected to %s", id)
	}
	if conns := n.Host.Network().Conns(); len(conns) != 0 {
		t.Fatalf("observer has %d connections, want none", len(conns))
	}
}

func nodeListenPorts(t *testing.T, addrs []multiaddr.Multiaddr) (tcp, udp int) {
	t.Helper()
	for _, addr := range addrs {
		if value, err := addr.ValueForProtocol(multiaddr.P_TCP); err == nil {
			port, err := strconv.Atoi(value)
			if err != nil || port <= 0 {
				t.Fatalf("address %s has invalid TCP port %q", addr, value)
			}
			if tcp != 0 && tcp != port {
				t.Fatalf("addresses %v report multiple TCP ports", addrs)
			}
			tcp = port
		}
		if value, err := addr.ValueForProtocol(multiaddr.P_UDP); err == nil {
			port, err := strconv.Atoi(value)
			if err != nil || port <= 0 {
				t.Fatalf("address %s has invalid UDP port %q", addr, value)
			}
			if udp != 0 && udp != port {
				t.Fatalf("addresses %v report multiple UDP ports", addrs)
			}
			udp = port
		}
	}
	if tcp == 0 || udp == 0 {
		t.Fatalf("listen addresses %v do not include both TCP and UDP ports", addrs)
	}
	return tcp, udp
}

func freeLoopbackPort(t *testing.T, avoid ...int) int {
	t.Helper()
	skip := make(map[int]bool, len(avoid))
	for _, port := range avoid {
		skip[port] = true
	}
	for attempt := 0; attempt < 32; attempt++ {
		tcpListener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("probe free loopback TCP port: %v", err)
		}
		port := tcpListener.Addr().(*net.TCPAddr).Port
		if skip[port] {
			_ = tcpListener.Close()
			continue
		}
		udpConn, err := net.ListenPacket("udp", fmt.Sprintf("127.0.0.1:%d", port))
		if err != nil {
			_ = tcpListener.Close()
			continue
		}
		_ = tcpListener.Close()
		_ = udpConn.Close()
		if !skip[port] {
			return port
		}
	}
	t.Fatal("could not find a free loopback port for both TCP and UDP")
	return 0
}

func connRemotePort(t *testing.T, addr multiaddr.Multiaddr) int {
	t.Helper()
	for _, code := range []int{multiaddr.P_TCP, multiaddr.P_UDP} {
		value, err := addr.ValueForProtocol(code)
		if err != nil {
			continue
		}
		port, err := strconv.Atoi(value)
		if err != nil || port <= 0 {
			t.Fatalf("remote address %s has invalid port %q", addr, value)
		}
		return port
	}
	t.Fatalf("remote address %s has no TCP or UDP port", addr)
	return 0
}

func TestMDNSChangedIPAndMultiInterfaceKeepsFreshSeparateFromKnown(t *testing.T) {
	observer := fsHost(t)
	peerID := testPeerID(t)
	oldAddr := mustMultiaddr(t, "/ip4/192.0.2.2/tcp/4001")
	movedAddr := mustMultiaddr(t, "/ip4/192.0.2.9/tcp/4001")
	extraAddr := mustMultiaddr(t, "/ip4/198.51.100.2/tcp/4001")
	discovery := &mdnsDiscovery{node: observer}

	discovery.HandlePeerFound(peer.AddrInfo{ID: peerID, Addrs: []multiaddr.Multiaddr{oldAddr}})
	assertPeerAddrs(t, observer, peerID, oldAddr)
	assertNotConnected(t, observer, peerID)

	discovery.HandlePeerFound(peer.AddrInfo{ID: peerID, Addrs: []multiaddr.Multiaddr{movedAddr}})
	assertPeerAddrs(t, observer, peerID, oldAddr, movedAddr)
	assertNotConnected(t, observer, peerID)

	discovery.HandlePeerFound(peer.AddrInfo{ID: peerID, Addrs: []multiaddr.Multiaddr{movedAddr, extraAddr}})
	assertPeerAddrs(t, observer, peerID, oldAddr, movedAddr, extraAddr)
	assertNotConnected(t, observer, peerID)

	discovery.HandlePeerFound(peer.AddrInfo{ID: peerID, Addrs: []multiaddr.Multiaddr{oldAddr, movedAddr, extraAddr}})
	assertPeerAddrs(t, observer, peerID, oldAddr, movedAddr, extraAddr)
	assertNotConnected(t, observer, peerID)
}

func TestMDNSRefreshRestartsOnMultiInterfaceAndIPChanges(t *testing.T) {
	service := &fakeMDNS{}
	stubMDNS(t, service)
	var state mdnsRefresh
	n := &Node{}
	now := time.Now()
	base := []string{"/ip4/192.0.2.2/tcp/4001"}
	multi := []string{"/ip4/192.0.2.2/tcp/4001", "/ip4/198.51.100.2/tcp/4001"}
	moved := []string{"/ip4/192.0.2.9/tcp/4001", "/ip4/198.51.100.2/tcp/4001"}
	step := func(at time.Time, addrs []string, wantStarts int) {
		t.Helper()
		state.update(n, at, addrs)
		if service.starts != wantStarts || service.closes != wantStarts-1 {
			t.Fatalf("at %s: starts=%d closes=%d, want starts=%d closes=%d", at.Sub(now), service.starts, service.closes, wantStarts, wantStarts-1)
		}
	}

	step(now, base, 1)
	step(now.Add(5*time.Second), base, 1)
	step(now.Add(10*time.Second), multi, 2)
	step(now.Add(11*time.Second), multi, 2)
	movedAt := now.Add(12 * time.Second)
	step(movedAt, moved, 3)
	step(now.Add(13*time.Second), moved, 3)
	step(movedAt.Add(SeenAddressTTL/2), moved, 4)
	step(movedAt.Add(SeenAddressTTL/2+time.Second), moved, 4)
}

func TestSameIDChangedPortSeparatesStaleCacheFromFreshAddress(t *testing.T) {
	observer := fsHost(t)
	serverDir := t.TempDir()
	key, err := LoadOrCreatePrivKey(serverDir)
	if err != nil {
		t.Fatal(err)
	}
	server, err := NewNode(0, []string{"none"}, key, serverDir, ListenOnLoopback(), WithoutMDNS(), WithDialTimeout(testDialTimeout))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Close() })

	oldID := server.Host.ID()
	oldAddrs := append([]multiaddr.Multiaddr(nil), server.Host.Addrs()...)
	oldTCP, oldUDP := nodeListenPorts(t, oldAddrs)
	discovery := &mdnsDiscovery{node: observer}
	discovery.HandlePeerFound(peer.AddrInfo{ID: oldID, Addrs: oldAddrs})
	assertPeerAddrs(t, observer, oldID, oldAddrs...)
	assertNotConnected(t, observer, oldID)

	if err := server.Close(); err != nil {
		t.Fatalf("close departed server: %v", err)
	}
	conn, dialErr := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", oldTCP), 300*time.Millisecond)
	if dialErr == nil {
		_ = conn.Close()
		t.Fatalf("old TCP port %d still accepts connections after departure", oldTCP)
	}

	newPort := freeLoopbackPort(t, oldTCP, oldUDP)
	if newPort == oldTCP || newPort == oldUDP {
		t.Fatalf("selected port %d collides with old ports TCP=%d UDP=%d", newPort, oldTCP, oldUDP)
	}
	restarted, err := NewNode(newPort, []string{"none"}, key, serverDir, ListenOnLoopback(), WithoutMDNS(), WithDialTimeout(testDialTimeout))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = restarted.Close() })
	if restarted.Host.ID() != oldID {
		t.Fatalf("restarted peer ID = %s, want %s", restarted.Host.ID(), oldID)
	}
	freshAddrs := append([]multiaddr.Multiaddr(nil), restarted.Host.Addrs()...)
	freshTCP, freshUDP := nodeListenPorts(t, freshAddrs)
	if freshTCP != newPort || freshUDP != newPort {
		t.Fatalf("fresh listen ports TCP=%d UDP=%d, want %d", freshTCP, freshUDP, newPort)
	}
	if freshTCP == oldTCP || freshUDP == oldUDP {
		t.Fatalf("restarted ports TCP=%d UDP=%d reuse old TCP=%d UDP=%d", freshTCP, freshUDP, oldTCP, oldUDP)
	}

	discovery.HandlePeerFound(peer.AddrInfo{ID: oldID, Addrs: freshAddrs})
	expected := append(append([]multiaddr.Multiaddr(nil), oldAddrs...), freshAddrs...)
	assertPeerAddrs(t, observer, oldID, expected...)
	assertNotConnected(t, observer, oldID)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	pi := peer.AddrInfo{ID: oldID, Addrs: observer.Host.Peerstore().Addrs(oldID)}
	if err := observer.Host.Connect(ctx, pi); err != nil {
		t.Fatalf("connect with stale and fresh addresses: %v", err)
	}
	conns := observer.Host.Network().ConnsToPeer(oldID)
	if len(conns) == 0 {
		t.Fatal("no connection to restarted peer after dial")
	}
	for _, c := range conns {
		if got := connRemotePort(t, c.RemoteMultiaddr()); got != newPort {
			t.Fatalf("connected remote %s on port %d, want fresh port %d (stale=%d)", c.RemoteMultiaddr(), got, newPort, oldTCP)
		}
	}
}
