package p2p

import (
	"fmt"
	"strings"

	"github.com/libp2p/go-libp2p/core/peer"
	ma "github.com/multiformats/go-multiaddr"
)

// WithRelayAssistance lets AutoRelay reserve circuits via configured relay peers
// when reachability is unknown or private. It does not enable limited streams.
func WithRelayAssistance(addrs []string) NodeOption {
	relays, err := parseAssistanceRelays(addrs)
	return func(o *nodeOptions) {
		o.relays, o.relayErr = relays, err
	}
}

func parseAssistanceRelays(addrs []string) ([]peer.AddrInfo, error) {
	if len(addrs) == 0 {
		return nil, fmt.Errorf("relay assistance requires at least one --relay address")
	}
	parsed := make([]ma.Multiaddr, 0, len(addrs))
	for _, raw := range addrs {
		addr, err := ma.NewMultiaddr(strings.TrimSpace(raw))
		if err != nil {
			return nil, fmt.Errorf("relay assistance: invalid relay %q: %w", raw, err)
		}
		transport, id := peer.SplitAddr(addr)
		if id == "" || !directRelayTransport(transport) {
			return nil, fmt.Errorf("relay assistance requires a direct relay address ending in /p2p/<peer-id>, got %q", raw)
		}
		parsed = append(parsed, addr)
	}
	return peer.AddrInfosFromP2pAddrs(parsed...)
}

func directRelayTransport(addr ma.Multiaddr) bool {
	if len(addr) == 0 {
		return false
	}
	switch addr[0].Protocol().Code {
	case ma.P_DNSADDR:
		return len(addr) == 1
	case ma.P_IP4, ma.P_IP6, ma.P_DNS, ma.P_DNS4, ma.P_DNS6:
	default:
		return false
	}
	if len(addr) < 2 || addr[1].Value() == "0" {
		return false
	}
	for _, part := range addr {
		switch part.Protocol().Code {
		case ma.P_CIRCUIT, ma.P_P2P:
			return false
		}
	}
	return addr[1].Protocol().Code == ma.P_TCP || (addr[1].Protocol().Code == ma.P_UDP && len(addr) > 2 && addr[2].Protocol().Code == ma.P_QUIC_V1)
}
