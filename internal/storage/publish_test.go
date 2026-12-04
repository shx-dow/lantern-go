package storage

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestPublishFileIfAbsentLeavesSourceWhenLinkFails(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "staged")
	dst := filepath.Join(dir, "final")
	// The filesystem refuses to hard-link a directory, but can rename it.
	// This exercises the link error without requiring a separate filesystem.
	if err := os.Mkdir(src, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := PublishFileIfAbsent(src, dst); err == nil {
		t.Fatal("publish succeeded after the link failed")
	}
	if _, err := os.Stat(src); err != nil {
		t.Fatalf("staged path was not preserved: %v", err)
	}
	if _, err := os.Lstat(dst); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("destination should be absent: %v", err)
	}
}
