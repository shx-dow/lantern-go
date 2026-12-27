//go:build linux

package bench

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

type platformSampler struct{}

func (platformSampler) Sample(pid int) (ResourceSample, error) {
	if pid <= 0 {
		return ResourceSample{}, fmt.Errorf("invalid pid %d", pid)
	}
	raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return ResourceSample{}, fmt.Errorf("read process %d stat: %w", pid, err)
	}
	text := string(raw)
	closeParen := strings.LastIndex(text, ")")
	if closeParen < 0 || closeParen+2 >= len(text) {
		return ResourceSample{}, fmt.Errorf("process %d stat is malformed", pid)
	}
	fields := strings.Fields(text[closeParen+2:])
	// fields[0] is state (field 3 in proc(5)); utime/stime are fields 14/15
	// and rss is field 24.
	if len(fields) <= 21 {
		return ResourceSample{}, fmt.Errorf("process %d stat has %d fields", pid, len(fields))
	}
	utime, err := strconv.ParseInt(fields[11], 10, 64)
	if err != nil {
		return ResourceSample{}, fmt.Errorf("process %d utime: %w", pid, err)
	}
	stime, err := strconv.ParseInt(fields[12], 10, 64)
	if err != nil {
		return ResourceSample{}, fmt.Errorf("process %d stime: %w", pid, err)
	}
	rssPages, err := strconv.ParseInt(fields[21], 10, 64)
	if err != nil {
		return ResourceSample{}, fmt.Errorf("process %d rss: %w", pid, err)
	}
	if rssPages < 0 {
		rssPages = 0
	}
	const clockTicksPerSecond = 100
	cpuTicks := utime + stime
	return ResourceSample{
		CPUTime:  time.Duration(cpuTicks) * time.Second / clockTicksPerSecond,
		RSSBytes: uint64(rssPages) * uint64(os.Getpagesize()),
	}, nil
}
