package p2p

import (
	"os"
	"path/filepath"
	"testing"
)

// Exercise the actual placement paths, including parents created by the
// receiver and descendants expanded from an archive.
func TestPushPrivateRootPermissions(t *testing.T) {
	root := t.TempDir()
	check := privatePushRoot(t, root)
	requester, pi := fsPairWith(t, root, writePolicy(root, 0))
	file := filepath.Join(root, "parent", "file.txt")
	tree := filepath.Join(root, "tree")
	for _, overwrite := range []bool{false, true} {
		payload := "first"
		if overwrite {
			payload = "replacement"
		}
		if _, _, err := requester.WriteFS(fsCtx(t), pi, file, []byte(payload), overwrite); err != nil {
			t.Fatal(err)
		}
		if _, _, err := pushDirOver(t, requester, pi, tree, overwrite); err != nil {
			t.Fatal(err)
		}
		for path, want := range map[string]string{
			file: payload,
			filepath.Join(tree, "sub", "deep", "d.txt"): "deep",
		} {
			if got, err := os.ReadFile(path); err != nil || string(got) != want {
				t.Fatalf("%s: got %q, %v, want %q", path, got, err, want)
			}
		}
		for _, rel := range []string{"parent", "parent/file.txt", "tree", "tree/top.txt",
			"tree/sub", "tree/sub/nested.txt", "tree/sub/deep", "tree/sub/deep/d.txt"} {
			check(filepath.Join(root, rel))
		}
	}
}
