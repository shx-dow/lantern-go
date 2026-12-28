package p2p

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// Run only on an explicitly supplied, empty, disposable filesystem. Normal
// tests must never consume the free space on the developer's working volume.
func TestDiskFullPush(t *testing.T) {
	volume := os.Getenv("LANTERN_TEST_DISPOSABLE_VOLUME")
	if volume == "" {
		t.Skip("requires an empty, dedicated Linux filesystem of at most 64 MiB")
	}
	var fs syscall.Statfs_t
	if err := syscall.Statfs(volume, &fs); err != nil {
		t.Fatal(err)
	}
	if fs.Bsize <= 0 || fs.Blocks > (64<<20)/uint64(fs.Bsize) {
		t.Fatal("refusing to fill a filesystem larger than 64 MiB")
	}
	entries, err := os.ReadDir(volume)
	if err != nil || len(entries) != 0 {
		t.Fatalf("expected empty disposable directory: %v", err)
	}
	for _, kind := range []string{"file", "tree", "journal"} {
		t.Run(kind, func(t *testing.T) {
			work, err := os.MkdirTemp(volume, "pressure-")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := os.RemoveAll(work); err != nil {
					t.Error(err)
				}
			})
			root, state := work, t.TempDir()
			if kind == "journal" {
				root, state = state, root
				if err := os.Mkdir(filepath.Join(state, recoveryJournalDir), 0700); err != nil {
					t.Fatal(err)
				}
			}
			journal, err := OpenRecoveryJournal(state)
			if err != nil {
				t.Fatal(err)
			}
			client, pi := fsPairWith(t, root, policyWithJournal(root, journal))
			dest := filepath.Join(root, "target")
			old := dest
			payload := strings.Repeat("payload", 32768)
			push := func() error {
				_, _, err := client.WriteFS(fsCtx(t), pi, dest, []byte(payload), true)
				return err
			}
			if kind != "file" {
				if err := os.Mkdir(dest, 0700); err != nil {
					t.Fatal(err)
				}
				old = filepath.Join(dest, "old")
				archive, closeArchive := maliciousZip(t, map[string]string{"new": payload})
				defer closeArchive()
				push = func() error {
					_, _, _, err := client.WriteDirFS(fsCtx(t), pi, dest, archive, true)
					return err
				}
			}
			writeFile(t, old, "original")
			other := filepath.Join(root, "other")
			if kind == "file" {
				writeFile(t, other, "other original")
			}
			filler, err := os.CreateTemp(work, "filler-")
			if err != nil {
				t.Fatal(err)
			}
			defer filler.Close()
			// Leave room for staging metadata and the compressed archive,
			// but not the file body. Exhaust every block for the journal case.
			reserve := int64(64 << 10)
			if kind == "journal" {
				reserve = 0
			}
			block := int64(fs.Bsize)
			for off := int64(0); ; off += block {
				if off >= 64<<20 {
					t.Fatal("filesystem did not fill")
				}
				err := syscall.Fallocate(int(filler.Fd()), 0, off, block)
				if errors.Is(err, syscall.ENOSPC) {
					if off < reserve {
						t.Fatal("could not reserve staging space")
					}
					if err := filler.Truncate(off - reserve); err != nil {
						t.Fatal(err)
					}
					break
				}
				if err != nil {
					t.Fatal(err)
				}
			}
			phase := map[string]string{"file": "receive content", "tree": "archive entry", "journal": "write recovery journal"}[kind]
			if err := push(); err == nil || !strings.Contains(err.Error(), syscall.ENOSPC.Error()) || !strings.Contains(err.Error(), phase) {
				t.Fatalf("expected ENOSPC during %s, got %v", phase, err)
			} else {
				t.Log(err)
			}
			checkRecoveredFile(t, old, "original")
			if kind == "file" {
				// Both writes exceed the remaining space even on their own.
				// Start them together through the same receiver and verify
				// both destinations independently.
				ctx := fsCtx(t)
				start := make(chan struct{})
				done := make(chan error, 2)
				for _, path := range []string{dest, other} {
					go func() {
						<-start
						_, _, err := client.WriteFS(ctx, pi, path, []byte(payload), true)
						done <- err
					}()
				}
				close(start)
				for range 2 {
					if err := <-done; err == nil || !strings.Contains(err.Error(), syscall.ENOSPC.Error()) {
						t.Errorf("concurrent push should report ENOSPC: %v", err)
					}
				}
				checkRecoveredFile(t, old, "original")
				checkRecoveredFile(t, other, "other original")
			}
			if err := filler.Truncate(0); err != nil {
				t.Fatal(err)
			}
			if err := push(); err != nil {
				t.Fatalf("retry after freeing space: %v", err)
			}
			if kind != "file" {
				dest = filepath.Join(dest, "new")
			}
			checkRecoveredFile(t, dest, payload)
			if kind == "file" {
				if _, _, err := client.WriteFS(fsCtx(t), pi, other, []byte(payload), true); err != nil {
					t.Fatalf("retry second destination: %v", err)
				}
				checkRecoveredFile(t, other, payload)
			}
			assertRecoveryEntriesEmpty(t, journal)
		})
	}
}
