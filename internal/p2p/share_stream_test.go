package p2p

// Tests for the bounds on a share-code transfer body.
//
// The body is read in encrypted chunks that cannot look at the caller's
// context while they block. A peer that stops mid-transfer, or a caller that
// cancels, therefore has to fail through the stream itself: an idle deadline
// on each read, and a close when the context ends.

import (
	"bytes"
	"context"
	crand "crypto/rand"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/shx-dow/lantern-go/internal/crypto"
	"github.com/shx-dow/lantern-go/internal/protocol"
)

// stalledSender registers a transfer handler that accepts a request and then
// sends nothing. It models a peer that died after the handshake.
func stalledSender(t *testing.T, release <-chan struct{}) (*Node, <-chan struct{}) {
	t.Helper()
	n := fsHost(t)
	requested := make(chan struct{})
	n.Host.SetStreamHandler(ProtocolID, func(s network.Stream) {
		defer s.Close()
		var req protocol.TransferRequest
		if err := json.NewDecoder(io.LimitReader(s, protocol.MaxMetadataSize)).Decode(&req); err != nil {
			return
		}
		close(requested)
		select {
		case <-release:
		case <-time.After(30 * time.Second):
		}
	})
	return n, requested
}

// A peer that goes silent mid-body must fail the download after the idle
// budget, not park the receiver in a read until the TCP stack gives up. Before
// the body stream carried idle deadlines, this test never returned.
func TestReceiveFileFailsWhenTheSenderGoesSilent(t *testing.T) {
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	sender, _ := stalledSender(t, release)

	withFSTimeout(t, 300*time.Millisecond)

	receiver := fsHost(t)
	errCh := make(chan error, 1)
	progress := make(chan TransferProgress, 8)
	outputDir := t.TempDir()
	go func() {
		errCh <- receiver.receiveFile(fsCtx(t), peerAddr(sender), "cccccccccccccccccccccccccccccccc", outputDir, progress)
	}()

	select {
	case err := <-errCh:
		if err == nil {
			t.Fatal("a stalled sender completed the download")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a stalled sender left the receiver blocked past its idle budget")
	}
}

// Cancelling a transfer must reach a read that is already blocked, even when
// the idle budget is far in the future. Closing the stream is what makes that
// immediate; a deadline alone would wait for the timeout.
func TestReceiveFileStopsPromptlyOnCancellation(t *testing.T) {
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	sender, requested := stalledSender(t, release)

	withFSTimeout(t, 30*time.Second)

	receiver := fsHost(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	errCh := make(chan error, 1)
	progress := make(chan TransferProgress, 8)
	outputDir := t.TempDir()
	go func() {
		errCh <- receiver.receiveFile(ctx, peerAddr(sender), "dddddddddddddddddddddddddddddddd", outputDir, progress)
	}()

	select {
	case <-requested:
	case err := <-errCh:
		t.Fatalf("download returned before the sender received the request: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("sender did not receive the request")
	}
	cancel()

	select {
	case err := <-errCh:
		if err == nil {
			t.Fatal("a cancelled download reported success")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("cancelling did not unblock a read already waiting on the stream")
	}
}

// A receiver that stops reading must not pin the sender's handler forever.
// The share loop writes through a body stream with an idle write deadline, so
// a peer that takes no more bytes fails the transfer after that budget. The
// file is larger than the transport's per-stream window, so the writer really
// blocks once the receiver stops draining it.
func TestServeShareFailsWhenTheReceiverStopsReading(t *testing.T) {
	withFSTimeout(t, 300*time.Millisecond)

	sender := fsHost(t)
	root := t.TempDir()
	path := filepath.Join(root, "large.bin")
	content := bytes.Repeat([]byte("0123456789abcdef"), 512*1024) // 8 MiB
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatal(err)
	}

	const code = "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"
	progress := make(chan TransferProgress, 64)
	if err := sender.RegisterShareHandler(fsCtx(t), code, path, progress); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		sender.ClearLocal(code)
		sender.forgetShare(code)
	})

	receiver := fsHost(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := receiver.Host.Connect(ctx, peerAddr(sender)); err != nil {
		t.Fatal(err)
	}
	s, err := receiver.Host.NewStream(ctx, peerAddr(sender).ID, ProtocolID)
	if err != nil {
		t.Fatal(err)
	}
	// Deliberately never read: the sender's writes fill the stream window and
	// block. Closing only happens in cleanup, after the assertion.
	defer s.Close()

	challenge := make([]byte, crypto.ChallengeBytes)
	if _, err := crand.Read(challenge); err != nil {
		t.Fatal(err)
	}
	proof, err := crypto.AuthProof(code, challenge, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.NewEncoder(s).Encode(protocol.TransferRequest{Challenge: challenge, Proof: proof}); err != nil {
		t.Fatal(err)
	}

	deadline := time.After(6 * time.Second)
	for {
		select {
		case _, ok := <-progress:
			if !ok {
				return // the sender gave up, which is the point
			}
		case <-deadline:
			t.Fatal("a receiver that stopped reading pinned the sender past its idle budget")
		}
	}
}
