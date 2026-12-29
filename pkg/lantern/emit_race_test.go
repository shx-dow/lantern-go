package lantern

import (
	"sync"
	"testing"
)

// Closing a session while the transfer is still reporting must not send on a
// closed channel.
// Repetition increases the chance of overlapping emit and unsubscribe under -race.
func TestEmittingWhileASessionUnsubscribesIsSafe(t *testing.T) {
	l, err := New(Config{LoopbackOnly: true, DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })

	const rounds = 200
	for range rounds {
		_, unsubscribe := l.subscribe(1, nil)

		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			// The transfer reporting its own completion as it finishes.
			l.emit(nil, Event{TransferID: "t", Type: EventTransferDone})
		}()
		go func() {
			defer wg.Done()
			// What `defer session.Close()` does on the line after that.
			unsubscribe()
		}()
		wg.Wait()
	}
}
