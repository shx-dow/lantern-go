package treewire

import (
	"golang.org/x/sys/windows"
	"os"
	"runtime"
	"unsafe"
)

func supportsClone(root *os.Root) bool {
	d, err := root.Open(".")
	if err != nil {
		return false
	}
	defer d.Close()
	var flags uint32
	const blockRefcounting = 0x08000000
	return windows.GetVolumeInformationByHandle(windows.Handle(d.Fd()), nil, 0, nil, nil, &flags, nil, 0) == nil && flags&blockRefcounting != 0
}
func cloneFile(dst, src *os.File, n int64) bool {
	if dst.Truncate(n) != nil {
		return false
	}
	// DUPLICATE_EXTENTS_DATA uses an eight-byte aligned offset after HANDLE.
	data := struct {
		Source                           uint64
		SourceOffset, DestOffset, Length int64
	}{Source: uint64(src.Fd()), Length: n}
	var done uint32
	err := windows.DeviceIoControl(windows.Handle(dst.Fd()), windows.FSCTL_DUPLICATE_EXTENTS_TO_FILE, (*byte)(unsafe.Pointer(&data)), uint32(unsafe.Sizeof(data)), nil, 0, &done, nil)
	runtime.KeepAlive(src)
	return err == nil
}
