//go:build windows

package p2p

import (
	"os"

	"golang.org/x/sys/windows"
)

// singleLink reports whether f has exactly one name on disk. A partial belongs
// to one download, so any other name is a link planted to point a resume at a
// file outside the output directory.
func singleLink(f *os.File) bool {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &info); err != nil {
		return false
	}
	return info.NumberOfLinks == 1
}
