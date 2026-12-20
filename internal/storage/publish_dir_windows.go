package storage

import (
	"errors"
	"os"
	"strings"
	"time"

	"golang.org/x/sys/windows"
)

// PublishDirIfAbsent atomically moves src to dst if dst is vacant.
func PublishDirIfAbsent(src, dst string) error {
	return moveWriteThrough(src, dst, 0)
}

func publishPrivateFile(src, dst string) error {
	// A short-lived open without delete sharing can block replacement of
	// the journal or trust store. Retry only the same atomic rename, never
	// remove the previous file or weaken its permissions.
	for delay := 5 * time.Millisecond; ; delay *= 2 {
		err := moveWriteThrough(src, dst, windows.MOVEFILE_REPLACE_EXISTING)
		if delay > 80*time.Millisecond ||
			(!errors.Is(err, windows.ERROR_ACCESS_DENIED) && !errors.Is(err, windows.ERROR_SHARING_VIOLATION)) {
			return err
		}
		time.Sleep(delay)
	}
}

// SyncDirectory flushes parent metadata after changes such as removing a
// backup. Write-through moves alone do not cover subsequent deletions.
func SyncDirectory(dir string) error {
	path, err := directoryMovePath(dir)
	if err != nil {
		return &os.PathError{Op: "open directory for sync", Path: dir, Err: err}
	}
	const share = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE
	h, err := windows.CreateFile(path, windows.GENERIC_WRITE, share, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return &os.PathError{Op: "open directory for sync", Path: dir, Err: err}
	}
	return syncAndCloseDirectory(h, dir)
}

func syncAndCloseDirectory(h windows.Handle, dir string) error {
	err := windows.FlushFileBuffers(h)
	closeErr := windows.CloseHandle(h)
	if err != nil {
		return &os.PathError{Op: "sync directory", Path: dir, Err: err}
	}
	if closeErr != nil {
		return &os.PathError{Op: "close directory", Path: dir, Err: closeErr}
	}
	return nil
}

func moveWriteThrough(src, dst string, flags uint32) error {
	from, err := directoryMovePath(src)
	if err != nil {
		return &os.LinkError{Op: "publish directory", Old: src, New: dst, Err: err}
	}
	to, err := directoryMovePath(dst)
	if err != nil {
		return &os.LinkError{Op: "publish directory", Old: src, New: dst, Err: err}
	}
	if err := windows.MoveFileEx(from, to, flags|windows.MOVEFILE_WRITE_THROUGH); err != nil {
		return &os.LinkError{Op: "publish directory", Old: src, New: dst, Err: err}
	}
	return nil
}

func directoryMovePath(path string) (*uint16, error) {
	if len(path) >= 248 && !strings.HasPrefix(path, `\\?\`) && !strings.HasPrefix(path, `\\.\`) {
		full, err := windows.FullPath(path)
		if err != nil {
			return nil, err
		}
		if strings.HasPrefix(full, `\\`) {
			path = `\\?\UNC\` + full[2:]
		} else {
			path = `\\?\` + full
		}
	}
	return windows.UTF16PtrFromString(path)
}
