package storage

import (
	"fmt"
	"os"
)

// PublishFileIfAbsent moves a staged file into place using a hard link.
// An occupied destination returns an error matching os.ErrExist. If the
// filesystem cannot link the file, the staged file stays at src.
func PublishFileIfAbsent(src, dst string) error {
	if err := os.Link(src, dst); err != nil {
		return fmt.Errorf("publish %s without overwriting: %w", dst, err)
	}
	if err := os.Remove(src); err != nil {
		return fmt.Errorf("file landed at %s but the staged copy %s could not be removed: %w", dst, src, err)
	}
	return nil
}
