package p2p

import (
	"context"
	"crypto/sha256"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/shx-dow/lantern-go/internal/storage"
)

const crashExit = 77

// Run both loopback peers in a disposable process. Exiting bypasses deferred
// cleanup. A different exit code (including a panic or timeout) fails the test.
func interruptProcess(t *testing.T, root, stateDir, phase string) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "-test.run=^TestTransferCrashHelper$")
	tmp := t.TempDir()
	env := append(os.Environ(), "TMP="+tmp, "TEMP="+tmp, "TMPDIR="+tmp,
		"LANTERN_TEST_CRASH_PHASE="+phase, "LANTERN_TEST_CRASH_ROOT="+root)
	if stateDir != "" {
		env = append(env, "LANTERN_TEST_CRASH_STATE="+stateDir)
	}
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != crashExit {
		t.Fatalf("%s: expected controlled exit, got %v: %s", phase, err, out)
	}
}

func TestTransferCrashHelper(t *testing.T) {
	phase := os.Getenv("LANTERN_TEST_CRASH_PHASE")
	if phase == "" {
		return
	}
	root := os.Getenv("LANTERN_TEST_CRASH_ROOT")
	switch phase {
	case "restore":
		journal, err := OpenRecoveryJournal(os.Getenv("LANTERN_TEST_CRASH_STATE"))
		if err != nil {
			t.Fatal(err)
		}
		recoveryCheckpoint = func(step string) {
			if step == "restored" {
				os.Exit(crashExit)
			}
		}
		_, err = journal.Recover([]string{root})
		t.Fatalf("missed restore checkpoint: %v", err)
	case "file", "tree", "full", "file-placed", "tree-placed":
		policy := writePolicy(root, 0)
		stateDir := os.Getenv("LANTERN_TEST_CRASH_STATE")
		if stateDir == "" {
			t.Fatal("missing LANTERN_TEST_CRASH_STATE for crash helper")
		}
		journal, err := OpenRecoveryJournal(stateDir)
		if err != nil {
			t.Fatal(err)
		}
		policy.Journal = journal
		switch phase {
		case "file":
			policy.Publish = func(func() error) error { os.Exit(crashExit); return nil }
		case "file-placed", "tree-placed":
			policy.Publish = func(place func() error) error {
				if err := place(); err != nil {
					return err
				}
				os.Exit(crashExit)
				return nil
			}
		default:
			publishExpandedTree = func(string, string) error {
				if phase == "tree" {
					os.Exit(crashExit)
				}
				return syscall.ENOSPC
			}
		}
		client, pi := fsPairWith(t, root, policy)
		dest := filepath.Join(root, "target")
		if strings.HasPrefix(phase, "file") {
			_, _, err := client.WriteFS(fsCtx(t), pi, dest, []byte("incoming"), true)
			t.Fatalf("missed file checkpoint: %v", err)
		}
		_, _, err = pushDirOver(t, client, pi, dest, true)
		if phase != "full" || err == nil || !strings.Contains(err.Error(), "place expanded tree") {
			t.Fatalf("unexpected directory result: %v", err)
		}
		// A handled placement failure must restore the tree before replying.
		checkRecoveredFile(t, filepath.Join(dest, "old.txt"), "original")
		os.Exit(crashExit)
	case "share", "ranges":
		downloadFixture(t, root, phase, true)
	default:
		t.Fatalf("unknown phase %q", phase)
	}
}

func checkRecoveredFile(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil || sha256.Sum256(got) != sha256.Sum256([]byte(want)) {
		t.Fatalf("missing or incorrect content at %s: %v", path, err)
	}
}

func policyWithJournal(root string, journal *RecoveryJournal) *WritePolicy {
	pol := writePolicy(root, 0)
	pol.Journal = journal
	return pol
}

