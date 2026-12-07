//go:build linux || darwin || windows

package storage

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestPublishDirIfAbsentPreservesAnEmptyDestination(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "stage")
	dst := filepath.Join(root, "destination")
	for _, dir := range []string{src, dst} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(src, "incoming.txt"), []byte("incoming"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := PublishDirIfAbsent(src, dst); !errors.Is(err, os.ErrExist) {
		t.Fatalf("occupied destination: got %v, want an existence error", err)
	}
	if entries, err := os.ReadDir(dst); err != nil || len(entries) != 0 {
		t.Fatalf("destination changed: %v, %v", entries, err)
	}
	if err := os.Remove(dst); err != nil {
		t.Fatal(err)
	}
	if err := PublishDirIfAbsent(src, dst); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(dst, "incoming.txt")); err != nil || string(got) != "incoming" {
		t.Fatalf("staged file did not land: %q, %v", got, err)
	}
}
