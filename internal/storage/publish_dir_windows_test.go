package storage

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func TestSyncDirectoryWindows(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "parent")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := SyncDirectory(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if err := SyncDirectory(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("sync missing parent: %v", err)
	}
}

func TestDirectoryFlushFailureClosesHandle(t *testing.T) {
	dir := t.TempDir()
	path, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		t.Fatal(err)
	}
	// FlushFileBuffers requires write access. Use a read-only handle to
	// exercise the real failure path without changing the directory ACL.
	h, err := windows.CreateFile(path, windows.GENERIC_READ, windows.FILE_SHARE_READ,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := syncAndCloseDirectory(h, dir); !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		t.Fatalf("flush read-only handle: %v", err)
	}
	if err := os.Remove(dir); err != nil {
		t.Fatalf("directory still in use after failed flush: %v", err)
	}
}