func readRecoveryEntries(t *testing.T, journal *RecoveryJournal) []recoveryEntry {
	t.Helper()
	journal.mu.Lock()
	defer journal.mu.Unlock()
	state, err := journal.loadLocked()
	if err != nil {
		t.Fatal(err)
	}
	return append([]recoveryEntry(nil), state.Entries...)
}

func assertRecoveryEntriesEmpty(t *testing.T, journal *RecoveryJournal) {
	t.Helper()
	if entries := readRecoveryEntries(t, journal); len(entries) != 0 {
		t.Fatalf("recovery journal still has %d unfinished entries: %+v", len(entries), entries)
	}
}

func assertNoReplacementDebris(t *testing.T, dir string) {
	t.Helper()
	for _, pattern := range []string{replacementBackupPrefix + "*", replacementStagePrefix + "*"} {
		matches, err := filepath.Glob(filepath.Join(dir, pattern))
		if err != nil {
			t.Fatal(err)
		}
		if len(matches) != 0 {
			t.Fatalf("directory replacement left debris: %v", matches)
		}
	}
}

func assertRecoveryNoWork(t *testing.T, journal *RecoveryJournal, root string) {
	t.Helper()
	report, err := journal.Recover([]string{root})
	if err != nil {
		t.Fatalf("repeat recovery failed: %v", err)
	}
	if len(report.Actions) != 0 {
		t.Fatalf("repeat recovery had unexpected actions: %s", report.String())
	}
	assertRecoveryEntriesEmpty(t, journal)
	assertNoReplacementDebris(t, root)
}

func TestInterruptedPushRecovery(t *testing.T) {
	for _, phase := range []string{"file", "tree", "full", "file-placed", "tree-placed"} {
		t.Run(phase, func(t *testing.T) {
			root := t.TempDir()
			stateDir := t.TempDir()
			dest := filepath.Join(root, "target")
			if strings.HasPrefix(phase, "file") {
				writeFile(t, dest, "original")
			} else {
				if err := os.Mkdir(dest, 0700); err != nil {
					t.Fatal(err)
				}
				writeFile(t, filepath.Join(dest, "old.txt"), "original")
			}
			interruptProcess(t, root, stateDir, phase)
			journal, err := OpenRecoveryJournal(stateDir)
			if err != nil {
				t.Fatal(err)
			}
			switch phase {
			case "file-placed":
				checkRecoveredFile(t, dest, "incoming")
				assertRecoveryNoWork(t, journal, root)
				return
			case "tree-placed":
				checkRecoveredFile(t, filepath.Join(dest, "top.txt"), "top")
				checkRecoveredFile(t, filepath.Join(dest, "sub", "nested.txt"), "nested")
				checkRecoveredFile(t, filepath.Join(dest, "sub", "deep", "d.txt"), "deep")
				if _, err := os.Stat(filepath.Join(dest, "old.txt")); !os.IsNotExist(err) {
					t.Fatalf("old file visible in published tree: %v", err)
				}
				assertRecoveryNoWork(t, journal, root)
				return
			}
			if phase == "file" {
				checkRecoveredFile(t, dest, "original")
				assertRecoveryNoWork(t, journal, root)
				client, pi := fsPairWith(t, root, policyWithJournal(root, journal))
				if _, _, err := client.WriteFS(fsCtx(t), pi, dest, []byte("retry"), true); err != nil {
					t.Fatal(err)
				}
				checkRecoveredFile(t, dest, "retry")
				assertRecoveryEntriesEmpty(t, journal)
				return
			}

			report, err := journal.Recover([]string{root})
			if phase == "tree" {
				if err != nil {
					t.Fatalf("automatic recovery failed: %v", err)
				}
				// The receiver resolves the parent before journaling. On macOS
				// the test's temporary root often starts with /var -> /private/var.
				parent, err := filepath.EvalSymlinks(root)
				if err != nil {
					t.Fatal(err)
				}
				want := filepath.Join(parent, filepath.Base(dest))
				if len(report.Actions) != 1 || report.Actions[0].Action != RecoveryRestoredOriginal ||
					report.Actions[0].Destination != want {
					t.Fatalf("automatic recovery report = %+v, want one restored original for %s", report, want)
				}
			} else if err != nil || len(report.Actions) != 0 {
				t.Fatalf("handled placement failure should leave no recovery work: report=%+v err=%v", report, err)
			}
			checkRecoveredFile(t, filepath.Join(dest, "old.txt"), "original")
			assertRecoveryNoWork(t, journal, root)

			client, pi := fsPairWith(t, root, policyWithJournal(root, journal))
			if _, _, err := pushDirOver(t, client, pi, dest, true); err != nil {
				t.Fatal(err)
			}
			checkRecoveredFile(t, filepath.Join(dest, "sub", "deep", "d.txt"), "deep")
			if _, err := os.Stat(filepath.Join(dest, "old.txt")); !os.IsNotExist(err) {
				t.Fatalf("old tree survived replacement: %v", err)
			}
			assertRecoveryNoWork(t, journal, root)
		})
	}
}

