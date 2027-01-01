package change

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestVersion(t *testing.T) {
	t.Setenv("LANTERN_DELTA", "auto")
	dir := t.TempDir()
	path := filepath.Join(dir, "source")
	calls := 0
	read := func(want string) {
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		got, err := Digest(dir, f, func() (string, error) {
			calls++
			b, e := os.ReadFile(path)
			return fmt.Sprintf("%x", sha256.Sum256(b)), e
		})
		if err != nil || got != fmt.Sprintf("%x", sha256.Sum256([]byte(want))) {
			t.Fatal(got, err)
		}
	}
	if err := os.WriteFile(path, []byte("before"), 0600); err != nil {
		t.Fatal(err)
	}
	fi, _ := os.Stat(path)
	read("before")
	read("before")
	t.Log("hashes for two opens", calls)
	// Simulate a fresh daemon and force a disk lookup. A torn slot must
	// lead to a rehash even if all metadata is still unchanged.
	reset := func() { lock.Lock(); recent = [256]result{}; lock.Unlock() }
	reset()
	files, err := filepath.Glob(filepath.Join(dir, "change-v1-*"))
	if err != nil {
		t.Fatal(err)
	}
	if len(files) > 0 {
		n := calls
		read("before")
		if calls != n {
			t.Fatal("lost persistent digest after memory reset")
		}
		reset()
		for _, slot := range files {
			if err := os.WriteFile(slot, []byte("bad"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		read("before")
		if calls != n+1 {
			t.Fatal("corrupt slot accepted")
		}
	}
	t.Setenv("LANTERN_DELTA", "off")
	n := calls
	read("before")
	if calls != n+1 {
		t.Fatal("cache opt-out ignored")
	}
	t.Setenv("LANTERN_DELTA", "auto")
	if err := os.WriteFile(path, []byte("edited"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, fi.ModTime(), fi.ModTime()); err != nil {
		t.Fatal(err)
	}
	read("edited")
}

func TestDownloadCommitment(t *testing.T) {
	t.Setenv("LANTERN_DELTA", "auto")
	path := filepath.Join(t.TempDir(), "source")
	if err := os.WriteFile(path, []byte("before"), 0600); err != nil {
		t.Fatal(err)
	}
	first, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	read := func(want string) {
		t.Helper()
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		got, err := DownloadDigest(f, int64(len(want)), func() (string, error) {
			calls++
			b, e := os.ReadFile(path)
			return fmt.Sprintf("%x", sha256.Sum256(b)), e
		})
		if err != nil || got != fmt.Sprintf("%x", sha256.Sum256([]byte(want))) {
			t.Fatal(got, err)
		}
	}
	read("before")
	read("before")
	t.Log("hashes for two downloads", calls)
	if err := os.WriteFile(path, []byte("edited"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, first.ModTime(), first.ModTime()); err != nil {
		t.Fatal(err)
	}
	read("edited")
	n := calls
	t.Setenv("LANTERN_DELTA", "off")
	read("edited")
	if calls != n+1 {
		t.Fatal("download bypass ignored")
	}
}
