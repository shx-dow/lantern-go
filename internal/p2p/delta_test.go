package p2p

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io"
	"math/rand"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/shx-dow/lantern-go/internal/delta"
	"github.com/shx-dow/lantern-go/internal/protocol"
)

func TestDeltaInterruptedUpload(t *testing.T) {
	t.Setenv("LANTERN_DELTA", "auto")
	root := t.TempDir()
	n, pi := fsPairWith(t, root, writePolicy(root, 0))
	ctx := fsCtx(t)
	path := filepath.Join(root, "resume.bin")
	data := make([]byte, 12<<20)
	rand.New(rand.NewSource(104)).Read(data)
	req := FSRequest{Op: OpWrite, Delta: true, ContentLen: int64(len(data)), SHA256: fmt.Sprintf("%x", sha256.Sum256(data))}
	req.setPath(path)
	open := func(wantDelta bool) network.Stream {
		s, err := n.openFSStream(ctx, pi)
		if err != nil {
			t.Fatal(err)
		}
		if deadline, ok := ctx.Deadline(); ok {
			s.SetDeadline(deadline)
		}
		if err := protocol.WriteMetadata(s, req); err != nil {
			t.Fatal(err)
		}
		var ready FSResponse
		if err := protocol.ReadMetadata(s, &ready); err != nil || !ready.Ready || ready.Delta != wantDelta {
			t.Fatal(ready, err)
		}
		return s
	}
	first := open(false)
	defer first.Close()
	if err := protocol.WriteFull(first, data[:4<<20]); err != nil {
		t.Fatal(err)
	}
	if err := first.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	var fail FSResponse
	if err := protocol.ReadMetadata(first, &fail); err != nil || fail.Error == "" {
		t.Fatal(fail, err)
	}
	if _, err := io.Copy(io.Discard, first); err != nil {
		t.Fatal(err)
	}
	if files, err := os.ReadDir(root); err != nil || len(files) > 0 {
		t.Fatal("partial upload visible", files, err)
	}
	start := time.Now()
	retry := open(true)
	defer retry.Close()
	var resumed delta.Stats
	if _, err := resumed.SendFile(retry, bytes.NewReader(data), req.ContentLen); err != nil {
		t.Fatal(err)
	}
	resp, err := readReceipt(retry)
	if err != nil || resp.SHA256 != req.SHA256 || resumed.Sent != 8<<20 {
		t.Fatal(resp, err, resumed)
	}
	t.Logf("resume logical=%d sent=%d elapsed=%s", resumed.Total, resumed.Sent, time.Since(start))
	if b, err := os.ReadFile(path); err != nil || !bytes.Equal(b, data) {
		t.Fatal("resume data mismatch", err)
	}
}