// The write path itself reconciles an interrupted replacement before it agrees
// to accept new content, so a node that did not run the daemon startup path
// still recovers without manual repair.
func TestDirectoryRecoveryRunsBeforeWrite(t *testing.T) {
	root := t.TempDir()
	stateDir := t.TempDir()
	dest := filepath.Join(root, "target")
	if err := os.Mkdir(dest, 0700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dest, "old.txt"), "original")
	interruptProcess(t, root, stateDir, "tree")

	journal, err := OpenRecoveryJournal(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	client, pi := fsPairWith(t, root, policyWithJournal(root, journal))
	other := filepath.Join(root, "after.txt")
	if _, _, err := client.WriteFS(fsCtx(t), pi, other, []byte("after"), false); err != nil {
		t.Fatalf("write after interruption failed instead of recovering first: %v", err)
	}
	checkRecoveredFile(t, filepath.Join(dest, "old.txt"), "original")
	checkRecoveredFile(t, other, "after")
	assertRecoveryNoWork(t, journal, root)
}

// An unresolved replacement must refuse new writes and preserve every
// candidate path instead of choosing one or deleting the other.
func TestUnresolvedRecoveryBlocksWrites(t *testing.T) {
	root := t.TempDir()
	stateDir := t.TempDir()
	dest := filepath.Join(root, "target")
	if err := os.Mkdir(dest, 0700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dest, "old.txt"), "original")
	interruptProcess(t, root, stateDir, "tree")

	foreign := filepath.Join(dest, "foreign.txt")
	if err := os.MkdirAll(dest, 0700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, foreign, "unrelated")
	journal, err := OpenRecoveryJournal(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	entries := readRecoveryEntries(t, journal)
	if len(entries) != 1 {
		t.Fatalf("expected one interrupted record, got %d", len(entries))
	}
	backup := entries[0].Backup
	stage := entries[0].Stage

	client, pi := fsPairWith(t, root, policyWithJournal(root, journal))
	blocked := filepath.Join(root, "must-not-exist.txt")
	_, _, err = client.WriteFS(fsCtx(t), pi, blocked, []byte("blocked"), false)
	if err == nil || !strings.Contains(err.Error(), RecoveryUnresolved) {
		t.Fatalf("expected unresolved recovery refusal, got %v", err)
	}
	if _, statErr := os.Stat(blocked); !os.IsNotExist(statErr) {
		t.Fatalf("unresolved recovery must refuse the new write: %v", statErr)
	}
	checkRecoveredFile(t, foreign, "unrelated")
	checkRecoveredFile(t, filepath.Join(backup, "old.txt"), "original")
	checkRecoveredFile(t, filepath.Join(stage, "top.txt"), "top")
	if got := len(readRecoveryEntries(t, journal)); got != 1 {
		t.Fatalf("unresolved record was dropped; have %d entries", got)
	}
	report, err := journal.Recover([]string{root})
	if err == nil || len(report.Actions) != 1 || report.Actions[0].Action != RecoveryUnresolved {
		t.Fatalf("repeat recovery should stay unresolved: report=%+v err=%v", report, err)
	}
	if len(report.Actions[0].Preserved) != 3 {
		t.Fatalf("unresolved action should name all three preserved paths: %+v", report.Actions[0])
	}
	if got := len(readRecoveryEntries(t, journal)); got != 1 {
		t.Fatalf("unresolved record must remain after repeat recovery; have %d entries", got)
	}
}

