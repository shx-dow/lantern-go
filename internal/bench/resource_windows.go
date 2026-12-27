//go:build windows

package bench

import (
	"errors"
	"fmt"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

type processMemoryCounters struct {
	CB                      uint32
	PageFaultCount          uint32
	PeakWorkingSetSize      uintptr
	WorkingSetSize          uintptr
	QuotaPeakPagedPoolUsage uintptr
	QuotaPagedPoolUsage     uintptr
	QuotaPeakNonPagedPool   uintptr
	QuotaNonPagedPoolUsage  uintptr
	PagefileUsage           uintptr
	PeakPagefileUsage       uintptr
}

var procGetProcessMemoryInfo = windows.NewLazySystemDLL("psapi.dll").NewProc("GetProcessMemoryInfo")

type platformSampler struct{}

func (platformSampler) Sample(pid int) (ResourceSample, error) {
	if pid <= 0 {
		return ResourceSample{}, fmt.Errorf("invalid pid %d", pid)
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return ResourceSample{}, fmt.Errorf("open process %d: %w", pid, err)
	}
	defer windows.CloseHandle(h)

	var creation, exit, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(h, &creation, &exit, &kernel, &user); err != nil {
		return ResourceSample{}, fmt.Errorf("process %d times: %w", pid, err)
	}
	var counters processMemoryCounters
	counters.CB = uint32(unsafe.Sizeof(counters))
	r1, _, callErr := procGetProcessMemoryInfo.Call(
		uintptr(h),
		uintptr(unsafe.Pointer(&counters)),
		uintptr(counters.CB),
	)
	if r1 == 0 {
		if callErr != nil && !errors.Is(callErr, syscall.Errno(0)) {
			return ResourceSample{}, fmt.Errorf("process %d memory: %w", pid, callErr)
		}
		return ResourceSample{}, fmt.Errorf("process %d memory: GetProcessMemoryInfo failed", pid)
	}
	return ResourceSample{
		CPUTime:  filetimeDuration(kernel) + filetimeDuration(user),
		RSSBytes: uint64(counters.WorkingSetSize),
	}, nil
}

// kernel/user times returned by GetProcessTimes are elapsed 100ns ticks since
// 1601, not epoch timestamps, so Filetime.Nanoseconds (which subtracts the
// Unix epoch) would report a huge negative duration. Combine the raw ticks.
func filetimeDuration(ft windows.Filetime) time.Duration {
	ticks := int64(ft.HighDateTime)<<32 | int64(ft.LowDateTime)
	return time.Duration(ticks) * (100 * time.Nanosecond)
}
