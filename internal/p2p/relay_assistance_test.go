package p2p

import (
	"strings"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p"
	"github.com/libp2p/go-libp2p/core/event"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/test"
	"github.com/libp2p/go-libp2p/p2p/host/autorelay"
	"github.com/libp2p/go-libp2p/p2p/host/eventbus"
	"github.com/libp2p/go-libp2p/p2p/net/conngater"
	"github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/relay"
	ma "github.com/multiformats/go-multiaddr"
)

func TestRelayAssistanceOptions(t *testing.T) {
	const suffix = "/p2p/QmQCU2EcMqAqQPR2i9bChDtGNJchTbq5TbXJJ16u19uLTa"
	const addr = "/ip4/127.0.0.1/tcp/1234" + suffix
	for _, input := range [][]string{nil,
		{"/ip4/127.0.0.1/tcp/1234/ws" + suffix},
		{"/ip4/127.0.0.1/udp/5678/quic-v1/webtransport" + suffix},
		{""}, {"invalid"}, {suffix}, {"/ip4/127.0.0.1" + suffix}, {"/ip4/127.0.0.1/tcp/0" + suffix}, {addr, "/ip4/127.0.0.1/tcp/2"}, {addr + "/p2p-circuit" + suffix}} {
		var o nodeOptions
		WithRelayAssistance(input)(&o)
		if o.relayErr == nil {
			t.Errorf("accepted %v", input)
		}
	}
	var o nodeOptions
	opt := WithRelayAssistance([]string{addr, "/ip4/127.0.0.1/udp/5678/quic-v1" + suffix})
	opt(&o)
	if o.relayErr != nil || len(o.relays) != 1 || len(o.relays[0].Addrs) != 2 {
		t.Fatalf("relay grouping: %+v", o)
	}
	if _, err := NewNode(0, []string{"none"}, nil, t.TempDir(), opt, ListenOnLoopback(), WithoutMDNS()); err == nil || !strings.Contains(err.Error(), "loopback") {
		t.Fatalf("loopback: %v", err)
	}
}

type assistanceClock struct{ *test.MockClock }

func (c assistanceClock) InstantTimer(at time.Time) autorelay.InstantTimer {
	return c.MockClock.InstantTimer(at)
}

type reservationLog struct {
	autorelay.MetricsTracer
	events chan bool
}

func (l reservationLog) ReservationRequestFinished(renewal bool, err error) {
	if err == nil {
		l.events <- renewal
	}
}

func TestRelayAssistanceLifecycle(t *testing.T) {
	listen := libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0")
	// AutoRelay strips private addresses. Advertise a synthetic bare UDP
	// endpoint (no compatible transport) alongside the real localhost TCP listener.
	synthetic := ma.StringCast("/ip4/11.0.0.1/udp/1234")
	server, err := libp2p.New(listen, libp2p.AddrsFactory(func(a []ma.Multiaddr) []ma.Multiaddr { return append(a, synthetic) }))
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	log := reservationLog{autorelay.NewMetricsTracer(), make(chan bool, 16)}
	service, err := relay.New(server)
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	clock := assistanceClock{test.NewMockClock()}
	clock.AdvanceBy(time.Since(clock.Now()))
	info := peer.AddrInfo{ID: server.ID(), Addrs: server.Network().ListenAddresses()}
	gate, err := conngater.NewBasicConnectionGater(nil)
	if err != nil {
		t.Fatal(err)
	}
	client, err := libp2p.New(listen, libp2p.ConnectionGater(gate), libp2p.EnableAutoRelayWithStaticRelays([]peer.AddrInfo{info}, autorelay.WithClock(clock), autorelay.WithMetricsTracer(log)))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	// A loopback-only lab has no AutoNAT observers. Supply the unknown event.
	emitter, err := client.EventBus().Emitter(new(event.EvtLocalReachabilityChanged), eventbus.Stateful)
	if err != nil {
		t.Fatal(err)
	}
	defer emitter.Close()
	if err := emitter.Emit(event.EvtLocalReachabilityChanged{}); err != nil {
		t.Fatal(err)
	}
	wait := func(renewal bool) {
		t.Helper()
		select {
		case got := <-log.events:
			if got != renewal {
				t.Fatalf("renewal=%v, want %v", got, renewal)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("reservation timeout (renewal=%v), addrs %v", renewal, client.Addrs())
		}
	}
	circuit := synthetic.String() + "/p2p/" + server.ID().String() + "/p2p-circuit"
	advertised := func(want bool) {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
			found := false
			for _, a := range client.Addrs() {
				if a.String() == circuit {
					found = true
				}
			}
			if found == want {
				return
			}
		}
		t.Fatalf("advertised=%v wanted, got %v", want, client.Addrs())
	}
	wait(false)
	if err := emitter.Emit(event.EvtLocalReachabilityChanged{Reachability: network.ReachabilityPrivate}); err != nil {
		t.Fatal(err)
	}
	advertised(true)
	clock.AdvanceBy(59 * time.Minute)
	wait(true)
	if err := gate.BlockPeer(server.ID()); err != nil {
		t.Fatal(err)
	}
	if err := client.Network().ClosePeer(server.ID()); err != nil {
		t.Fatal(err)
	}
	advertised(false)
	if err := gate.UnblockPeer(server.ID()); err != nil {
		t.Fatal(err)
	}
	clock.AdvanceBy(2 * time.Minute)
	wait(false)
	advertised(true)
}