func recordRecoveryFixture(t *testing.T, journal *RecoveryJournal) (root string, entry recoveryEntry) {
	t.Helper()
	root = t.TempDir()
	dest := filepath.Join(root, "target")
	if err := os.Mkdir(dest, 0700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dest, "old.txt"), "original")

	stage := filepath.Join(root, replacementStagePrefix+"fixture")
	if err := os.MkdirAll(filepath.Join(stage, "sub"), 0700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(stage, "top.txt"), "new")
	writeFile(t, filepath.Join(stage, "sub", "nested.txt"), "nested")

	original, err := identifyTree(dest)
	if err != nil {
		t.Fatal(err)
	}
	staged, err := identifyTree(stage)
	if err != nil {
		t.Fatal(err)
	}
	backup := filepath.Join(root, replacementBackupPrefix+"fixture")
	entry = recoveryEntry{
		Dest:     dest,
		Backup:   backup,
		Stage:    stage,
		Roots:    []string{root},
		Original: original,
		Staged:   staged,
	}
	id, err := journal.record(entry)
	if err != nil {
		t.Fatal(err)
	}
	entry.ID = id
	return root, entry
}

func TestReplacementSyncFailure(t *testing.T) {
	for _, phase := range []string{"journal", "state", "backup", "replacement", "cleanup"} {
		t.Run(phase, func(t *testing.T) {
			root, state := t.TempDir(), t.TempDir()
			dest := filepath.Join(root, "target")
			if err := os.Mkdir(dest, 0700); err != nil {
				t.Fatal(err)
			}
			writeFile(t, filepath.Join(dest, "old.txt"), "original")
			j, err := OpenRecoveryJournal(state)
			if err != nil {
				t.Fatal(err)
			}
			// Fail one barrier. A subsequent rollback may sync successfully.
			parentSyncs := 0
			failed := false
			j.syncDir = func(path string) error {
				step := "journal"
				switch filepath.Base(path) {
				case filepath.Base(state):
					step = "state"
				case filepath.Base(root):
					parentSyncs++
					step = map[int]string{1: "backup", 2: "replacement", 3: "cleanup"}[parentSyncs]
				}
				if !failed && step == phase {
					failed = true
					return errors.New("injected sync error")
				}
				return storage.SyncDirectory(path)
			}
			client, pi := fsPairWith(t, root, policyWithJournal(root, j))
			_, _, err = pushDirOver(t, client, pi, dest, true)
			if err == nil || !strings.Contains(err.Error(), "injected sync error") {
				t.Fatalf("expected sync failure at %s: %v", phase, err)
			}
			reopened, err := OpenRecoveryJournal(state)
			if err != nil {
				t.Fatal(err)
			}
			check := func() {
				if phase == "replacement" || phase == "cleanup" {
					checkRecoveredFile(t, filepath.Join(dest, "sub", "deep", "d.txt"), "deep")
				} else {
					checkRecoveredFile(t, filepath.Join(dest, "old.txt"), "original")
				}
			}
			check()
			if phase == "replacement" || phase == "cleanup" {
				entries := readRecoveryEntries(t, reopened)
				if len(entries) != 1 {
					t.Fatal("lost recovery record before durable completion")
				}
				if phase == "replacement" {
					checkRecoveredFile(t, filepath.Join(entries[0].Backup, "old.txt"), "original")
				}
			}
			if _, err := reopened.Recover([]string{root}); err != nil {
				t.Fatal(err)
			}
			check()
			assertRecoveryNoWork(t, reopened, root)
		})
	}
}

