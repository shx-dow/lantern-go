package daemon

import (
	"path/filepath"
	"testing"
)

// A fetch without an explicit destination must not land in whatever working
// directory a service happened to start in.
func TestDefaultDownloadDirIsPerUser(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	h := NewHandler(New(nil), "self", nil, true, 0, "")
	want := filepath.Join(home, "Downloads")
	if got := h.defaultDownloadDir(); got != want {
		t.Errorf("defaultDownloadDir() = %q, want %q", got, want)
	}
}
