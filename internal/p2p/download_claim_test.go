package p2p

// Tests for the exclusive claim a download takes while it writes.
//
// Both fetch routes write the same resume checkpoint, which is keyed by output
// directory and code. Cleaning up a failed download deletes that checkpoint and
// the partial file, so two overlapping attempts at the same code would let one
// delete the other's work. The claim therefore has to name the same thing on
// both routes; it is the checkpoint, not a file name the receiver has not seen
// yet.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The share-code route and the read route both fetch the same transfer, so a
// claim held for one must refuse the other. Before the routes agreed on the
// key, the read route added the file name and could run beside the share-code
// route for the same checkpoint.
func TestFetchFSSerialisesAgainstTheTransferRoute(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "shared.txt")
	if err := os.WriteFile(path, []byte("shared bytes"), 0600); err != nil {
		t.Fatal(err)
	}

	sender := fsHost(t)
	sender.SetReadAccess(allowAllRoots(root))
	sender.RegisterFSHandler()
	receiver := fsHost(t)

	const code = "cccccccccccccccccccccccccccccccc"
	registerShare(t, sender, code, path)

	outDir := t.TempDir()

	// Hold the claim the share-code route takes for this code and directory,
	// exactly as a receive in progress would.
	release, err := receiver.claimDownload(filepath.Join(outDir, code))
	if err != nil {
		t.Fatal(err)
	}
	defer release()

	progress := make(chan TransferProgress, 8)
	err = receiver.FetchFS(fsCtx(t), peerAddr(sender), code, outDir, progress)
	if err == nil {
		t.Fatal("a read-path fetch started while the same download was already claimed")
	}
	if !strings.Contains(err.Error(), "already in progress") {
		t.Fatalf("fetch failed with %v, want a claim conflict", err)
	}
}
