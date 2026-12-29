//go:build windows

package p2p

import (
	"fmt"
	"os"

	"golang.org/x/sys/windows"
)

// objectIDFromFile returns a persistent identity for the open filesystem
// object. On NTFS this is the volume serial and file index, which survives a
// rename and a restart, unlike a path.
func objectIDFromFile(f *os.File) (string, error) {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &info); err != nil {
		return "", err
	}
	return fmt.Sprintf("windows:%08x:%08x:%08x",
		info.VolumeSerialNumber, info.FileIndexHigh, info.FileIndexLow), nil
}
