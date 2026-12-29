package lantern

import (
	"context"
	"crypto/rand"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	libpcrypto "github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	mocknet "github.com/libp2p/go-libp2p/p2p/net/mock"
	"github.com/multiformats/go-multiaddr"
	"github.com/shx-dow/lantern-go/internal/p2p"
)

var errTest = errors.New("test error")

func TestSubscribeReceivesEventsAndStopsOnCancel(t *testing.T) {
	l := &Lantern{
		events:      make(chan Event, 1),
		subscribers: make(map[uint64]subscription),
	}
	events, unsubscribe := l.Subscribe(1)
	l.emit(nil, Event{TransferID: "transfer-1", Type: EventTransferDone})

	got := <-events
	if got.TransferID != "transfer-1" || got.Type != EventTransferDone {
		t.Fatalf("got %+v", got)
	}
	unsubscribe()
	if _, ok := <-events; ok {
		t.Fatal("subscription remained open after cancellation")
	}
}

func TestSubscribeAfterCloseIsClosed(t *testing.T) {
	l := &Lantern{
		events:      make(chan Event, 1),
		subscribers: make(map[uint64]subscription),
		closed:      true,
	}
	events, unsubscribe := l.Subscribe(1)
	defer unsubscribe()
	if _, ok := <-events; ok {
		t.Fatal("subscription was open after close")
	}
}

func TestNewSessionHasIDImmediately(t *testing.T) {
	l := &Lantern{
		events:      make(chan Event, 1),
		subscribers: make(map[uint64]subscription),
	}
	s := l.newSession(context.Background(), "code-1")
	defer s.Close()
	if s.ID() != "code-1" {
		t.Fatalf("session ID is %q, want code-1", s.ID())
	}
	if s.State() != TransferRunning {
		t.Fatalf("session state is %v, want running", s.State())
	}
	select {
	case <-s.Done():
		t.Fatal("fresh session reports done")
	default:
	}
}

func TestSessionTracksOnlyItsTransfer(t *testing.T) {
	l := &Lantern{
		events:      make(chan Event, 1),
		subscribers: make(map[uint64]subscription),
	}
	s := l.newSession(context.Background(), "transfer-1")
	defer s.Close()

	l.emit(s, Event{TransferID: "transfer-2", Type: EventTransferDone})
	if s.State() != TransferRunning {
		t.Fatalf("unrelated event changed state to %v", s.State())
	}
	l.emit(s, Event{TransferID: "transfer-1", Type: EventTransferProgress, Bytes: 1, Total: 2})
	if s.State() != TransferRunning {
		t.Fatalf("progress event changed state to %v", s.State())
	}
	l.emit(s, Event{TransferID: "transfer-1", Type: EventTransferDone})
	if s.State() != TransferDone {
		t.Fatalf("session state is %v, want done", s.State())
	}
	select {
	case <-s.Done():
	default:
		t.Fatal("session did not close Done")
	}
}

func TestSessionFailsOnTransferError(t *testing.T) {
	l := &Lantern{
		events:      make(chan Event, 1),
		subscribers: make(map[uint64]subscription),
	}
	s := l.newSession(context.Background(), "transfer-9")
	defer s.Close()

	l.emit(s, Event{TransferID: "transfer-9", Type: EventError, Err: errTest})
	if s.State() != TransferFailed {
		t.Fatalf("session state is %v, want failed", s.State())
	}
	select {
	case <-s.Done():
	default:
		t.Fatal("failed session did not close Done")
	}
}

func TestEmitDoesNotBlockOnSlowSubscriber(t *testing.T) {
	l := &Lantern{
		events:      make(chan Event, 64),
		subscribers: make(map[uint64]subscription),
	}
	slow, unsubSlow := l.Subscribe(1)
	defer unsubSlow()
	fast, unsubFast := l.Subscribe(64)
	defer unsubFast()

	// Fill the slow subscriber so its buffer is full and unread.
	l.emit(nil, Event{TransferID: "x", Type: EventTransferProgress, Bytes: 1, Total: 10})
	<-slow // consume one to leave buffer state deterministic

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 20; i++ {
			l.emit(nil, Event{TransferID: "x", Type: EventTransferProgress, Bytes: int64(i), Total: 20})
		}
		l.emit(nil, Event{TransferID: "x", Type: EventTransferDone})
	}()

	done := make(chan struct{})
	go func() {
		defer close(done)
		wg.Wait()
	}()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("emit blocked on slow subscriber")
	}

	select {
	case _, ok := <-fast:
		if !ok {
			t.Fatal("fast subscriber closed without a delivery")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("fast subscriber received nothing")
	}
}

