package p2p

// Tests for the window between "destination does not exist" and the publish.
//
// The check happens before the content arrives; the publish happens after it
// has been verified. Another writer can create the destination in between, and
// overwrite:false must still mean "do not replace what is there".

import (
	"os"
	"path/filepath"
	"testing"
)

// A file created in the window must not be replaced by a write that did not
// ask for overwrite. The write is refused and the other writer's content stays.
func TestFSWriteWithoutOverwriteDoesNotReplaceARacedFile(t *testing.T) {
	root := t.TempDir()
	requester, pi := fsPairWith(t, root, writePolicy(root, 0))
	dst := filepath.Join(root, "report.txt")

	old := beforePlace
	beforePlace = func(path string) {
		// The receiver resolves the parent through symlinks, so on macOS the
		// path is under /private/var while dst is under /var. The base name is
		// what identifies this test's destination.
		if filepath.Base(path) != filepath.Base(dst) {
			return
		}
		if err := os.WriteFile(dst, []byte("created concurrently"), 0o600); err != nil {
			t.Errorf("stage the raced file: %v", err)
		}
	}
	t.Cleanup(func() { beforePlace = old })

	content := []byte("pushed")
	out := pushWithDigest(t, requester, pi, dst, content, digestOf(content), false, false)
	if out.refused() == "" {
		t.Fatal("a write that lost the race must be refused, not replace the file")
	}
	got, err := os.ReadFile(dst)
	if err != nil {
		t.Fatalf("the raced file is gone: %v", err)
	}
	if string(got) != "created concurrently" {
		t.Fatalf("the raced file was replaced: got %q", got)
	}
	assertNoDebris(t, root, filepath.Base(dst))
}

// A directory created in the window must not be moved aside and deleted. The
// push fails, because a non-empty destination cannot be renamed over, and the
// other writer's tree stays.
func TestFSDirWriteWithoutOverwriteDoesNotDeleteARacedTree(t *testing.T) {
	root := t.TempDir()
	requester, pi := fsPairWith(t, root, writePolicy(root, 0))
	dst := filepath.Join(root, "inbox", "photos")

	old := beforePlace
	beforePlace = func(path string) {
		if filepath.Base(path) != filepath.Base(dst) {
			return
		}
		if err := os.MkdirAll(dst, 0o755); err != nil {
			t.Errorf("stage the raced tree: %v", err)
			return
		}
		if err := os.WriteFile(filepath.Join(dst, "keep.txt"), []byte("someone else's tree"), 0o644); err != nil {
			t.Errorf("stage the raced file: %v", err)
		}
	}
	t.Cleanup(func() { beforePlace = old })

	_, _, err := pushDirOver(t, requester, pi, dst, false)
	if err == nil {
		t.Fatal("a directory push that lost the race must fail, not replace the tree")
	}
	got, readErr := os.ReadFile(filepath.Join(dst, "keep.txt"))
	if readErr != nil {
		t.Fatalf("the raced tree is missing after push failed with %v: %v", err, readErr)
	}
	if string(got) != "someone else's tree" {
		t.Fatalf("the raced tree was replaced: got %q", got)
	}
	// The raced tree is expected to stay; what must not stay is a staging
	// directory from the failed expansion.
	if leftovers, _ := filepath.Glob(filepath.Join(filepath.Dir(dst), ".lantern-*")); len(leftovers) != 0 {
		t.Fatalf("a failed push left staging directories behind: %v", leftovers)
	}
}
