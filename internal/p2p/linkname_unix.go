//go:build unix

package p2p

import (
	"os"
	"syscall"
)

// singleLink reports whether f has exactly one name on disk. A partial belongs
// to one download, so any other name is a link planted to point a resume at a
// file outside the output directory.
func singleLink(f *os.File) bool {
	fi, err := f.Stat()
	if err != nil {
		return false
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	return ok && st.Nlink == 1
}