func TestRestoreSyncFailureRetainsJournal(t *testing.T) {
	j, err := OpenRecoveryJournal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root, entry := recordRecoveryFixture(t, j)
	if err := storage.PublishDirIfAbsent(entry.Dest, entry.Backup); err != nil {
		t.Fatal(err)
	}
	j.syncDir = func(string) error { return syscall.EIO }
	if _, err := j.Recover([]string{root}); err == nil {
		t.Fatal("recovery succeeded despite a failed flush")
	}
	if len(readRecoveryEntries(t, j)) != 1 {
		t.Fatal("lost record on failed restore sync")
	}
	checkRecoveredFile(t, filepath.Join(entry.Dest, "old.txt"), "original")
	j.syncDir = storage.SyncDirectory
	if _, err := j.Recover([]string{root}); err != nil {
		t.Fatal(err)
	}
	assertRecoveryNoWork(t, j, root)
}

func TestRecoveryRetainsRecordOnBackupCleanupSyncFailure(t *testing.T) {
	state := t.TempDir()
	j, err := OpenRecoveryJournal(state)
	if err != nil {
		t.Fatal(err)
	}
	root, entry := recordRecoveryFixture(t, j)
	if err := storage.PublishDirIfAbsent(entry.Dest, entry.Backup); err != nil {
		t.Fatal(err)
	}
	if err := storage.PublishDirIfAbsent(entry.Stage, entry.Dest); err != nil {
		t.Fatal(err)
	}
	j.syncDir = func(dir string) error {
		if dir == filepath.Dir(entry.Backup) {
			if _, err := os.Lstat(entry.Backup); os.IsNotExist(err) {
				return syscall.EIO
			}
		}
		return storage.SyncDirectory(dir)
	}
	if _, err := j.Recover([]string{root}); !errors.Is(err, syscall.EIO) {
		t.Fatalf("expected parent flush failure after cleanup, got %v", err)
	}
	reopened, err := OpenRecoveryJournal(state)
	if err != nil {
		t.Fatal(err)
	}
	if len(readRecoveryEntries(t, reopened)) != 1 {
		t.Fatal("lost recovery record before durable backup cleanup")
	}
	if _, err := reopened.Recover([]string{root}); err != nil {
		t.Fatal(err)
	}
	checkRecoveredFile(t, filepath.Join(entry.Dest, "top.txt"), "new")
	assertRecoveryNoWork(t, reopened, root)
}

