package daemon

import "testing"

func TestPeerAddrsReturnsIndependentCopy(t *testing.T) {
	d := &Daemon{}
	if d.PeerAddrs("peer") != nil {
		t.Fatal("addresses without trust store")
	}
	d.Trust = &TrustStore{byID: map[string]TrustEntry{"peer": {PeerID: "peer", Addrs: []string{"original"}}}}
	if d.PeerAddrs("missing") != nil {
		t.Fatal("addresses for unknown peer")
	}
	got := d.PeerAddrs("peer")
	if len(got) != 1 || got[0] != "original" {
		t.Fatalf("addresses = %v", got)
	}
	got[0] = "changed"
	if entry, _ := d.Trust.Get("peer"); entry.Addrs[0] != "original" {
		t.Fatal("caller modified stored addresses")
	}
}
