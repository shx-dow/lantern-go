package p2p

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p"
	"github.com/libp2p/go-libp2p-kad-dht"
	"github.com/libp2p/go-libp2p/core/peer"
)

func isolatedRecoveryNode(t *testing.T) *Node {
	t.Helper()
	h, err := libp2p.New(libp2p.NoTransports, libp2p.NoListenAddrs)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.Close() })
	d, err := dht.New(h, dht.BootstrapPeers())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return &Node{Host: h, DHT: d, localDir: t.TempDir(), customSeeds: true}
}

func TestDiscoveryRecovery(t *testing.T) {
	n := isolatedRecoveryNode(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	n.retryBootstrap(ctx)
	if !n.nextBootstrap.IsZero() {
		t.Fatal("canceled lookup scheduled bootstrap")
	}
	for _, custom := range []bool{false, true} {
		n.customSeeds = custom
		ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		_, _, err := n.openInvitationStream(ctx, "missing", peer.AddrInfo{})
		cancel()
		hint := "Check that both devices share a discovery path or use --peer with a verified device address."
		if custom {
			hint = "No DHT route was found. Check the configured bootstrap addresses or use --peer with a verified device address."
		}
		if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "no peers found for code") || !strings.Contains(err.Error(), hint) {
			t.Fatalf("custom=%v: %v", custom, err)
		}
		if custom == n.nextBootstrap.IsZero() {
			t.Fatalf("unexpected bootstrap for custom=%v", custom)
		}
	}
	next := n.nextBootstrap
	n.retryBootstrap(t.Context())
	if !next.Equal(n.nextBootstrap) {
		t.Fatal("bootstrap repeated during cooldown")
	}
	_, err := n.dialPairStream(t.Context(), peer.AddrInfo{ID: n.Host.ID()})
	if err == nil || !strings.Contains(err.Error(), "reach the other device:") || !strings.Contains(err.Error(), "Check the device address, P2P port and firewall") || errors.Unwrap(err) == nil {
		t.Fatalf("connect error: %v", err)
	}
}

func TestAdvertiseRecovery(t *testing.T) {
	t.Parallel()
	n := isolatedRecoveryNode(t)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- n.Advertise(ctx, "missing") }()
	var first time.Time
	for {
		n.bootstrapMu.Lock()
		next := n.nextBootstrap
		n.bootstrapMu.Unlock()
		if !first.IsZero() && next.After(first) {
			if next.Sub(first) < 5*time.Second {
				t.Fatal("retried too early")
			}
			cancel()
			if err := <-done; !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
			return
		}
		first = next
		select {
		case err := <-done:
			t.Fatalf("expected two bootstrap attempts before timeout, got %v", err)
		case <-time.After(20 * time.Millisecond):
		}
	}
}
