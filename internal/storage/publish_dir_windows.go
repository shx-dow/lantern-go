package storage

import (
	"os"
	"strings"

	"golang.org/x/sys/windows"
)

// PublishDirIfAbsent atomically moves src to dst if dst is vacant.
func PublishDirIfAbsent(src, dst string) error {
	return moveWriteThrough(src, dst, 0)
}

func publishPrivateFile(src, dst string) error {
	return moveWriteThrough(src, dst, windows.MOVEFILE_REPLACE_EXISTING)
}

// SyncDirectory has no portable Windows directory-handle equivalent.
// Use write-through moves. Other metadata changes such as recursive
// deletion do not have the same guarantee.
func SyncDirectory(string) error { return nil }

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
