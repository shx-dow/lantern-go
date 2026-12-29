package p2p

import (
	"strings"
	"testing"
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
