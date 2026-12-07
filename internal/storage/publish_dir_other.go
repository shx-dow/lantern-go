//go:build !linux && !darwin && !windows

package storage

import "os"

// PublishDirIfAbsent returns an unsupported error on this platform.
func PublishDirIfAbsent(src, dst string) error {
	return &os.LinkError{Op: "publish directory", Old: src, New: dst, Err: os.ErrInvalid}
}
