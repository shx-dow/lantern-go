package p2p

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
)

func freshDiscoveryNode(t *testing.T) *Node {
	t.Helper()
	n, err := NewNode(0, []string{"none"}, nil, t.TempDir(), ListenOnLoopback(), WithoutMDNS())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { n.Close() })
	return n
}

func TestFreshLANDiscovery(t *testing.T) {
	for _, mode := range []string{"invitation", "share", "direct", "canceled"} {
		t.Run(mode, func(t *testing.T) {
			a, b := freshDiscoveryNode(t), freshDiscoveryNode(t)
			info := peer.AddrInfo{ID: a.Host.ID(), Addrs: a.Host.Addrs()}
			if mode != "direct" {
				(&mdnsDiscovery{node: b}).HandlePeerFound(info)
			}
			idle := func() {
				t.Helper()
				if len(b.Host.Network().Conns()) != 0 || b.DHT.RoutingTable().Size() != 0 {
					t.Fatal("unexpected connection or route")
				}
			}
			idle()
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			switch mode {
			case "share":
				const code = "ab1234"
				go a.Advertise(ctx, code)
				pi, err := b.Discover(ctx, code)
				if err != nil || pi.ID != a.Host.ID() {
					t.Fatalf("provider %v, error %v", pi, err)
				}
			case "canceled":
				cancel()
				if _, err := b.Discover(ctx, "ab1234"); !errors.Is(err, context.Canceled) {
					t.Fatalf("got %v", err)
				}
				idle()
			default:
				a.SetPairAcceptor(func(peer.ID, string) (string, string, error) { return "laptop", "read", nil })
				a.RegisterPairHandler()
				inv, _, err := a.MintInvitation(time.Minute)
				if err != nil {
					t.Fatal(err)
				}
				var result PairResult
				if mode == "direct" {
					result, err = b.RedeemInvitationFrom(ctx, inv, "desktop", info)
				} else {
					result, err = b.RedeemInvitation(ctx, inv, "desktop")
				}
				if err != nil || result.PeerID != a.Host.ID().String() {
					t.Fatalf("pair result %v, error %v", result, err)
				}
			}
		})
	}
}

func TestLANDiscoverySkipsNonProvider(t *testing.T) {
	seeker, unrelated, provider := freshDiscoveryNode(t), freshDiscoveryNode(t), freshDiscoveryNode(t)
	announce := func(n *Node) {
		(&mdnsDiscovery{node: seeker}).HandlePeerFound(peer.AddrInfo{ID: n.Host.ID(), Addrs: n.Host.Addrs()})
	}
	announce(unrelated)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	const code = "abcd12"
	go provider.Advertise(ctx, code)
	found := make(chan peer.ID, 1)
	go func() {
		pi, _ := seeker.Discover(ctx, code)
		found <- pi.ID
	}()
	for seeker.DHT.RoutingTable().Size() == 0 {
		select {
		case <-ctx.Done():
			t.Fatal("no LAN route")
		case <-time.After(20 * time.Millisecond):
		}
	}
	announce(provider)
	if id := <-found; id != provider.Host.ID() {
		t.Fatalf("unexpected provider %v", id)
	}
}
