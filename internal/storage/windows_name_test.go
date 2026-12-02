package storage

import (
	"strings"
	"testing"
)

// Windows resolves some names to devices or strips characters, so a pushed
// name it accepts can land somewhere other than the sender asked. These are
// the names a push must refuse on that platform.
func TestCheckWindowsNameRefuses(t *testing.T) {
	refused := []string{
		"NUL",
		"nul",
		"NUL.txt",
		"sub/CON",
		"sub\\aux",
		"COM1",
		"com9.log",
		"LPT1",
		"COM\u00b9",
		"CONIN$",
		"CONOUT$",
		"file:stream",
		"report.txt:hidden",
		"a.",
		"a ",
		"sub/a..",
		"a<b",
		"a|b",
		"a?b",
		"a*b",
		`a"b`,
		"a\x01b",
	}
	for _, name := range refused {
		t.Run(name, func(t *testing.T) {
			err := CheckWindowsName(name)
			if err == nil {
				t.Fatalf("CheckWindowsName(%q) accepted a name Windows would not store as written", name)
			}
		})
	}
}

// Names Windows stores as written must keep working, including the volume
// component of an absolute path and names that merely start with a device
// name.
func TestCheckWindowsNameAllows(t *testing.T) {
	allowed := []string{
		"notes.txt",
		"a/b.txt",
		"sub/deep/d.txt",
		"COM10",
		"CONSOLE",
		"auxiliary.txt",
		"nulify.log",
		"a.b.c",
		".hidden",
		"a-b_c.txt",
		`C:\Users\shx\Share\report.txt`,
		"C:",
	}
	for _, name := range allowed {
		t.Run(name, func(t *testing.T) {
			if err := CheckWindowsName(name); err != nil {
				t.Fatalf("CheckWindowsName(%q) refused an ordinary name: %v", name, err)
			}
		})
	}
}

// The refusal names the reason, so a sender can tell a device name from a
// stream name from a stripped dot rather than reading one generic refusal.
func TestCheckWindowsNameSaysWhy(t *testing.T) {
	cases := map[string]string{
		"NUL":    "device name",
		"a:b":    "reserves",
		"a.":     "dot or space",
		"a\x01b": "control character",
	}
	for name, want := range cases {
		err := CheckWindowsName(name)
		if err == nil {
			t.Fatalf("CheckWindowsName(%q) accepted the name", name)
		}
		if !strings.Contains(err.Error(), want) {
			t.Errorf("CheckWindowsName(%q) = %q, want it to mention %q", name, err, want)
		}
	}
}
