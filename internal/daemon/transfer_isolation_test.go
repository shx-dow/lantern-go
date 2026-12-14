package daemon

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/shx-dow/lantern-go/internal/lanterntest"
	"github.com/shx-dow/lantern-go/pkg/lantern"
)

// waitFor polls cond until it is true or the timeout elapses.
func waitFor(t *testing.T, timeout time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func recordState(d *Daemon, id string) State {
	rec, ok := d.Get(id)
	if !ok {
		return ""
	}
	return rec.State
}

func historyHas(d *Daemon, id string, state State) bool {
	for _, rec := range d.History() {
		if rec.ID == id && rec.State == state {
			return true
		}
	}
	return false
}

// Completions used to reach every session, so fetching one share marked the
// other shares done and copied the first transfer's file name into them.
func TestSeparateSharesKeepTheirOwnRecords(t *testing.T) {
	root := t.TempDir()
	p := lanterntest.NewPair(t, root)
	d := New(p.Sender.Lantern)
	share := func(name string) *Record {
		t.Helper()
		path := filepath.Join(root, name)
		if err := os.WriteFile(path, []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
		rec, err := d.Share(path, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(rec.session.Close)
		return rec
	}
	first, second := share("first.txt"), share("second.txt")
	p.BridgeDiscovery(t, first.ID)

	received, _, err := p.Receiver.Lantern.ReceiveSession(lanterntest.Ctx(t), first.ID, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer received.Close()
	select {
	case <-received.Done():
	case <-time.After(lanterntest.DialTimeout):
		t.Fatal("receive timed out")
	}

	waitFor(t, 5*time.Second, "the first share to finish", func() bool {
		return recordState(d, first.ID) == StateDone
	})

	live, ok := d.Get(second.ID)
	if !ok {
		t.Fatal("the second share disappeared")
	}
	if live.State != StateRunning {
		t.Errorf("an unrelated completion changed the second share to %s", live.State)
	}
	if live.FileName != "second.txt" {
		t.Errorf("the second share is named %q, want second.txt", live.FileName)
	}
	if got := second.session.State(); got != lantern.TransferRunning {
		t.Errorf("the second session is %v, want running", got)
	}
	if historyHas(d, second.ID, StateDone) {
		t.Error("the second share was recorded as done in history")
	}
}

// A fetch must exist as a cancellable record before discovery finishes.
func TestFetchIsRegisteredBeforeDiscovery(t *testing.T) {
	p := lanterntest.NewPair(t)
	d := New(p.Receiver.Lantern)

	rec, err := d.Fetch("0123456789abcdef0123456789abcdef", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if rec.State != StateRunning {
		t.Fatalf("a new fetch is %s, want running", rec.State)
	}
	if !d.Cancel(rec.ID) {
		t.Fatal("a fetch that is still discovering could not be canceled")
	}
	if got := recordState(d, rec.ID); got != StateCanceled {
		t.Fatalf("a canceled fetch is %s, want canceled", got)
	}
	waitFor(t, 5*time.Second, "the cancellation to reach history", func() bool {
		return historyHas(d, rec.ID, StateCanceled)
	})
}

// Two live operations may not share one record key.
func TestDuplicateFetchIsRejected(t *testing.T) {
	p := lanterntest.NewPair(t)
	d := New(p.Receiver.Lantern)

	first, err := d.Fetch("0123456789abcdef0123456789abcdef", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	second, err := d.Fetch("0123456789abcdef0123456789abcdef", t.TempDir())
	if err == nil {
		d.Cancel(second.ID)
		t.Fatal("a second fetch with the same code was accepted")
	}
	if got := recordState(d, first.ID); got != StateRunning {
		t.Fatalf("the rejected duplicate left the first fetch %s, want running", got)
	}
	if !d.Cancel(first.ID) {
		t.Fatal("the first fetch could not be canceled")
	}
}

// Two shares fetched at the same time must each produce their own file; the
// shared read-path counter used to be incremented without synchronization.
func TestConcurrentFetchesKeepTheirOwnFiles(t *testing.T) {
	root := t.TempDir()
	p := lanterntest.NewPair(t, root)
	sender := New(p.Sender.Lantern)
	receiver := New(p.Receiver.Lantern)

	share := func(name string) *Record {
		t.Helper()
		path := filepath.Join(root, name)
		if err := os.WriteFile(path, []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
		rec, err := sender.Share(path, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(rec.session.Close)
		p.BridgeDiscovery(t, rec.ID)
		return rec
	}
	first, second := share("first.txt"), share("second.txt")

	outFirst, outSecond := t.TempDir(), t.TempDir()
	recFirst, err := receiver.Fetch(first.ID, outFirst)
	if err != nil {
		t.Fatal(err)
	}
	recSecond, err := receiver.Fetch(second.ID, outSecond)
	if err != nil {
		t.Fatal(err)
	}

	waitFor(t, lanterntest.DialTimeout, "both fetches to finish", func() bool {
		return recordState(receiver, recFirst.ID) == StateDone &&
			recordState(receiver, recSecond.ID) == StateDone
	})

	for _, tc := range []struct {
		dir  string
		name string
	}{
		{outFirst, "first.txt"},
		{outSecond, "second.txt"},
	} {
		got, err := os.ReadFile(filepath.Join(tc.dir, tc.name))
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != tc.name {
			t.Errorf("%s contains %q", tc.name, got)
		}
	}
}
