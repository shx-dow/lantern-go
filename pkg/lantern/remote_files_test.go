package lantern_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/shx-dow/lantern-go/internal/lanterntest"
)

func TestRemoteFilesDialsKnownPeer(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "notes.md"), []byte("content"), 0600); err != nil {
		t.Fatal(err)
	}
	p := lanterntest.NewPair(t, root)
	ctx := lanterntest.Ctx(t)
	roots, err := p.Receiver.Lantern.RemoteFiles(ctx, p.Sender.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(roots) != 1 || roots[0].Name != root || !roots[0].IsDir {
		t.Fatalf("expected absolute shared root %q, got %+v", root, roots)
	}
	files, err := p.Receiver.Lantern.RemoteFiles(ctx, p.Sender.ID, roots[0].Name)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || files[0].Name != "notes.md" || files[0].IsDir {
		t.Fatalf("unexpected listing: %+v", files)
	}
}

func TestRemoteFilesRefreshesStaleAddress(t *testing.T) {
	root := t.TempDir()
	p := lanterntest.NewPair(t, root)
	p.Receiver.Lantern.WithKnownAddrs(func(string) []string {
		return []string{"/ip4/127.0.0.1/tcp/1"}
	})
	p.Receiver.Lantern.WithPairedLookup(func(_ context.Context, id peer.ID) (peer.AddrInfo, error) {
		return peer.AddrInfo{ID: id, Addrs: p.Sender.Node.Host.Addrs()}, nil
	})
	roots, err := p.Receiver.Lantern.RemoteFiles(lanterntest.Ctx(t), p.Sender.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(roots) != 1 || roots[0].Name != root {
		t.Fatalf("unexpected roots: %+v", roots)
	}
}

func TestRemoteFilesNoRoute(t *testing.T) {
	sender := lanterntest.New(t)
	receiver := lanterntest.New(t)
	noRoute := errors.New("no route")
	receiver.Lantern.WithPairedLookup(func(context.Context, peer.ID) (peer.AddrInfo, error) {
		return peer.AddrInfo{}, noRoute
	})
	_, err := receiver.Lantern.RemoteFiles(lanterntest.Ctx(t), sender.ID, "")
	if !errors.Is(err, noRoute) {
		t.Fatalf("expected lookup failure, got %v", err)
	}
}

// A static address must keep peer-ID operations usable when paired discovery
// returns no route. It must not expand the remote device's shared roots.
func TestStaticPeerRestoresReadWithoutPairedDiscovery(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "notes.txt")
	outside := filepath.Join(t.TempDir(), "private.txt")
	for _, name := range []string{path, outside} {
		if err := os.WriteFile(name, []byte("fixture"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	sender := lanterntest.New(t, root)
	receiver := lanterntest.New(t)
	unavailable := errors.New("paired discovery unavailable")
	calls := 0
	receiver.Lantern.WithPairedLookup(func(context.Context, peer.ID) (peer.AddrInfo, error) {
		calls++
		return peer.AddrInfo{}, unavailable
	})
	ctx := lanterntest.Ctx(t)
	if _, err := receiver.Lantern.ReadRemote(ctx, sender.ID, path, 0, 0); !errors.Is(err, unavailable) {
		t.Fatalf("without address: %v", err)
	}
	var static []string
	for _, addr := range sender.Addrs {
		static = append(static, addr+"/p2p/"+sender.ID)
	}
	if len(receiver.Node.AddStaticPeers(static)) == 0 {
		t.Fatal("no static addresses accepted")
	}
	got, err := receiver.Lantern.ReadRemote(ctx, sender.ID, path, 0, 0)
	if err != nil || string(got.Data) != "fixture" {
		t.Fatalf("static read: %v", err)
	}
	if _, err := receiver.Lantern.ReadRemote(ctx, sender.ID, outside, 0, 0); err == nil {
		t.Fatal("read outside shared root succeeded")
	}
	if _, err := receiver.Lantern.ReadRemote(ctx, sender.ID, path, 0, 0); err != nil {
		t.Fatalf("allowed read after denial: %v", err)
	}
	if calls != 1 {
		t.Fatalf("paired lookups = %d, want only initial failure", calls)
	}
}
