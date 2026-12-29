package storage

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// A second daemon on the same directory must be refused, and freeing the dir
// must make it acquirable again. Controls the wiring in daemonapp, where the
// refusal is what stops two processes sharing one identity.
func TestAcquireDirLock(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")

	release, err := AcquireDirLock(dir)
	if err != nil {
		t.Fatalf("first acquire: %v", err)
	}

	if runtime.GOOS != "windows" {
		fi, err := os.Stat(dir)
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm()&0077 != 0 {
			t.Errorf("state directory permissions = %v, want owner-only", fi.Mode().Perm())
		}
	}
	_, err = AcquireDirLock(dir)
	if !errors.Is(err, ErrDirLocked) {
		t.Fatalf("second acquire: got %v, want ErrDirLocked", err)
	}

	if err := release(); err != nil {
		t.Fatalf("release: %v", err)
	}
	release2, err := AcquireDirLock(dir)
	if err != nil {
		t.Fatalf("re-acquire after release: %v", err)
	}
	_ = release2()
}
