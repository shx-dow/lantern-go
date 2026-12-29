//go:build !windows

package p2p

import (
	"os"
	"testing"
)

func privatePushRoot(t *testing.T, root string) func(string) {
	t.Helper()
	if err := os.Chmod(root, 0o700); err != nil {
		t.Fatal(err)
	}
	return func(path string) {
		t.Helper()
		fi, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		want := os.FileMode(0o600)
		if fi.IsDir() {
			want = 0o700
		}
		if got := fi.Mode().Perm(); got != want {
			t.Errorf("%s: permissions %04o, want %04o", path, got, want)
		}
	}
}
