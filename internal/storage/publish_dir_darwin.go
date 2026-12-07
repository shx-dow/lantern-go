package storage

import (
	"os"

	"golang.org/x/sys/unix"
)

// PublishDirIfAbsent atomically moves src to dst if dst is vacant.
func PublishDirIfAbsent(src, dst string) error {
	if err := unix.RenameatxNp(unix.AT_FDCWD, src, unix.AT_FDCWD, dst, unix.RENAME_EXCL); err != nil {
		return &os.LinkError{Op: "publish directory", Old: src, New: dst, Err: err}
	}
	return nil
}
