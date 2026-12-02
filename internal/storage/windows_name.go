package storage

import (
	"fmt"
	"strings"
)

// windowsDeviceNames are the DOS device names Windows resolves in any
// directory, with or without an extension. "NUL", "NUL.txt" and "nul " all
// reach the device rather than creating a file, so a write to one either
// discards the content or targets a device. The superscript forms are in the
// set because Windows treats them as the same names.
var windowsDeviceNames = map[string]bool{
	"CON": true, "PRN": true, "AUX": true, "NUL": true,
	"COM1": true, "COM2": true, "COM3": true, "COM4": true, "COM5": true,
	"COM6": true, "COM7": true, "COM8": true, "COM9": true,
	"LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true, "LPT5": true,
	"LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true,
	"COM\u00b9": true, "COM\u00b2": true, "COM\u00b3": true, "LPT\u00b9": true,
	"CONIN$": true, "CONOUT$": true,
}

// CheckWindowsName refuses a peer-supplied path whose components Windows would
// not store as written. Callers run it only on Windows: on Unix these names are
// ordinary, and refusing them there would reject a push that works.
//
// A name Windows accepts can still be wrong in three ways. A reserved device
// name reaches the device instead of creating a file. A ':' starts an
// alternate data stream, so "report.txt:hidden" writes beside the file the
// sender named. A trailing dot or space is stripped, so "a." and "a" are the
// same file and a push can overwrite one while believing it created another.
// The remaining characters are ones Windows rejects outright; refusing them
// here names the problem instead of failing at creation.
//
// The first component may be a volume such as "C:", which is skipped: an
// absolute destination has to carry one.
func CheckWindowsName(name string) error {
	parts := strings.FieldsFunc(name, func(r rune) bool { return r == '/' || r == '\\' })
	for i, part := range parts {
		if part == "." || part == ".." {
			continue
		}
		if i == 0 && len(part) == 2 && part[1] == ':' {
			continue
		}
		if strings.TrimRight(part, " .") != part {
			return fmt.Errorf("name %q has a component ending in a dot or space, which Windows strips", name)
		}
		if strings.ContainsAny(part, `<>:"|?*`) {
			return fmt.Errorf("name %q contains a character Windows reserves", name)
		}
		for _, r := range part {
			if r < 0x20 {
				return fmt.Errorf("name %q contains a control character", name)
			}
		}
		base := part
		if j := strings.IndexByte(base, '.'); j >= 0 {
			base = base[:j]
		}
		if windowsDeviceNames[strings.ToUpper(base)] {
			return fmt.Errorf("name %q is a Windows device name", name)
		}
	}
	return nil
}
