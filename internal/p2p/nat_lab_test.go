package p2p

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p"
	"github.com/libp2p/go-libp2p/core/event"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/client"
	"github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/relay"
	"github.com/libp2p/go-libp2p/p2p/protocol/holepunch"
	ma "github.com/multiformats/go-multiaddr"
)

// TestNATLab runs one role per isolated namespace in a fresh shared directory.
func TestNATLab(t *testing.T) {
	role := os.Getenv("LANTERN_NAT_LAB")
	if role == "" {
		t.Skip("requires isolated NAT lab")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 75*time.Second)
	defer cancel()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	publish := func(name, value string) {
		t.Helper()
		check(os.WriteFile(name+".tmp", []byte(value), 0600))
		check(os.Rename(name+".tmp", name))
	}
	wait := func(name string) string {
		t.Helper()
		for {
			data, err := os.ReadFile(name)
			if !os.IsNotExist(err) {
				check(err)
				return string(data)
			}
			select {
			case <-ctx.Done():
				t.Fatalf("%s waiting for %s: %v", role, name, ctx.Err())
			case <-time.After(50 * time.Millisecond):
			}
		}
	}
	const quic = "/ip4/11.0.0.1/udp/48271/quic-v1"
	if role == "relay" {
		opts := []libp2p.Option{libp2p.DisableRelay(), libp2p.ListenAddrStrings(quic, "/ip4/11.0.0.1/tcp/48271")}
		if os.Getenv("OBSERVER") == "1" {
			opts = append(opts, libp2p.EnableNATService(), libp2p.ForceReachabilityPublic())
		}
		h, err := libp2p.New(opts...)
		check(err)
		defer h.Close()
		r, err := relay.New(h)
		check(err)
		defer r.Close()
		publish("relay.id", h.ID().String())
		wait("a.done")
		wait("b.done")
		return
	}
	other := map[string]string{"a": "b", "b": "a"}[role]
	if other == "" {
		t.Fatal("LANTERN_NAT_LAB must be relay, a or b")
	}
	defer publish(role+".done", "")
	start := time.Now()
	log := func(format string, args ...any) {
		t.Helper()
		t.Logf("%s +%s "+format, append([]any{role, time.Since(start).Round(time.Millisecond)}, args...)...)
	}
	via := quic + "/p2p/" + wait("relay.id")
	auto := os.Getenv("AUTO") == "1"
	restore := os.Getenv("RESTORE") == "1"
	opts := []NodeOption{WithoutMDNS()}
	if auto {
		opts = append(opts, WithRelayAssistance([]string{via}))
	}
	n, err := NewNode(48271, []string{"none"}, nil, t.TempDir(), opts...)
	check(err)
	defer n.Close()
	h := n.Host
	router, err := peer.AddrInfoFromString(via)
	check(err)
	route := via + "/p2p-circuit"
	if auto {
		sub, err := h.EventBus().Subscribe(new(event.EvtLocalReachabilityChanged))
		check(err)
		done := make(chan struct{})
		go func() {
			defer close(done)
			for {
				select {
				case <-ctx.Done():
					return
				case e, ok := <-sub.Out():
					if !ok {
						return
					}
					log("local reachability changed to %s", e.(event.EvtLocalReachabilityChanged).Reachability)
				}
			}
		}()
		defer func() {
			sub.Close()
			<-done
		}()
		dialCtx, stop := context.WithTimeout(ctx, 15*time.Second)
		n.ConnectStaticRelays(dialCtx, []string{via})
		stop()
		suffix := "/p2p/" + router.ID.String() + "/p2p-circuit"
		for {
			addrs := h.Addrs()
			i := slices.IndexFunc(addrs, func(addr ma.Multiaddr) bool {
				return strings.HasSuffix(addr.String(), suffix)
			})
			if i >= 0 {
				route = addrs[i].String()
				break
			}
			select {
			case <-ctx.Done():
				t.Fatalf("no AutoRelay circuit published after %s: %v", time.Since(start), addrs)
			case <-time.After(50 * time.Millisecond):
			}
		}
		log("AutoRelay reservation observed via published address %s", route)
	} else {
		_, err = client.Reserve(ctx, h, *router)
		check(err)
		log("manual relay reservation")
	}
	publish(role+".circuit", route+"/p2p/"+h.ID().String())
	publish(role+".id", h.ID().String())
	id, err := peer.Decode(wait(other + ".id"))
	check(err)

	// Capture the circuit even if the upgrade completes before Connect returns.
	circuit := make(chan struct{}, 1)
	notify := &network.NotifyBundle{ConnectedF: func(_ network.Network, c network.Conn) {
		if _, err := c.RemoteMultiaddr().ValueForProtocol(ma.P_CIRCUIT); err == nil && c.RemotePeer() == id && c.Stat().Limited {
			select {
			case circuit <- struct{}{}:
			default:
			}
		}
	}}
	h.Network().Notify(notify)
	defer h.Network().StopNotify(notify)

	root, err := filepath.Abs(role + ".share")
	check(err)
	check(os.Mkdir(root, 0700))
	check(os.WriteFile(filepath.Join(root, "probe"), []byte("Lantern "+role), 0600))
	n.SetReadAccess(allowRootsFor([]string{root}, id.String()))
	inbound := make(chan string, 1)
	direct := func(c network.Conn) bool {
		_, err := c.RemoteMultiaddr().ValueForProtocol(ma.P_CIRCUIT)
		return err != nil && !c.Stat().Limited && c.RemotePeer() == id && !c.IsClosed()
	}
	h.SetStreamHandler(FSProtocolID, func(s network.Stream) {
		if !direct(s.Conn()) {
			_ = s.Reset()
			return
		}
		select {
		case inbound <- s.Conn().RemoteMultiaddr().String():
			n.serveFS(s)
		default:
			_ = s.Reset()
		}
	})
	for !slices.Contains(h.Mux().Protocols(), holepunch.Protocol) {
		select {
		case <-ctx.Done():
			t.Fatal("hole punch service never became ready")
		case <-time.After(50 * time.Millisecond):
		}
	}
	publish(role+".ready", root)
	remoteRoot := wait(other + ".ready")
	if role == "a" {
		dst, err := peer.AddrInfoFromString(wait(other + ".circuit"))
		check(err)
		check(h.Connect(ctx, *dst))
	}
	select {
	case <-circuit:
		log("observed limited circuit")
	case <-ctx.Done():
		t.Fatal("no limited circuit observed")
	}

	upgrade, stop := context.WithTimeout(ctx, 35*time.Second)
	defer stop()
	var fallback <-chan time.Time
	if restore && role == "a" {
		fallback = time.After(12 * time.Second)
	}
	for !slices.ContainsFunc(h.Network().ConnsToPeer(id), direct) {
		select {
		case <-fallback:
			fallback = nil
			if slices.ContainsFunc(h.Network().ConnsToPeer(id), direct) {
				break
			}
			const forwarded = "/ip4/11.0.2.2/tcp/48271"
			log("RESTORE control: no upgrade after 12s, forcing known route %s (not hole punching)", forwarded)
			dst, err := peer.AddrInfoFromString(forwarded + "/p2p/" + id.String())
			check(err)
			check(h.Connect(network.WithForceDirectDial(upgrade, "NAT lab RESTORE control"), *dst))
		case <-upgrade.Done():
			t.Fatalf("no direct connection before timeout (RESTORE=%t)", restore)
		case <-time.After(50 * time.Millisecond):
		}
	}
	log("direct connection observed (RESTORE control=%t)", restore)
	publish(role+".direct", "")
	wait(other + ".direct")
	_, _, data, eof, err := n.ReadFS(network.WithNoDial(ctx, "existing direct connection only"), peer.AddrInfo{ID: id}, FSRequest{Op: OpRead, Path: filepath.Join(remoteRoot, "probe")})
	check(err)
	if !eof || string(data) != "Lantern "+other {
		t.Fatalf("unexpected read %q eof=%v", data, eof)
	}
	publish(role+".read", "")
	wait(other + ".read")
	select {
	case addr := <-inbound:
		log("verified %d bytes and served direct FS stream from %s", len(data), addr)
	default:
		t.Fatal("missing direct inbound FS stream")
	}
}
