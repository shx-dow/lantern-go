package change

import (
	"encoding/binary"
	"fmt"
	"golang.org/x/sys/windows"
	"os"
	"runtime"
	"unsafe"
)

var reopen = windows.NewLazySystemDLL("kernel32.dll").NewProc("ReOpenFile")

// Reopen the exact file without sharing writes. An outstanding writer,
// missing journal or unfamiliar record format forces the full hash path.
func pin(f *os.File) (*os.File, string) {
	h, _, _ := reopen.Call(f.Fd(), windows.GENERIC_READ, windows.FILE_SHARE_READ, 0)
	runtime.KeepAlive(f)
	if windows.Handle(h) == windows.InvalidHandle {
		return nil, ""
	}
	g := os.NewFile(h, f.Name())
	v := stamp(g)
	if v == "" {
		g.Close()
		return nil, ""
	}
	return g, v
}
func stamp(f *os.File) string {
	defer runtime.KeepAlive(f)
	h := windows.Handle(f.Fd())
	var id windows.ByHandleFileInformation
	// Keep the variable-size USN record aligned for the filesystem driver.
	var record [128]uint64
	b := unsafe.Slice((*byte)(unsafe.Pointer(&record)), int(unsafe.Sizeof(record)))
	var n uint32
	var basic [5]int64
	a := windows.GetFileInformationByHandle(h, &id)
	c := windows.GetFileInformationByHandleEx(h, windows.FileBasicInfo, (*byte)(unsafe.Pointer(&basic)), 40)
	e := windows.DeviceIoControl(h, windows.FSCTL_READ_FILE_USN_DATA, nil, 0, &b[0], uint32(len(b)), &n, nil)
	if a != nil || c != nil || e != nil || n < 32 || binary.LittleEndian.Uint16(b[4:]) != 2 {
		return ""
	}
	usn := binary.LittleEndian.Uint64(b[24:])
	if usn == 0 {
		return ""
	}
	return fmt.Sprint([]uint64{uint64(id.VolumeSerialNumber), uint64(id.FileIndexHigh)<<32 | uint64(id.FileIndexLow), uint64(id.FileSizeHigh)<<32 | uint64(id.FileSizeLow), uint64(basic[0]), uint64(basic[2]), uint64(basic[3]), usn})
}

var power = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetSystemPowerStatus")

// Saver reports the Windows energy saver flag; no polling worker is needed.
func Saver() bool {
	var status [12]byte
	ok, _, _ := power.Call(uintptr(unsafe.Pointer(&status)))
	return ok != 0 && status[3] == 1
}
