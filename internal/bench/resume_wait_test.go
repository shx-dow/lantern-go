package bench

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/shx-dow/lantern-go/internal/storage"
)

func TestWaitForResumeCheckpointRetriesSharingViolation(t *testing.T) {
	sharingErr := fmt.Errorf("read resume state: %w", &os.PathError{
		Op:   "open",
		Path: "resume.json",
		Err:  &os.SyscallError{Syscall: "open", Err: syscall.Errno(32)},
	})
	calls := 0
	load := func(string, string) (storage.ResumeState, bool, error) {
		calls++
		if calls < 3 {
			return storage.ResumeState{}, false, sharingErr
		}
		return storage.ResumeState{Code: "code", Offset: 42}, true, nil
	}
	state, _, attempts, err := waitForResumeCheckpointWith(context.Background(), "out", "code", time.Millisecond, load)
	if err != nil {
		t.Fatalf("waitForResumeCheckpointWith: %v", err)
	}
	if state.Offset != 42 || attempts != 3 || calls != 3 {
		t.Fatalf("state offset=%d attempts=%d calls=%d, want offset=42 attempts=3 calls=3", state.Offset, attempts, calls)
	}
}

func TestWaitForResumeCheckpointPreservesOtherFailures(t *testing.T) {
	wantErr := errors.New("permission denied")
	load := func(string, string) (storage.ResumeState, bool, error) {
		return storage.ResumeState{}, false, wantErr
	}
	_, _, attempts, err := waitForResumeCheckpointWith(context.Background(), "out", "code", time.Millisecond, load)
	if err == nil {
		t.Fatal("waitForResumeCheckpointWith succeeded, want failure")
	}
	var se *scenarioError
	if !errors.As(err, &se) || se.Stage != "resume" || se.Kind != FailError {
		t.Fatalf("error = %#v, want resume %s scenarioError", err, FailError)
	}
	if !strings.Contains(err.Error(), wantErr.Error()) {
		t.Fatalf("error = %q, want it to include %q", err.Error(), wantErr.Error())
	}
	if attempts != 1 {
		t.Fatalf("attempts = %d, want 1", attempts)
	}
}

func TestWaitForResumeCheckpointHonorsContextOnSharingViolation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	load := func(string, string) (storage.ResumeState, bool, error) {
		return storage.ResumeState{}, false, &os.PathError{Op: "open", Err: syscall.Errno(32)}
	}
	_, _, _, err := waitForResumeCheckpointWith(ctx, "out", "code", time.Hour, load)
	var se *scenarioError
	if !errors.As(err, &se) || se.Stage != "resume" || se.Kind != FailError {
		t.Fatalf("error = %#v, want resume %s scenarioError", err, FailError)
	}
	if !strings.Contains(err.Error(), context.Canceled.Error()) {
		t.Fatalf("error = %q, want context cancellation", err.Error())
	}
}
