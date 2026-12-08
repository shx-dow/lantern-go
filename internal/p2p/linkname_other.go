//go:build !unix && !windows

package p2p

import "os"

// singleLink has no portable answer on this platform, so a resume is allowed.
// The creation path is still exclusive, which is what keeps a planted link
// from being followed by a new download.
func singleLink(*os.File) bool {
	return true
}
