package daemon

import (
	"slices"
	"testing"

	"github.com/libp2p/go-libp2p/core/network"
	ma "github.com/multiformats/go-multiaddr"
)

type observedConn struct {
	network.Conn
	addr            string
	limited, closed bool
}

func (c observedConn) IsClosed() bool                { return c.closed }
func (c observedConn) RemoteMultiaddr() ma.Multiaddr { return ma.StringCast(c.addr) }
func (c observedConn) Stat() network.ConnStats {
	var s network.ConnStats
	s.Limited = c.limited
	return s
}

func TestObservedPaths(t *testing.T) {
	const tcp = "/ip4/192.0.2.1/tcp/1234"
	const quic = "/ip4/192.0.2.2/udp/1234/quic-v1"
	for _, tc := range []struct {
		conns []network.Conn
		want  []string
	}{
		{nil, nil},
		{[]network.Conn{observedConn{addr: tcp, closed: true}}, nil},
		{[]network.Conn{observedConn{addr: tcp + "/p2p-circuit"}}, []string{"circuit"}},
		{[]network.Conn{observedConn{addr: quic + "/p2p-circuit", limited: true}}, []string{"limited-circuit"}},
		{[]network.Conn{observedConn{addr: tcp}, observedConn{addr: quic}, observedConn{addr: tcp}, observedConn{addr: tcp + "/p2p-circuit", limited: true}}, []string{"direct-quic", "direct-tcp", "limited-circuit"}},
	} {
		if got := observedPaths(tc.conns); !slices.Equal(got, tc.want) {
			t.Errorf("got %v, want %v", got, tc.want)
		}
	}
}
