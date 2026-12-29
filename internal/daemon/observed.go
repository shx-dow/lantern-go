package daemon

import (
	"github.com/libp2p/go-libp2p/core/network"
	ma "github.com/multiformats/go-multiaddr"
	"slices"
)

// Only inspect open connections. Peerstore addresses can outlive a connection.
func observedPaths(conns []network.Conn) []string {
	var paths []string
	for _, conn := range conns {
		if conn.IsClosed() {
			continue
		}
		addr := conn.RemoteMultiaddr()
		has := func(code int) bool { _, err := addr.ValueForProtocol(code); return err == nil }
		var path string
		switch {
		case has(ma.P_CIRCUIT):
			path = "circuit"
			if conn.Stat().Limited {
				path = "limited-circuit"
			}
		case has(ma.P_QUIC_V1) || has(ma.P_QUIC):
			path = "direct-quic"
		case has(ma.P_TCP):
			path = "direct-tcp"
		default:
			continue
		}
		if !slices.Contains(paths, path) {
			paths = append(paths, path)
		}
	}
	slices.Sort(paths)
	return paths
}
