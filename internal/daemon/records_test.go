package daemon

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/shx-dow/lantern-go/pkg/lantern"
)

// Finished transfers used to stay in the records map forever while history was
// capped at 50. The map is what /v1/transfers serializes and the browser polls,
// so both memory and response size grew with uptime.
func TestTerminalRecordsArePruned(t *testing.T) {
	d := New(nil)
	base := time.Now().Add(-time.Hour)

	for i := 0; i < maxTerminalRecords+40; i++ {
		rec := Record{
			ID:        fmt.Sprintf("rec-%d", i),
			Kind:      KindShare,
			State:     StateDone,
			UpdatedAt: base.Add(time.Duration(i) * time.Second),
		}
		d.mu.Lock()
		d.records[rec.ID] = &rec
		d.pushHistoryLocked(rec.snapshot())
		d.mu.Unlock()
	}

	d.mu.Lock()
	got := len(d.records)
	d.mu.Unlock()
	if got > maxTerminalRecords {
		t.Fatalf("records map holds %d terminal transfers, want at most %d", got, maxTerminalRecords)
	}

	// The newest records are the ones worth keeping.
	d.mu.Lock()
	_, newest := d.records[fmt.Sprintf("rec-%d", maxTerminalRecords+39)]
	_, oldest := d.records["rec-0"]
	d.mu.Unlock()
	if !newest {
		t.Error("the newest terminal record was pruned")
	}
	if oldest {
		t.Error("the oldest terminal record was kept")
	}
}

// A browser upload exists to feed one share. When that share ends, the copy
// must not stay behind.
func TestUploadIsRemovedWhenTheShareEnds(t *testing.T) {
	path := filepath.Join(t.TempDir(), "upload.bin")
	if err := os.WriteFile(path, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}

	calls := 0
	d := New(nil)
	d.mu.Lock()
	d.records["share-1"] = &Record{
		ID: "share-1", Kind: KindShare, State: StateRunning,
		cleanup: func() { calls++; _ = os.Remove(path) },
	}
	d.mu.Unlock()

	events := make(chan lantern.Event, 1)
	events <- lantern.Event{TransferID: "share-1", Type: lantern.EventTransferDone}
	close(events)
	d.watch(events, d.records["share-1"])

	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("the upload still exists after the share finished: %v", err)
	}
	if calls != 1 {
		t.Errorf("cleanup ran %d times, want exactly once", calls)
	}
}

// The same applies when a share is revoked: the session closes without a
// terminal event of its own.
func TestUploadIsRemovedWhenTheShareIsRevoked(t *testing.T) {
	path := filepath.Join(t.TempDir(), "upload.bin")
	if err := os.WriteFile(path, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}

	calls := 0
	d := New(nil)
	d.mu.Lock()
	d.records["share-1"] = &Record{
		ID: "share-1", Kind: KindShare, State: StateCanceled,
		cleanup: func() { calls++; _ = os.Remove(path) },
	}
	d.mu.Unlock()

	events := make(chan lantern.Event)
	close(events)
	d.watch(events, d.records["share-1"])

	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("the upload still exists after the share was revoked: %v", err)
	}
	if calls != 1 {
		t.Errorf("cleanup ran %d times, want exactly once", calls)
	}
}

// A share can finish before the handler registers the upload for cleanup.
// Registering after a terminal state must release the upload immediately.
func TestRemoveWhenDoneAfterTerminalReleasesNow(t *testing.T) {
	path := filepath.Join(t.TempDir(), "upload.bin")
	if err := os.WriteFile(path, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}

	calls := 0
	cleanup := func() { calls++; _ = os.Remove(path) }
	d := New(nil)
	d.mu.Lock()
	d.records["share-1"] = &Record{ID: "share-1", Kind: KindShare, State: StateDone}
	d.mu.Unlock()

	d.RemoveWhenDone("share-1", cleanup)

	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("the upload survived registration after a terminal transfer: %v", err)
	}
	if calls != 1 {
		t.Errorf("cleanup ran %d times, want exactly once", calls)
	}
}

// Cleanup is claimed once. A transfer that both reaches a terminal event and is
// revoked must not release the same upload twice, which could otherwise remove
// a replacement that reused the path.
func TestCleanupRunsAtMostOnce(t *testing.T) {
	calls := 0
	d := New(nil)
	d.mu.Lock()
	d.records["share-1"] = &Record{
		ID: "share-1", Kind: KindShare, State: StateDone,
		cleanup: func() { calls++ },
	}
	d.mu.Unlock()

	d.RemoveWhenDone("share-1", func() { calls++ })

	events := make(chan lantern.Event)
	close(events)
	d.watch(events, d.records["share-1"])

	if calls != 1 {
		t.Errorf("cleanup ran %d times, want exactly once", calls)
	}
}

// A record that was pruned before registration is already terminal, so the
// upload has no share left and is released immediately.
func TestRemoveWhenDoneWithPrunedRecordReleases(t *testing.T) {
	calls := 0
	d := New(nil)

	d.RemoveWhenDone("gone", func() { calls++ })

	if calls != 1 {
		t.Errorf("cleanup ran %d times for a pruned record, want exactly once", calls)
	}
}
