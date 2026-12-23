//go:build !windows && !linux

package bench

import (
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

type platformSampler struct{}

func (platformSampler) Sample(pid int) (ResourceSample, error) {
	if pid <= 0 {
		return ResourceSample{}, fmt.Errorf("invalid pid %d", pid)
	}
	out, err := exec.Command("ps", "-o", "time=", "-o", "rss=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return ResourceSample{}, fmt.Errorf("ps process %d: %w", pid, err)
	}
	fields := strings.Fields(string(out))
	if len(fields) < 2 {
		return ResourceSample{}, fmt.Errorf("ps process %d returned %q", pid, strings.TrimSpace(string(out)))
	}
	cpu, err := parsePSTime(fields[0])
	if err != nil {
		return ResourceSample{}, fmt.Errorf("process %d cpu time: %w", pid, err)
	}
	rssKiB, err := strconv.ParseUint(fields[1], 10, 64)
	if err != nil {
		return ResourceSample{}, fmt.Errorf("process %d rss: %w", pid, err)
	}
	return ResourceSample{CPUTime: cpu, RSSBytes: rssKiB * 1024}, nil
}

func parsePSTime(s string) (time.Duration, error) {
	days := 0
	if i := strings.IndexByte(s, '-'); i >= 0 {
		d, err := strconv.Atoi(s[:i])
		if err != nil {
			return 0, err
		}
		days = d
		s = s[i+1:]
	}
	parts := strings.Split(s, ":")
	if len(parts) < 2 || len(parts) > 3 {
		return 0, fmt.Errorf("unexpected time %q", s)
	}
	var h, m int
	var secPart string
	var err error
	if len(parts) == 3 {
		if h, err = strconv.Atoi(parts[0]); err != nil {
			return 0, err
		}
		if m, err = strconv.Atoi(parts[1]); err != nil {
			return 0, err
		}
		secPart = parts[2]
	} else {
		if m, err = strconv.Atoi(parts[0]); err != nil {
			return 0, err
		}
		secPart = parts[1]
	}
	secText, frac, hasFrac := strings.Cut(secPart, ".")
	sec, err := strconv.Atoi(secText)
	if err != nil {
		return 0, err
	}
	var nanos int
	if hasFrac {
		if frac == "" || len(frac) > 9 {
			return 0, fmt.Errorf("unexpected time %q", s)
		}
		digits := frac + strings.Repeat("0", 9-len(frac))
		if nanos, err = strconv.Atoi(digits); err != nil {
			return 0, err
		}
	}
	total := time.Duration(days)*24*time.Hour +
		time.Duration(h)*time.Hour +
		time.Duration(m)*time.Minute +
		time.Duration(sec)*time.Second +
		time.Duration(nanos)*time.Nanosecond
	return total, nil
}
