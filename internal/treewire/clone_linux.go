package treewire

import (
	"golang.org/x/sys/unix"
	"os"
)

func supportsClone(*os.Root) bool { return true }
func cloneFile(dst, src *os.File, _ int64) bool {
	return unix.IoctlFileClone(int(dst.Fd()), int(src.Fd())) == nil
}
