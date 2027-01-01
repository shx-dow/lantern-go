package p2p

import (
	"testing"
)

func TestSnapshotBudget(t *testing.T) {
	t.Setenv("LANTERN_DOWNLOAD_SNAPSHOT", "off")
	if b, _ := reserveSnapshot(1); b != nil {
		t.Fatal("bypass ignored")
	}
	t.Setenv("LANTERN_DOWNLOAD_SNAPSHOT", "auto")
	for _, n := range []int64{0, -1, 8<<20 + 1, 128<<20 + 1} {
		if b, _ := reserveSnapshot(n); b != nil {
			t.Fatal("invalid snapshot size", n)
		}
	}
	buf, release := reserveSnapshot(1 << 20)
	if buf == nil {
		t.Skip("memory or power constrained")
	}
	if b, _ := reserveSnapshot(1); b != nil {
		t.Fatal("concurrent snapshot")
	}
	release()
	if b, done := reserveSnapshot(1); b == nil {
		t.Fatal("snapshot slot not returned")
	} else {
		done()
	}
}
