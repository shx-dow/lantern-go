package storage

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestPublishPrivateFileWithBusyReader(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "journal.json")
	if err := WritePrivateFile(path, []byte("old")); err != nil {
		t.Fatal(err)
	}
	reader, err := os.Open(path) // Windows opens without FILE_SHARE_DELETE.
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	if err := WritePrivateFile(path, []byte("blocked")); err == nil {
		t.Fatal("replacement succeeded with a persistent sharing conflict")
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "old" {
		t.Fatalf("previous content changed: %q, %v", b, err)
	}
	timer := time.AfterFunc(20*time.Millisecond, func() { reader.Close() })
	defer timer.Stop()
	if err := WritePrivateFile(path, []byte("new")); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "new" {
		t.Fatalf("replacement content: %q, %v", b, err)
	}
}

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
