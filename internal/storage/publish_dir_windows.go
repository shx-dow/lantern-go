package storage

import (
	"os"

	"golang.org/x/sys/windows"
)

// PublishDirIfAbsent atomically moves src to dst if dst is vacant.
func PublishDirIfAbsent(src, dst string) error {
	from, err := windows.UTF16PtrFromString(src)
	if err != nil {
		return &os.LinkError{Op: "publish directory", Old: src, New: dst, Err: err}
	}
	to, err := windows.UTF16PtrFromString(dst)
	if err != nil {
		return &os.LinkError{Op: "publish directory", Old: src, New: dst, Err: err}
	}
	if err := windows.MoveFile(from, to); err != nil {
		return &os.LinkError{Op: "publish directory", Old: src, New: dst, Err: err}
	}
	return nil
}
