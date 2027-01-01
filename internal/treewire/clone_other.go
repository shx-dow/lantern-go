//go:build !linux && !windows

package treewire

import "os"

func supportsClone(*os.Root) bool              { return false }
func cloneFile(*os.File, *os.File, int64) bool { return false }
