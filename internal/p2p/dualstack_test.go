package p2p

import (
	"context"
	"fmt"
	"maps"
	"net"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/p2p/net/swarm"
	"github.com/multiformats/go-multiaddr"
	"github.com/shx-dow/lantern-go/internal/testutil"
)

func hasProtocol(a multiaddr.Multiaddr, code int) bool {
	_, err := a.ValueForProtocol(code)
	return err == nil
}
func isIP4(a multiaddr.Multiaddr) bool { return hasProtocol(a, multiaddr.P_IP4) }
func isIP6(a multiaddr.Multiaddr) bool { return hasProtocol(a, multiaddr.P_IP6) }

func addrParts(t *testing.T, a multiaddr.Multiaddr) (family, ip, transport string, port int) {
	t.Helper()
	for _, p := range a.Protocols() {
		value, _ := a.ValueForProtocol(p.Code)
		switch p.Code {
		case multiaddr.P_IP4:
			family, ip = "ip4", value
		case multiaddr.P_IP6:
			family, ip = "ip6", value
		case multiaddr.P_TCP:
			transport = "tcp"
			port, _ = strconv.Atoi(value)
		case multiaddr.P_UDP:
			port, _ = strconv.Atoi(value)
		case multiaddr.P_QUIC_V1:
			transport = "quic-v1"
		}
	}
	if family == "" || transport == "" || port <= 0 {
		t.Fatalf("%s: invalid listener address", a)
	}
	return
}

func listenerKeys(ipv4, ipv6TCP, ipv6UDP bool) []string {
	all := []string{"ip4/tcp", "ip4/quic-v1", "ip6/tcp", "ip6/quic-v1"}
	return slices.DeleteFunc(all, func(k string) bool {
		return (!ipv4 && strings.HasPrefix(k, "ip4/")) || (!ipv6TCP && k == "ip6/tcp") || (!ipv6UDP && k == "ip6/quic-v1")
	})
}

func checkListeners(t *testing.T, addrs []multiaddr.Multiaddr, fixed int, want ...string) {
	t.Helper()
	var keys []string
	for _, a := range addrs {
		family, ip, transport, port := addrParts(t, a)
		if (family == "ip4" && ip != "127.0.0.1") || (family == "ip6" && ip != "::1") || (fixed != 0 && port != fixed) {
			t.Errorf("%s: want loopback listener on fixed port %d", a, fixed)
		}
		keys = append(keys, family+"/"+transport)
	}
	slices.Sort(keys)
	slices.Sort(want)
	if !slices.Equal(keys, want) {
		t.Fatalf("listeners = %v, want %v", keys, want)
	}
}

func sameAddrs(t *testing.T, label string, got, want []multiaddr.Multiaddr) {
	t.Helper()
	set := func(addrs []multiaddr.Multiaddr) map[string]bool {
		out := make(map[string]bool, len(addrs))
		for _, a := range addrs {
			out[a.String()] = true
		}
		return out
	}
	if g, w := set(got), set(want); !maps.Equal(g, w) {
		t.Errorf("%s = %v, want %v", label, g, w)
	}
}

func listenOpts() []NodeOption {
	return []NodeOption{ListenOnLoopback(), WithoutMDNS(), WithDialTimeout(testDialTimeout)}
}

func newNode(t *testing.T, port int) *Node {
	t.Helper()
	n, err := NewNode(port, []string{"none"}, nil, t.TempDir(), listenOpts()...)
	if err != nil {
		t.Fatalf("NewNode(%d): %v", port, err)
	}
	t.Cleanup(func() { _ = n.Close() })
	return n
}

func newBareHost(t *testing.T) (host.Host, *swarm.Swarm) {
	t.Helper()
	h, err := libp2p.New(libp2p.NoListenAddrs, libp2p.DisableRelay())
	if err != nil {
		t.Fatalf("create bare host: %v", err)
	}
	t.Cleanup(func() { _ = h.Close() })
	sw, ok := h.Network().(*swarm.Swarm)
	if !ok {
		t.Fatalf("host network is %T, want *swarm.Swarm", h.Network())
	}
	return h, sw
}

func listenWith(t *testing.T, port int, fail func(multiaddr.Multiaddr) bool) (*swarm.Swarm, error) {
	t.Helper()
	_, sw := newBareHost(t)
	return sw, listenDualStack(true, port, func(a multiaddr.Multiaddr) error {
		if fail != nil && fail(a) {
			return syscall.EAFNOSUPPORT
		}
		return sw.AddListenAddr(a)
	})
}

func TestListenDualStackLoopbackEphemeralDials(t *testing.T) {
	support := testutil.DetectDualStackSupport()
	server := newNode(t, 0)
	listen := server.Host.Network().ListenAddresses()
	checkListeners(t, listen, 0, listenerKeys(true, support.IPv6TCP, support.IPv6UDP)...)
	sameAddrs(t, "ephemeral advertisement", server.Host.Addrs(), listen)
	for _, addr := range listen {
		t.Run(addr.String(), func(t *testing.T) {
			client := newNode(t, 0)
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			if err := client.Host.Connect(ctx, peer.AddrInfo{ID: server.Host.ID(), Addrs: []multiaddr.Multiaddr{addr}}); err != nil {
				t.Fatalf("dial %s: %v", addr, err)
			}
			conns := client.Host.Network().ConnsToPeer(server.Host.ID())
			if len(conns) == 0 {
				t.Fatalf("no connection to %s", addr)
			}
			wantFamily, _, wantTransport, wantPort := addrParts(t, addr)
			for _, conn := range conns {
				remote := conn.RemoteMultiaddr()
				family, _, transport, port := addrParts(t, remote)
				if family != wantFamily || transport != wantTransport || port != wantPort || conn.ConnState().Transport != wantTransport {
					t.Errorf("dialed %s but connected to %s over %q", addr, remote, conn.ConnState().Transport)
				}
			}
		})
	}
}

