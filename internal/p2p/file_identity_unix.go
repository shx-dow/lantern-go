//go:build linux || darwin

package p2p

import (
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

// objectIDFromFile returns a persistent identity for the open filesystem
// object. Device and inode numbers survive a rename and a restart.
func objectIDFromFile(f *os.File) (string, error) {
	var st unix.Stat_t
	if err := unix.Fstat(int(f.Fd()), &st); err != nil {
		return "", err
	}
	return fmt.Sprintf("unix:%d:%d", uint64(st.Dev), uint64(st.Ino)), nil
}