// A peer the network has not announced must still be dialable from the
// cached addresses, so a restart can reach a paired device immediately.
func TestResolvePeerUsesCachedAddrs(t *testing.T) {
	ln, err := New(Config{LoopbackOnly: true, DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })

	other, err := New(Config{LoopbackOnly: true, DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { other.Close() })

	// Learn the peer's addresses, then forget them from the peerstore so the
	// only remaining source is the cache.
	target := other.Node().Host.ID().String()
	addrs := make([]string, 0)
	for _, a := range other.Node().Host.Addrs() {
		addrs = append(addrs, a.String())
	}
	ln.WithKnownAddrs(func(string) []string { return addrs })
	ln.Node().Host.Peerstore().ClearAddrs(other.Node().Host.ID())

	pi, err := ln.resolvePeer(context.Background(), target)
	if err != nil {
		t.Fatalf("resolvePeer should fall back to cached addresses: %v", err)
	}
	if len(pi.Addrs) == 0 {
		t.Fatal("resolved peer has no addresses to dial")
	}
	if pi.ID != other.Node().Host.ID() {
		t.Fatal("resolved the wrong peer")
	}
}

func TestResolvePeerFailsCleanlyWhenUnknown(t *testing.T) {
	ln, err := New(Config{LoopbackOnly: true, DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })

	// A well-formed peer ID with no host behind it. Starting a real node and
	// calling it "unknown" is wrong: it is on the network, and discovery can
	// find it before the resolve gives up.
	unknownKey, _, err := libpcrypto.GenerateEd25519Key(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	unknown, err := peer.IDFromPrivateKey(unknownKey)
	if err != nil {
		t.Fatal(err)
	}
	ln.WithKnownAddrs(func(string) []string { return nil })

	_, err = ln.resolvePeer(context.Background(), unknown.String())
	if err == nil {
		t.Fatal("expected an error for a peer that is not on the network")
	}
	// The message has to tell an agent what to do about it.
	if !strings.Contains(err.Error(), "network") {
		t.Fatalf("error should be actionable, got: %v", err)
	}
}

func TestResolvePeerRejectsGarbage(t *testing.T) {
	ln, err := New(Config{LoopbackOnly: true, DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	if _, err := ln.resolvePeer(context.Background(), "not-a-peer-id"); err == nil {
		t.Fatal("expected a decode error")
	}
}

func TestResolvePeerUsesThePairedLookupWhenNoAddressIsKnown(t *testing.T) {
	checkPairedLookup(t, false)
}

func TestResolvePeerRecoversFromAStaleAddress(t *testing.T) {
	checkPairedLookup(t, true)
}

func checkPairedLookup(t *testing.T, stale bool) {
	t.Helper()
	ln, err := New(Config{LoopbackOnly: true, DataDir: t.TempDir(), Bootstrap: []string{"none"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })

	other, err := New(Config{LoopbackOnly: true, DataDir: t.TempDir(), Bootstrap: []string{"none"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { other.Close() })
	target := other.Node().Host.ID()

	if stale {
		// A local port with no Lantern device stands in for the old route.
		addr, err := multiaddr.NewMultiaddr("/ip4/127.0.0.1/tcp/1")
		if err != nil {
			t.Fatal(err)
		}
		ln.Node().Host.Peerstore().AddAddr(target, addr, time.Minute)
		ln.WithKnownAddrs(func(string) []string { return []string{addr.String()} })
	}
	called := false
	ln.WithPairedLookup(func(_ context.Context, id peer.ID) (peer.AddrInfo, error) {
		called = true
		if id != target {
			t.Errorf("paired lookup asked for %s, want %s", id, target)
		}
		return peer.AddrInfo{ID: id, Addrs: other.Node().Host.Addrs()}, nil
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	info, err := ln.resolvePeer(ctx, target.String())
	if err != nil {
		t.Fatalf("resolve peer through paired lookup: %v", err)
	}
	if !called || info.ID != target || len(ln.Node().Host.Network().ConnsToPeer(target)) == 0 {
		t.Fatalf("did not connect to %s through paired lookup: %+v", target, info)
	}
}

// A successful dial through a known address avoids a discovery lookup.
func TestResolvePeerPrefersAKnownAddressOverThePairedLookup(t *testing.T) {
	net := mocknet.New()
	t.Cleanup(func() { _ = net.Close() })

	caller, err := net.GenPeer()
	if err != nil {
		t.Fatal(err)
	}
	other, err := net.GenPeer()
	if err != nil {
		t.Fatal(err)
	}
	if err := net.LinkAll(); err != nil {
		t.Fatal(err)
	}

	target := other.ID()
	caller.Peerstore().AddAddrs(target, other.Addrs(), time.Minute)
	ln := &Lantern{node: &p2p.Node{Host: caller}}
	ln.WithPairedLookup(func(context.Context, peer.ID) (peer.AddrInfo, error) {
		t.Fatal("the paired lookup ran before the known address connected")
		return peer.AddrInfo{}, nil
	})

	info, err := ln.resolvePeer(context.Background(), target.String())
	if err != nil {
		t.Fatal(err)
	}
	if info.ID != target || caller.Network().Connectedness(target) != network.Connected {
		t.Fatalf("did not connect to %s through a known address: %+v", target, info)
	}
}