func TestListenDualStackWildcardAdvertisesConcreteAddresses(t *testing.T) {
	support := testutil.DetectDualStackSupport()
	h, sw := newBareHost(t)
	if err := listenDualStack(false, 0, sw.AddListenAddr); err != nil {
		t.Fatal(err)
	}
	ports := make(map[string]int)
	for _, a := range sw.ListenAddresses() {
		family, ip, transport, port := addrParts(t, a)
		if ip != "0.0.0.0" && ip != "::" {
			t.Errorf("wildcard listener %s is not unspecified", a)
		}
		ports[family+"/"+transport] = port
	}
	want := listenerKeys(true, support.IPv6TCP, support.IPv6UDP)
	if len(ports) != len(want) {
		t.Fatalf("wildcard listeners = %v, want %v", sw.ListenAddresses(), want)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		addrs := h.Addrs()
		ok := true
		seen := map[string]bool{}
		for _, a := range addrs {
			family, ip, transport, port := addrParts(t, a)
			key := family + "/" + transport
			ok = ok && ip != "0.0.0.0" && ip != "::" && ports[key] == port
			seen[key] = true
		}
		if ok && len(seen) == len(ports) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("host did not advertise concrete addresses for %v: %v", ports, addrs)
		}
		time.Sleep(10 * time.Millisecond)
	}
	node := &Node{Host: h, localDir: t.TempDir()}
	if err := node.AdvertiseLocal("wildcard"); err != nil {
		t.Fatal(err)
	}
	pi, err := node.DiscoverLocal(t.Context(), "wildcard")
	if err != nil || pi.ID != h.ID() {
		t.Fatalf("discover advertisement: %+v, %v; want peer %s", pi, err, h.ID())
	}
	sameAddrs(t, "wildcard advertisement", pi.Addrs, h.Addrs())
}

func TestListenDualStackSkipsUnavailableFamilies(t *testing.T) {
	support := testutil.DetectDualStackSupport()
	cases := []struct {
		name string
		port int
		skip bool
		fail func(multiaddr.Multiaddr) bool
		want []string
	}{
		{"ipv6 unavailable", 0, false, isIP6, listenerKeys(true, false, false)},
		{"ipv6 quic unavailable", 0, !support.IPv6TCP, func(a multiaddr.Multiaddr) bool { return isIP6(a) && hasProtocol(a, multiaddr.P_QUIC_V1) }, listenerKeys(true, support.IPv6TCP, false)},
		{"ipv4 unavailable", 0, !support.IPv6TCP, isIP4, listenerKeys(false, support.IPv6TCP, support.IPv6UDP)},
		{"fixed port skips ipv6", testutil.FreeLoopbackPort(t), false, isIP6, listenerKeys(true, false, false)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.skip {
				t.Skip("required IPv6 loopback unavailable")
			}
			sw, err := listenWith(t, tc.port, tc.fail)
			if err != nil {
				t.Fatal(err)
			}
			checkListeners(t, sw.ListenAddresses(), tc.port, tc.want...)
		})
	}
	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{"no listeners", syscall.EAFNOSUPPORT, "no listeners succeeded"},
		{"bind error not skipped", syscall.EACCES, "listen /ip4/127.0.0.1/tcp/0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := listenDualStack(true, 0, func(multiaddr.Multiaddr) error { return tc.err })
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestUnavailableAddressFamilyClassification(t *testing.T) {
	win := runtime.GOOS == "windows"
	for _, tc := range []struct {
		err  error
		want bool
	}{
		{syscall.EAFNOSUPPORT, true}, {fmt.Errorf("bind: %w", &net.OpError{Net: "tcp6", Err: syscall.EAFNOSUPPORT}), true},
		{syscall.EPROTONOSUPPORT, true}, {syscall.EADDRNOTAVAIL, true}, {syscall.EADDRINUSE, false},
		{syscall.Errno(10047), win}, {syscall.Errno(10048), false},
	} {
		if unavailableAddressFamily(tc.err) != tc.want {
			t.Errorf("unavailableAddressFamily(%v) != %v", tc.err, tc.want)
		}
	}
}

func TestListenDualStackDetectsRealTCPConflicts(t *testing.T) {
	support := testutil.DetectDualStackSupport()
	for _, tc := range []struct {
		name, network, host, prefix string
		skip                        bool
	}{
		{"ipv4 tcp", "tcp4", "127.0.0.1", "/ip4/127.0.0.1/tcp/", false},
		{"ipv6 tcp", "tcp6", "[::1]", "/ip6/::1/tcp/", !support.IPv6TCP},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.skip {
				t.Skip("IPv6 loopback unavailable")
			}
			port := testutil.FreeLoopbackPort(t)
			blocker, err := net.Listen(tc.network, fmt.Sprintf("%s:%d", tc.host, port))
			if err != nil {
				t.Fatal(err)
			}
			_, createErr := NewNode(port, []string{"none"}, nil, t.TempDir(), listenOpts()...)
			if createErr == nil || !strings.Contains(createErr.Error(), "listen "+tc.prefix+strconv.Itoa(port)) {
				_ = blocker.Close()
				t.Fatalf("NewNode error = %v, want listen conflict for %s%d", createErr, tc.prefix, port)
			}
			if err := blocker.Close(); err != nil {
				t.Fatal(err)
			}
			node := newNode(t, port)
			checkListeners(t, node.Host.Network().ListenAddresses(), port, listenerKeys(true, support.IPv6TCP, support.IPv6UDP)...)
		})
	}
}
