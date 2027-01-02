package p2p

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/shx-dow/lantern-go/internal/protocol"
	"github.com/shx-dow/lantern-go/internal/treewire"
)

func TestTreeUpload(t *testing.T) {
	src, root := t.TempDir(), t.TempDir()
	dest := filepath.Join(root, "out")
	n, pi := fsPairWith(t, root, writePolicy(root, 0))
	ctx := fsCtx(t)
	data := bytes.Repeat([]byte("a"), (4<<20)+1)
	if err := os.WriteFile(filepath.Join(src, "large"), data, 0600); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(src, "empty"), "")
	resp, sum, err := n.PushTreeFS(ctx, pi, src, dest, false)
	if err != nil || sum == "" || resp.SHA256 != sum || len(resp.Entries) != 2 {
		t.Fatal(resp, err)
	}
	if b, err := os.ReadFile(filepath.Join(dest, "large")); err != nil || !bytes.Equal(b, data) {
		t.Fatal("bad segmented file", err)
	}
	if _, _, err := n.PushTreeFS(ctx, pi, src, dest, false); err == nil || errors.Is(err, treewire.ErrLegacy) {
		t.Fatal("overwrite refusal", err)
	}
	if _, _, err := n.PushTreeFS(ctx, pi, t.TempDir(), dest, true); err != nil {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(dest); err != nil || len(entries) != 0 {
		t.Fatal(entries, err)
	}
}
func TestTreeUnsupported(t *testing.T) {
	a, b := fsHost(t), fsHost(t)
	b.RegisterFSHandler()
	b.Host.RemoveStreamHandler(treeProtocolID)
	_, _, err := a.PushTreeFS(fsCtx(t), peer.AddrInfo{ID: b.Host.ID(), Addrs: b.Host.Addrs()}, t.TempDir(), "out", false)
	if !errors.Is(err, treewire.ErrLegacy) {
		t.Fatal(err)
	}
}

func TestTreeBadDigestPreservesDestination(t *testing.T) {
	root := t.TempDir()
	dest := filepath.Join(root, "out")
	if err := os.Mkdir(dest, 0700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dest, "original"), "keep")
	n, pi := fsPairWith(t, root, writePolicy(root, 0))
	ctx := fsCtx(t)
	if err := n.Host.Connect(ctx, pi); err != nil {
		t.Fatal(err)
	}
	s, err := n.openPayloadStream(ctx, pi.ID, treeProtocolID)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if deadline, ok := ctx.Deadline(); ok {
		s.SetDeadline(deadline)
	}
	source, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	plan, err := treewire.Build(ctx, source, 1024)
	if err != nil {
		t.Fatal(err)
	}
	req := FSRequest{Op: OpWrite, Unpack: true, Overwrite: true, ContentLen: 1, Length: 1, SHA256: plan.Digest()}
	req.setPath(dest)
	if err := protocol.WriteMetadata(s, req); err != nil {
		t.Fatal(err)
	}
	for _, body := range [][]byte{{1}, make([]byte, 32)} {
		var ready FSResponse
		if err := protocol.ReadMetadata(s, &ready); err != nil || !ready.Ready {
			t.Fatal(ready, err)
		}
		if err := protocol.WriteFull(s, body); err != nil {
			t.Fatal(err)
		}
	}
	var reply FSResponse
	if err := protocol.ReadMetadata(s, &reply); err != nil || reply.Error != "tree digest mismatch" {
		t.Fatal(reply, err)
	}
	if b, err := os.ReadFile(filepath.Join(dest, "original")); err != nil || string(b) != "keep" {
		t.Fatal(string(b), err)
	}
	if all, err := os.ReadDir(root); err != nil || len(all) != 1 {
		t.Fatal("residual staging files", all, err)
	}
}

func TestConfirmTreeRejectsAncestorEscape(t *testing.T) {
	// Production passes a resolved destination. CI temp paths can contain
	// symlinks on macOS or short directory names on Windows.
	parent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	shared := filepath.Join(parent, "shared")
	outside := filepath.Join(parent, "outside", "tree")
	for _, dir := range []string{shared, outside} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(t, filepath.Join(outside, "member"), "private")
	perm, err := inheritedPerm(outside)
	if err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(outside)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	plan, err := treewire.Build(t.Context(), root, 1024)
	if err != nil {
		t.Fatal(err)
	}
	req := FSRequest{ContentLen: plan.Size(), Length: plan.ManifestSize(), SHA256: plan.Digest(), TreeSum: plan.QuickDigest(root, perm.file, nil)}
	var reply bytes.Buffer
	if req.TreeSum == "" {
		t.Fatal("control digest unavailable")
	}
	if !confirmTree(&reply, req, outside, perm, writePolicy(parent, 0), []string{parent}) {
		t.Fatal("control receipt failed")
	}
	if err := os.Symlink(filepath.Join("..", "outside"), filepath.Join(shared, "alias")); err != nil {
		t.Skip(err)
	}
	reply.Reset()
	if confirmTree(&reply, req, filepath.Join(shared, "alias", "tree"), perm, writePolicy(shared, 0), []string{shared}) || reply.Len() != 0 {
		t.Fatal("confirmed an escaped destination")
	}
}
