package p2p

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/p2p/net/swarm"
	"github.com/multiformats/go-multiaddr"
)

func newIPv6LoopbackHost(t *testing.T) host.Host {
	t.Helper()
	h, err := libp2p.New(
		libp2p.ListenAddrStrings("/ip6/::1/tcp/0"),
		libp2p.DisableRelay(),
		libp2p.SwarmOpts(
			swarm.WithDialTimeout(testDialTimeout),
			swarm.WithDialTimeoutLocal(testDialTimeout),
		),
	)
	if err != nil {
		t.Fatalf("create IPv6 loopback host: %v", err)
	}
	t.Cleanup(func() { _ = h.Close() })
	return h
}

// Hermetic IPv6 loopback listener and direct dial behavior, with no mDNS,
// DHT, relay, or non-loopback interface. Skips when the host has no IPv6
// loopback stack.
func TestIPv6LoopbackListenerAndDial(t *testing.T) {
	probe, err := net.Listen("tcp6", "[::1]:0")
	if err != nil {
		t.Skipf("IPv6 loopback unavailable on this host: %v", err)
	}
	_ = probe.Close()

	server := newIPv6LoopbackHost(t)
	client := newIPv6LoopbackHost(t)

	addrs := server.Addrs()
	if len(addrs) == 0 {
		t.Fatal("IPv6 loopback host has no listen addresses")
	}
	for _, addr := range addrs {
		ip, err := addr.ValueForProtocol(multiaddr.P_IP6)
		if err != nil || ip != "::1" {
			t.Fatalf("listener address %s is not IPv6 loopback ::1", addr)
		}
		if _, err := addr.ValueForProtocol(multiaddr.P_IP4); err == nil {
			t.Fatalf("listener address %s unexpectedly contains IPv4", addr)
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := client.Connect(ctx, peer.AddrInfo{ID: server.ID(), Addrs: addrs}); err != nil {
		t.Fatalf("dial IPv6 loopback peer: %v", err)
	}
	conns := client.Network().ConnsToPeer(server.ID())
	if len(conns) != 1 {
		t.Fatalf("client has %d connections to IPv6 server, want 1", len(conns))
	}
	remote := conns[0].RemoteMultiaddr()
	ip, err := remote.ValueForProtocol(multiaddr.P_IP6)
	if err != nil || ip != "::1" {
		t.Fatalf("remote multiaddr %s is not IPv6 loopback ::1", remote)
	}
	if _, err := remote.ValueForProtocol(multiaddr.P_IP4); err == nil {
		t.Fatalf("remote multiaddr %s unexpectedly contains IPv4", remote)
	}
	if _, err := remote.ValueForProtocol(multiaddr.P_CIRCUIT); err == nil {
		t.Fatalf("remote multiaddr %s unexpectedly contains p2p-circuit", remote)
	}
	if got := conns[0].ConnState().Transport; got != "tcp" {
		t.Fatalf("IPv6 loopback transport = %q, want tcp", got)
	}
}
