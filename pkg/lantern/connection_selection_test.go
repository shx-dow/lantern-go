package lantern

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	ma "github.com/multiformats/go-multiaddr"
)

type selectionHost struct {
	host.Host
	routes  *selectionNetwork
	connect func(context.Context, peer.AddrInfo) error
}

func (h selectionHost) Network() network.Network { return h.routes }
func (h selectionHost) Connect(ctx context.Context, info peer.AddrInfo) error {
	return h.connect(ctx, info)
}

type selectionNetwork struct {
	network.Network
	conns   []network.Conn
	upgrade <-chan time.Time
}

func (n *selectionNetwork) ConnsToPeer(id peer.ID) []network.Conn {
	select {
	case <-n.upgrade:
		n.conns = append(n.conns, n.Network.ConnsToPeer(id)...)
		n.upgrade = nil
	default:
	}
	return n.conns
}

type selectionConn struct {
	network.Conn
	limited bool
	addr    ma.Multiaddr
}

func (c selectionConn) Stat() network.ConnStats {
	var s network.ConnStats
	s.Limited = c.limited
	return s
}
func (c selectionConn) RemoteMultiaddr() ma.Multiaddr { return c.addr }
func (c selectionConn) IsClosed() bool                { return false }

func TestResolvePeerCircuitCoordination(t *testing.T) {
	for _, upgrade := range []bool{false, true} {
		t.Run(map[bool]string{false: "limited only", true: "direct upgrade"}[upgrade], func(t *testing.T) {
			l, _, id := newProbeMockPair(t)
			h := l.node.Host
			if err := h.Connect(t.Context(), h.Peerstore().PeerInfo(id)); err != nil {
				t.Fatal(err)
			}
			h.Peerstore().ClearAddrs(id)
			circuit := ma.StringCast("/ip4/127.0.0.1/tcp/1234/p2p-circuit")
			l.WithKnownAddrs(func(string) []string { return []string{circuit.String()} })
			n := &selectionNetwork{Network: h.Network()}
			calls := 0
			l.node.Host = selectionHost{h, n, func(ctx context.Context, info peer.AddrInfo) error {
				calls++
				if force, _ := network.GetForceDirectDial(ctx); force || len(info.Addrs) != 1 || !isCircuit(info.Addrs[0]) {
					t.Fatal("expected circuit coordination")
				}
				n.conns = []network.Conn{selectionConn{limited: true, addr: circuit}, selectionConn{addr: circuit}}
				if upgrade {
					n.upgrade = time.After(time.Millisecond)
				}
				return nil
			}}
			timeout := 100 * time.Millisecond
			if upgrade {
				timeout = time.Second
			}
			ctx, cancel := context.WithTimeout(t.Context(), timeout)
			defer cancel()
			info, err := l.resolvePeer(ctx, id.String())
			if calls != 1 {
				t.Fatalf("connect calls = %d", calls)
			}
			if upgrade {
				if err != nil || info.ID != id {
					t.Fatalf("upgrade = %v, %v", info, err)
				}
			} else if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "direct upgrade required") {
				t.Fatalf("limited route = %v", err)
			}
		})
	}
}

func TestResolvePeerSharesDeadlineWithDiscovery(t *testing.T) {
	l, _, id := newProbeMockPair(t)
	h := l.node.Host
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	calls := 0
	l.node.Host = selectionHost{h, &selectionNetwork{Network: h.Network()}, func(ctx context.Context, info peer.AddrInfo) error {
		calls++
		if force, _ := network.GetForceDirectDial(ctx); force {
			t.Fatal("plain dial must respect backoff")
		}
		return errors.New("unreachable")
	}}
	l.WithPairedLookup(func(lookup context.Context, id peer.ID) (peer.AddrInfo, error) {
		if d, ok := lookup.Deadline(); !ok || time.Until(d) > resolutionTimeout {
			t.Fatal("unbounded lookup")
		}
		cancel()
		return h.Peerstore().PeerInfo(id), nil
	})
	if _, err := l.resolvePeer(ctx, id.String()); !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatalf("calls=%d err=%v", calls, err)
	}
}

func TestResolvePeerMixedDialBackoff(t *testing.T) {
	l, _, id := newProbeMockPair(t)
	h := l.node.Host
	l.WithKnownAddrs(func(string) []string { return []string{"/ip4/127.0.0.1/tcp/1234/p2p-circuit"} })
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	calls := 0
	l.node.Host = selectionHost{h, &selectionNetwork{Network: h.Network()}, func(dialCtx context.Context, info peer.AddrInfo) error {
		calls++
		if force, _ := network.GetForceDirectDial(dialCtx); !force {
			t.Fatal("mixed routes require a forced direct dial")
		}
		for _, addr := range info.Addrs {
			if isCircuit(addr) {
				t.Fatal("circuit passed to direct dial")
			}
		}
		cancel()
		return context.Canceled
	}}
	if _, err := l.resolvePeer(ctx, id.String()); !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatalf("calls=%d err=%v", calls, err)
	}
}
