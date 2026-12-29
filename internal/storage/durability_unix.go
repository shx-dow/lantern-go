//go:build !windows

package storage

import "os"

// SyncDirectory persists changes to the names inside dir, including renames.
func SyncDirectory(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

func publishPrivateFile(src, dst string) error { return os.Rename(src, dst) }
