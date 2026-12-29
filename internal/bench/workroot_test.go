package bench

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRejectCommaWorkRoot(t *testing.T) {
	parent := filepath.Join(t.TempDir(), "temp,unsafe")
	if err := os.Mkdir(parent, 0700); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"TMP", "TEMP", "TMPDIR"} {
		t.Setenv(key, parent)
	}
	cfg := DefaultConfig()
	cfg.LanternBinary = "unused"
	for _, root := range []string{"", filepath.Join(parent, "explicit")} {
		report, err := run(context.Background(), cfg, runOptions{workRoot: root})
		if report != nil || err == nil || !strings.Contains(err.Error(), "comma") {
			t.Fatalf("root %q: expected comma rejection, got %v", root, err)
		}
		entries, err := os.ReadDir(parent)
		if err != nil || len(entries) != 0 {
			t.Fatalf("temporary parent: entries %v, error %v", entries, err)
		}
	}
}
