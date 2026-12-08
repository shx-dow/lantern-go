package p2p

// Tests for how a read reaches the file it was allowed to read.
//
// A peer's path is checked against the shared roots and then opened. Those are
// two steps, and between them a directory can be replaced with a symlink. The
// open goes through os.Root so the kernel resolves the rest from the root
// down, and the swap cannot lead outside the shared tree.

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

// A directory swapped for a symlink to an outside tree after the containment
// check used to be followed by the absolute open, so the read served a file the
// peer was never allowed to see.
func TestFSReadRefusesADirectorySwappedForALinkAfterResolve(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(root, "docs", "note.txt"), "inside the shared tree")

	outside := t.TempDir()
	writeFile(t, filepath.Join(outside, "note.txt"), "secret outside the shared tree")

	requester, pi := fsPair(t, root)

	old := beforeRead
	var once sync.Once
	var swapErr error
	beforeRead = func(string) {
		once.Do(func() {
			if err := os.Rename(filepath.Join(root, "docs"), filepath.Join(root, "docs-real")); err != nil {
				swapErr = err
				return
			}
			swapErr = os.Symlink(outside, filepath.Join(root, "docs"))
		})
	}
	t.Cleanup(func() { beforeRead = old })

	_, _, data, _, err := requester.ReadFS(fsCtx(t), pi, FSRequest{
		Op:   OpRead,
		Path: filepath.Join(root, "docs", "note.txt"),
	})
	if swapErr != nil {
		t.Fatalf("swap the directory: %v", swapErr)
	}
	if err == nil {
		t.Fatalf("a read that would follow the swapped symlink succeeded and returned %q", data)
	}
	if got := fmt.Sprint(data); got == "secret outside the shared tree" {
		t.Fatalf("a read escaped the shared tree: %q", data)
	}
}

// The guarantee is not "no symlinks": a relative link that stays inside the
// shared tree is still served, so an ordinary shared tree keeps working.
func TestFSReadStillFollowsALinkInsideTheRoot(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "real.txt"), "inside")
	if err := os.Symlink("real.txt", filepath.Join(root, "link.txt")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	requester, pi := fsPair(t, root)
	_, _, data, _, err := requester.ReadFS(fsCtx(t), pi, FSRequest{
		Op:   OpRead,
		Path: filepath.Join(root, "link.txt"),
	})
	if err != nil {
		t.Fatalf("a link inside the shared tree should be served: %v", err)
	}
	if string(data) != "inside" {
		t.Fatalf("content = %q, want %q", data, "inside")
	}
}
