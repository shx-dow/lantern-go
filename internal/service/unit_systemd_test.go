package service

import (
	"strings"
	"testing"
)

func TestSystemdUnitLiteralArguments(t *testing.T) {
	unit := systemdUnit(`/opt/$Bin 100%/lantern`, []string{
		`--config=/tmp/${HOME}/%h/a "b"\c`,
		`$USER`, `$$`, "",
	})
	want := `ExecStart="/opt/$Bin 100%%/lantern" daemon "--config=/tmp/$${HOME}/%%h/a \"b\"\\c" "$$USER" "$$$$" ""`
	if !strings.Contains(unit, want+"\n") {
		t.Fatalf("want %s, got:\n%s", want, unit)
	}
}

func TestSystemdQuoteEscapesControlCharacters(t *testing.T) {
	got := systemdQuote("tab\tline\r\nExecStart=another\x1b\x7f")
	want := `"tab\tline\r\nExecStart=another\x1b\x7f"`
	if got != want {
		t.Fatalf("systemdQuote = %q, want %q", got, want)
	}
}
