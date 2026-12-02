package p2p

// On Windows a peer-supplied name can resolve to a device, start an alternate
// data stream, or lose a trailing dot, so the write path refuses those names
// before anything is created. On Unix the same names are ordinary and must
// keep working, so these tests run only on Windows.

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestFSWriteRefusesWindowsDeviceNames(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("device names are only refused on Windows")
	}
	root := t.TempDir()
	requester, pi := fsPairWith(t, root, writePolicy(root, 0))

	for name, dest := range map[string]string{
		"device":       filepath.Join(root, "NUL"),
		"device ext":   filepath.Join(root, "sub", "CON.txt"),
		"stream":       filepath.Join(root, "report.txt:hidden"),
		"trailing dot": filepath.Join(root, "notes."),
	} {
		t.Run(name, func(t *testing.T) {
			content := []byte("must not land")
			out := pushWithDigest(t, requester, pi, dest, content, digestOf(content), true, false)
			if out.refused() == "" {
				t.Fatalf("a write to %q must be refused", dest)
			}
			if out.sentContent {
				t.Error("the refusal must come before the payload")
			}
			if !strings.Contains(out.refused(), "Windows") {
				t.Errorf("the refusal should name the platform rule, got: %v", out.refused())
			}
			if name == "device" {
				// Windows resolves "NUL" to the device, so a stat on it
				// succeeds whether or not a file was written. The refusal above
				// is the evidence; here, check that the root stayed empty.
				entries, err := os.ReadDir(root)
				if err != nil || len(entries) != 0 {
					t.Errorf("a refused write left %v in the root (err %v)", entries, err)
				}
			} else if _, err := os.Stat(dest); !os.IsNotExist(err) {
				t.Errorf("a refused write left something at %q: %v", dest, err)
			}
			assertNoDebris(t, root)
		})
	}
}
