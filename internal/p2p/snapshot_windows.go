package p2p

import (
	"os"
	"unsafe"

	"github.com/shx-dow/lantern-go/internal/change"
	"golang.org/x/sys/windows"
)

var snapshotBusy = make(chan struct{}, 1)
var memoryStatus = windows.NewLazySystemDLL("kernel32.dll").NewProc("GlobalMemoryStatusEx")

// Only one download may actively buffer a file. Decline the optimization
// on constrained hosts and leave other streams on the bounded frame path.
func reserveSnapshot(size int64) ([]byte, func()) {
	mode := os.Getenv("LANTERN_DOWNLOAD_SNAPSHOT")
	// The large-file experiment reduced reads but increased latency and RSS.
	// Keep that trade-off opt-in even when the host has free RAM.
	if size <= 0 || size > 128<<20 || (size > 8<<20 && mode != "large") || mode == "off" || change.Saver() {
		return nil, nil
	}
	var status struct {
		Length, Load     uint32
		Total, Available uint64
		Other            [5]uint64
	}
	status.Length = uint32(unsafe.Sizeof(status))
	if ok, _, _ := memoryStatus.Call(uintptr(unsafe.Pointer(&status))); ok == 0 || status.Available < 512<<20+4*uint64(size) {
		return nil, nil
	}
	select {
	case snapshotBusy <- struct{}{}:
	default:
		return nil, nil
	}
	return make([]byte, int(size)), func() { <-snapshotBusy }
}