func TestRecoveryKeepsCompletedReplacement(t *testing.T) {
	stateDir := t.TempDir()
	journal, err := OpenRecoveryJournal(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	root, entry := recordRecoveryFixture(t, journal)
	if err := storage.PublishDirIfAbsent(entry.Dest, entry.Backup); err != nil {
		t.Fatal(err)
	}
	if err := storage.PublishDirIfAbsent(entry.Stage, entry.Dest); err != nil {
		t.Fatal(err)
	}

	report, err := journal.Recover([]string{root})
	if err != nil {
		t.Fatalf("recover completed replacement: %v", err)
	}
	if len(report.Actions) != 1 || report.Actions[0].Action != RecoveryKeptReplacement {
		t.Fatalf("report = %+v, want one kept replacement", report)
	}
	checkRecoveredFile(t, filepath.Join(entry.Dest, "top.txt"), "new")
	checkRecoveredFile(t, filepath.Join(entry.Dest, "sub", "nested.txt"), "nested")
	if _, err := os.Stat(filepath.Join(entry.Dest, "old.txt")); !os.IsNotExist(err) {
		t.Fatalf("completed replacement unexpectedly kept old file: %v", err)
	}
	if _, err := os.Lstat(entry.Backup); !os.IsNotExist(err) {
		t.Fatalf("verified old tree was not removed: %v", err)
	}
	assertRecoveryNoWork(t, journal, root)
}

func TestRecoveryKeepsOriginalAndRemovesVerifiedStage(t *testing.T) {
	stateDir := t.TempDir()
	journal, err := OpenRecoveryJournal(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	root, entry := recordRecoveryFixture(t, journal)

	report, err := journal.Recover([]string{root})
	if err != nil {
		t.Fatalf("recover before first move: %v", err)
	}
	if len(report.Actions) != 1 || report.Actions[0].Action != RecoveryKeptOriginal {
		t.Fatalf("report = %+v, want one kept original", report)
	}
	checkRecoveredFile(t, filepath.Join(entry.Dest, "old.txt"), "original")
	if _, err := os.Lstat(entry.Stage); !os.IsNotExist(err) {
		t.Fatalf("verified staging tree was not removed: %v", err)
	}
	assertRecoveryNoWork(t, journal, root)
}

func TestRecoveryPreservesConflictingBackup(t *testing.T) {
	stateDir := t.TempDir()
	journal, err := OpenRecoveryJournal(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	root, entry := recordRecoveryFixture(t, journal)
	if err := storage.PublishDirIfAbsent(entry.Dest, entry.Backup); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(entry.Backup, "tampered.txt"), "changed")

	report, err := journal.Recover([]string{root})
	if err == nil || len(report.Actions) != 1 || report.Actions[0].Action != RecoveryUnresolved {
		t.Fatalf("expected unresolved conflict, report=%+v err=%v", report, err)
	}
	if _, err := os.Lstat(entry.Dest); !os.IsNotExist(err) {
		t.Fatalf("conflicting backup must not be restored: %v", err)
	}
	checkRecoveredFile(t, filepath.Join(entry.Backup, "old.txt"), "original")
	checkRecoveredFile(t, filepath.Join(entry.Backup, "tampered.txt"), "changed")
	checkRecoveredFile(t, filepath.Join(entry.Stage, "top.txt"), "new")
	if got := len(readRecoveryEntries(t, journal)); got != 1 {
		t.Fatalf("unresolved record must remain; have %d entries", got)
	}
	report, err = journal.Recover([]string{root})
	if err == nil || len(report.Actions) != 1 || report.Actions[0].Action != RecoveryUnresolved {
		t.Fatalf("repeat recovery should stay unresolved: report=%+v err=%v", report, err)
	}
	if got := len(readRecoveryEntries(t, journal)); got != 1 {
		t.Fatalf("unresolved record must remain after repeat; have %d entries", got)
	}
}

func TestRecoveryPreservesUnrelatedDestinationTree(t *testing.T) {
	stateDir := t.TempDir()
	journal, err := OpenRecoveryJournal(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	root, entry := recordRecoveryFixture(t, journal)
	if err := storage.PublishDirIfAbsent(entry.Dest, entry.Backup); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(entry.Dest, 0700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(entry.Dest, "foreign.txt"), "unrelated")

	report, err := journal.Recover([]string{root})
	if err == nil || len(report.Actions) != 1 || report.Actions[0].Action != RecoveryUnresolved {
		t.Fatalf("expected unresolved unrelated destination, report=%+v err=%v", report, err)
	}
	if len(report.Actions[0].Preserved) != 3 {
		t.Fatalf("conflict should preserve destination, backup and stage: %+v", report.Actions[0])
	}
	checkRecoveredFile(t, filepath.Join(entry.Dest, "foreign.txt"), "unrelated")
	checkRecoveredFile(t, filepath.Join(entry.Backup, "old.txt"), "original")
	checkRecoveredFile(t, filepath.Join(entry.Stage, "top.txt"), "new")
	if got := len(readRecoveryEntries(t, journal)); got != 1 {
		t.Fatalf("unresolved record must remain; have %d entries", got)
	}
}

func TestRecoveryRefusesRootOutsideConfiguredRoots(t *testing.T) {
	stateDir := t.TempDir()
	journal, err := OpenRecoveryJournal(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	_, entry := recordRecoveryFixture(t, journal)
	if err := storage.PublishDirIfAbsent(entry.Dest, entry.Backup); err != nil {
		t.Fatal(err)
	}
	otherRoot := t.TempDir()
	report, err := journal.Recover([]string{otherRoot})
	if err == nil || len(report.Actions) != 1 || report.Actions[0].Action != RecoveryUnresolved {
		t.Fatalf("expected root narrowing refusal, report=%+v err=%v", report, err)
	}
	if _, err := os.Lstat(entry.Dest); !os.IsNotExist(err) {
		t.Fatalf("path outside configured roots must not be restored: %v", err)
	}
	checkRecoveredFile(t, filepath.Join(entry.Backup, "old.txt"), "original")
	checkRecoveredFile(t, filepath.Join(entry.Stage, "top.txt"), "new")
	if got := len(readRecoveryEntries(t, journal)); got != 1 {
		t.Fatalf("refused record must remain; have %d entries", got)
	}
}

func TestRecoveryJournalRefusesDuplicateRecord(t *testing.T) {
	stateDir := t.TempDir()
	journal, err := OpenRecoveryJournal(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	_, entry := recordRecoveryFixture(t, journal)
	duplicate := entry
	duplicate.ID = ""
	if _, err := journal.record(duplicate); err == nil || !strings.Contains(err.Error(), "unfinished replacement") {
		t.Fatalf("duplicate destination record should be refused, got %v", err)
	}
	if got := len(readRecoveryEntries(t, journal)); got != 1 {
		t.Fatalf("duplicate refusal changed the journal; have %d entries", got)
	}
}

func TestRecoveryInterruptedAfterRestoreIsRepeatedSafely(t *testing.T) {
	stateDir := t.TempDir()
	journal, err := OpenRecoveryJournal(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	root, entry := recordRecoveryFixture(t, journal)
	if err := storage.PublishDirIfAbsent(entry.Dest, entry.Backup); err != nil {
		t.Fatal(err)
	}

	sentinel := errors.New("interrupted recovery")
	oldHook := recoveryCheckpoint
	defer func() { recoveryCheckpoint = oldHook }()
	recoveryCheckpoint = func(phase string) {
		if phase == "restored" {
			panic(sentinel)
		}
	}
	var recovered any
	func() {
		defer func() { recovered = recover() }()
		_, _ = journal.Recover([]string{root})
	}()
	if recovered != sentinel {
		t.Fatalf("recovery did not stop at checkpoint: %v", recovered)
	}
	// The original is back at the destination, the staging tree is still
	// present, and the journal was not yet rewritten.
	checkRecoveredFile(t, filepath.Join(entry.Dest, "old.txt"), "original")
	checkRecoveredFile(t, filepath.Join(entry.Stage, "top.txt"), "new")
	if got := len(readRecoveryEntries(t, journal)); got != 1 {
		t.Fatalf("interrupted recovery should leave its journal record; have %d entries", got)
	}

	recoveryCheckpoint = func(string) {}
	report, err := journal.Recover([]string{root})
	if err != nil {
		t.Fatalf("recovery after interrupted restore failed: %v", err)
	}
	if len(report.Actions) != 1 || report.Actions[0].Action != RecoveryKeptOriginal {
		t.Fatalf("restart report = %+v, want one kept original", report)
	}
	checkRecoveredFile(t, filepath.Join(entry.Dest, "old.txt"), "original")
	assertRecoveryNoWork(t, journal, root)
}

func TestRecoveryInterruptedAfterBackupCleanupIsRepeatedSafely(t *testing.T) {
	stateDir := t.TempDir()
	journal, err := OpenRecoveryJournal(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	root, entry := recordRecoveryFixture(t, journal)
	if err := storage.PublishDirIfAbsent(entry.Dest, entry.Backup); err != nil {
		t.Fatal(err)
	}
	if err := storage.PublishDirIfAbsent(entry.Stage, entry.Dest); err != nil {
		t.Fatal(err)
	}

	sentinel := errors.New("interrupted cleanup")
	oldHook := recoveryCheckpoint
	defer func() { recoveryCheckpoint = oldHook }()
	recoveryCheckpoint = func(phase string) {
		if phase == "replacement-cleaned" {
			panic(sentinel)
		}
	}
	var recovered any
	func() {
		defer func() { recovered = recover() }()
		_, _ = journal.Recover([]string{root})
	}()
	if recovered != sentinel {
		t.Fatalf("cleanup recovery did not stop at checkpoint: %v", recovered)
	}
	if _, err := os.Lstat(entry.Backup); !os.IsNotExist(err) {
		t.Fatalf("backup was not cleaned before checkpoint: %v", err)
	}
	if got := len(readRecoveryEntries(t, journal)); got != 1 {
		t.Fatalf("interrupted cleanup should leave journal record; have %d entries", got)
	}

	recoveryCheckpoint = func(string) {}
	report, err := journal.Recover([]string{root})
	if err != nil {
		t.Fatalf("recovery after interrupted cleanup failed: %v", err)
	}
	if len(report.Actions) != 1 || report.Actions[0].Action != RecoveryKeptReplacement {
		t.Fatalf("restart report = %+v, want one kept replacement", report)
	}
	checkRecoveredFile(t, filepath.Join(entry.Dest, "top.txt"), "new")
	assertRecoveryNoWork(t, journal, root)
}

func TestInterruptedDownloadRecovery(t *testing.T) {
	for _, route := range []string{"share", "ranges"} {
		t.Run(route, func(t *testing.T) {
			root := t.TempDir()
			interruptProcess(t, root, "", route)
			if _, err := os.Stat(filepath.Join(root, "gift.txt")); !os.IsNotExist(err) {
				t.Fatalf("partial appeared as final: %v", err)
			}
			downloadFixture(t, root, route, false)
		})
	}
}

func downloadFixture(t *testing.T, root, route string, interrupt bool) {
	const code = "abcdef0123456789abcdef0123456789"
	content := strings.Repeat("abcdefg", fetchChunkBytes/7+100)
	src := t.TempDir()
	path := filepath.Join(src, "gift.txt")
	writeFile(t, path, content)
	sender, receiver := fsHost(t), fsHost(t)
	ctx := fetchCtx(t)
	sender.SetReadAccess(allowAllRoots(src))
	sender.RegisterFSHandler()
	if err := sender.RegisterShareHandler(ctx, code, path, make(chan TransferProgress, 1024)); err != nil {
		t.Fatal(err)
	}
	pi := peer.AddrInfo{ID: sender.Host.ID(), Addrs: sender.Host.Addrs()}
	fetch := receiver.receiveFile
	if route == "ranges" {
		fetch = receiver.FetchFS
	}
	if interrupt {
		progress := make(chan TransferProgress)
		done := make(chan error, 1)
		go func() { done <- fetch(ctx, pi, code, root, progress) }()
		select {
		case p := <-progress:
			if p.Done || p.Bytes <= 0 || p.Bytes >= int64(len(content)) {
				t.Fatalf("unexpected checkpoint: %+v", p)
			}
			os.Exit(crashExit)
		case err := <-done:
			t.Fatalf("no partial progress: %v", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	partial, err := storage.PartialPath(root, code, "gift.txt")
	if err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(partial); err != nil || fi.Size() == 0 {
		t.Fatalf("expected a nonempty interrupted download: %v", err)
	}
	if err := fetch(ctx, pi, code, root, make(chan TransferProgress, 1024)); err != nil {
		t.Fatal(err)
	}
	checkRecoveredFile(t, filepath.Join(root, "gift.txt"), content)
	if _, err := os.Stat(partial); !os.IsNotExist(err) {
		t.Fatalf("partial remains after retry: %v", err)
	}
	if _, ok, err := storage.LoadResume(root, code); err != nil || ok {
		t.Fatalf("unexpected resume state after retry: %v, %v", ok, err)
	}
}