func TestDeltaOverwrite(t *testing.T) {
	t.Setenv("LANTERN_DELTA", "auto")
	root := t.TempDir()
	n, pi := fsPairWith(t, root, writePolicy(root, 0))
	ctx := fsCtx(t)
	path := filepath.Join(root, "content")
	data := bytes.Repeat([]byte("a"), delta.MinSize)
	if _, _, err := n.WriteFS(ctx, pi, path, data, false); err != nil {
		t.Fatal(err)
	}
	stamp := time.Unix(1000000000, 0)
	if err := os.Chtimes(path, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	if _, _, err := n.WriteFS(ctx, pi, path, data, false); err == nil {
		t.Fatal("no-clobber bypassed")
	}
	if _, _, err := n.WriteFS(ctx, pi, path, data, true); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(path); err != nil || !fi.ModTime().Equal(stamp) {
		t.Fatal("identical destination rewritten", err)
	}
	data[0] = 'b'
	if _, _, err := n.WriteFS(ctx, pi, path, data, true); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(path); err != nil || !bytes.Equal(b, data) {
		t.Fatal("wrong replacement", err)
	}
}

func TestDeltaTreeOverwrite(t *testing.T) {
	t.Setenv("LANTERN_DELTA", "auto")
	root, src := t.TempDir(), t.TempDir()
	n, pi := fsPairWith(t, root, writePolicy(root, 0))
	ctx := fsCtx(t)
	dest := filepath.Join(root, "tree")
	writeFile(t, filepath.Join(src, "big"), string(bytes.Repeat([]byte("z"), 1<<20)))
	writeFile(t, filepath.Join(src, "small"), "first")
	if _, _, err := n.PushTreeFS(ctx, pi, src, dest, false); err != nil {
		t.Fatal(err)
	}
	handle, err := os.Open(dest)
	if err != nil {
		t.Fatal(err)
	}
	before, err := handle.Stat()
	if err != nil {
		t.Fatal(err)
	}
	oldList := listTree
	listTree = func(path string) ([]FSEntry, error) {
		if path != dest {
			return nil, fmt.Errorf("unexpected staged listing %s", path)
		}
		return oldList(path)
	}
	t.Cleanup(func() { listTree = oldList })
	if _, _, err := n.PushTreeFS(ctx, pi, src, dest, true); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(dest)
	if err != nil || !os.SameFile(before, after) {
		t.Fatal("unchanged tree was replaced", err)
	}
	handle.Close()
	listTree = oldList
	// A same-size edit with a restored mtime must still be replaced.
	small := filepath.Join(dest, "small")
	fi, err := os.Stat(small)
	if err != nil {
		t.Fatal(err)
	}
	kept, err := os.Open(filepath.Join(dest, "big"))
	if err != nil {
		t.Fatal(err)
	}
	identity, err := kept.Stat()
	kept.Close()
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, small, "wrong")
	if err := os.Chtimes(small, fi.ModTime(), fi.ModTime()); err != nil {
		t.Fatal(err)
	}
	if _, _, err := n.PushTreeFS(ctx, pi, src, dest, true); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(small); err != nil || string(got) != "first" {
		t.Fatal("stale file accepted", err)
	}
	if latest, err := os.Stat(filepath.Join(dest, "big")); err != nil || !os.SameFile(identity, latest) {
		t.Fatal("rewrote unchanged sibling", err)
	}
	if err := os.Remove(filepath.Join(src, "small")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(src, "added"), "second")
	if _, _, err := n.PushTreeFS(ctx, pi, src, dest, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dest, "small")); !os.IsNotExist(err) {
		t.Fatal("deleted entry remains", err)
	}
	if b, err := os.ReadFile(filepath.Join(dest, "added")); err != nil || string(b) != "second" {
		t.Fatal(err)
	}
	if files, err := os.ReadDir(root); err != nil || len(files) != 1 {
		t.Fatal(files, err)
	}
}

func TestRepeatRequiresReadableOriginal(t *testing.T) {
	root := t.TempDir()
	dst := filepath.Join(root, "file")
	writeFile(t, dst, "same")
	info, err := os.Lstat(dst)
	if err != nil {
		t.Fatal(err)
	}
	info = repeatCandidate(info)
	if info == nil {
		t.Fatal("could not capture file identity")
	}
	n := fsHost(t)
	req := FSRequest{ContentLen: 4, SHA256: digestOfBytes([]byte("same")), Overwrite: true, Delta: true}
	pol := writePolicy(root, 0)
	var reply bytes.Buffer
	n.SetReadAccess(allowAllRoots(t.TempDir()))
	if n.confirmSame(&reply, "test", req, dst, info, pol) || reply.Len() != 0 {
		t.Fatal("revealed a write-only destination")
	}
	n.SetReadAccess(allowAllRoots(root))
	if err := os.Rename(dst, dst+".old"); err != nil {
		t.Fatal(err)
	}
	writeFile(t, dst, "same")
	if n.confirmSame(&reply, "test", req, dst, info, pol) || reply.Len() != 0 {
		t.Fatal("accepted replaced file identity")
	}
}
