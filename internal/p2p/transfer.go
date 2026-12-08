package p2p

import (
	"bytes"
	"context"
	crand "crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/shx-dow/lantern-go/internal/crypto"
	"github.com/shx-dow/lantern-go/internal/protocol"
	"github.com/shx-dow/lantern-go/internal/storage"
)

// cleanupPartial removes a refused download's file and resume checkpoint.
// The caller must hold the download lock and close the file first, since
// Windows does not allow removing it while it is open.
func cleanupPartial(partialPath, outputDir, code string) error {
	var errs []error
	if partialPath != "" {
		if err := os.Remove(partialPath); err != nil && !os.IsNotExist(err) {
			errs = append(errs, fmt.Errorf("remove partial %s: %w", partialPath, err))
		}
	}
	if err := storage.ClearResume(outputDir, code); err != nil {
		errs = append(errs, fmt.Errorf("clear resume state: %w", err))
	}
	return errors.Join(errs...)
}

// claimDownload takes exclusive ownership of the download identified by
// downloadKey, and returns the function that releases it.
//
// The partial file's path is derived from the output directory, the code, and
// the file name, so two downloads that agree on all three agree on the file. A
// caller that cleans up on failure — which cleanupPartial does — would then
// delete the partial the other download is still writing, and that download
// would fail its final rename having done nothing wrong. Ownership is therefore
// per download key rather than per process: two fetches of the same code into
// the same directory cannot overlap, and neither can a fetch and a resume of it.
//
// Releasing is deferred by the caller, so a download that panics does not wedge
// the key permanently. downloadClaimKey says what the key is.
func (n *Node) claimDownload(key string) (release func(), err error) {
	key = filepath.Clean(key)

	n.downloadsMu.Lock()
	defer n.downloadsMu.Unlock()

	if n.downloads == nil {
		n.downloads = make(map[string]struct{})
	}
	if _, busy := n.downloads[key]; busy {
		return nil, fmt.Errorf("another download of %s into this directory is already in progress", filepath.Base(key))
	}
	n.downloads[key] = struct{}{}

	var once sync.Once
	return func() {
		once.Do(func() {
			n.downloadsMu.Lock()
			delete(n.downloads, key)
			n.downloadsMu.Unlock()
		})
	}, nil
}

// downloadClaimKey is the key both fetch routes take for a code and an output
// directory.
//
// It is the resume checkpoint's identity, not a file name. The checkpoint is
// keyed by code alone (storage.statePath), so the read route cannot key its
// claim on a name the share-code route has not learned yet and still cover the
// same checkpoint. Two routes into one code would then clean up each other's
// partial file. Codes are unique per transfer, so the code alone is as narrow
// as the claim needs to be.
func downloadClaimKey(outputDir, code string) string {
	return filepath.Join(outputDir, code)
}

// destinationExists treats every directory entry, including a symlink with
// a missing target, as an occupied destination.
func destinationExists(path string) (bool, error) {
	_, err := os.Lstat(path)
	switch {
	case err == nil:
		return true, nil
	case os.IsNotExist(err):
		return false, nil
	default:
		return false, fmt.Errorf("check destination %s: %w", path, err)
	}
}

// errDestinationExists is the refusal both routes return when the destination is
// occupied. It names the path so the operator can see what is in the way, and
// says what to do about it, because "file exists" on its own sends people
// looking for a flag that — at the moment — does not exist.
func errDestinationExists(path string) error {
	return fmt.Errorf("%s already exists; remove or rename it, or fetch into a different directory", path)
}

func publishIfAbsent(src, dst string) error {
	err := storage.PublishFileIfAbsent(src, dst)
	if errors.Is(err, os.ErrExist) {
		return errDestinationExists(dst)
	}
	return err
}

// noDigestRefusal is the error both download routes return when a sender offers
// no digest. It is one function so the two routes cannot drift into describing
// the same break differently, which is the sort of drift that makes a support
// question unanswerable.
func noDigestRefusal() error {
	return fmt.Errorf("sender offered no digest; refusing to place unverified content (this device requires fs protocol v%d, so upgrade the sending device)", FSProtocolVersion)
}

// FileMeta is the plaintext header sent before file bytes: base name,
// total size, and a hex SHA-256 of the source for end-to-end verification.
type FileMeta struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
	Hash string `json:"hash,omitempty"`
}

// CodeBytes is the entropy of a generated share code.
const CodeBytes = 16

// ioBufSize is the file read/write chunk size for streaming transfers.
const ioBufSize = 32 * 1024

// shareHandshakeTimeout bounds how long a peer may hold a share stream open
// before sending its request. The share code is unknown until that request
// arrives, so there is nothing to authenticate and nothing else to time out.
// It is a variable so tests can shorten it.
var shareHandshakeTimeout = 10 * time.Second

// TransferProgress is a sender-side progress report consumed by
// Lantern.forwardProgress; Done marks the final message before close.
type TransferProgress struct {
	FileName string
	Bytes    int64
	Total    int64
	Done     bool
	Err      error
}

// reportProgress delivers msg to the transfer's consumer, and reports false if
// the consumer has gone.
//
// A bare `progress <- msg` blocks forever once the consumer stops reading, which
// is what happens the moment a caller cancels: the daemon's forwardProgress
// selects on its context and returns, and the CLI's reader exits. The transfer
// goroutine then sits on a full channel holding an open file and a libp2p
// stream, for the lifetime of the process. On a long-running daemon those
// accumulate silently.
//
// Callers return when this returns false, so a cancelled transfer stops writing
// instead of blocking on its way out.
func reportProgress(ctx context.Context, progress chan<- TransferProgress, msg TransferProgress) bool {
	select {
	case progress <- msg:
		return true
	case <-ctx.Done():
		return false
	}
}

type shareState struct {
	code     string
	filePath string
	fileName string
	fileSize int64
	fileHash string
	// fileInfo identifies the file that was hashed, not just where it sits.
	// A read that fetches this share is checked against it, so a file
	// replaced at the same path mid-fetch is refused instead of having its
	// bytes spliced into the transfer.
	fileInfo os.FileInfo
	handled  atomic.Bool
	progress chan TransferProgress
	// readPeers are the remotes that resolved this code over the read path,
	// and so the only peers whose reads count as fetching this share. Empty
	// until the code is resolved. A set, and not a single reader, because
	// neither of the alternatives is right: one reader means a peer that
	// resolved and stopped can block the peer that actually downloads, and
	// last-writer-wins means a bystander's resolve strips the claim from
	// whoever was mid-download. Guarded by n.mu, not by its own lock, because
	// the map holding it is guarded by that.
	readPeers map[string]bool
	// seq orders shares by registration, so that a read which could match
	// several shares completes a predictable one. Map order is randomised on
	// every iteration, and "an arbitrary share" is not a decision.
	seq uint64
	// ctx governs the share's lifetime. It is the same context the advertisement
	// runs under, so cancelling it means nobody is reporting progress any more.
	ctx  context.Context
	done func()
}

// RegisterShareHandler advertises path under code to any receiver that
// proves knowledge of the code. The file is hashed up front so serving a
// stream never blocks on I/O. Each code serves at most one receiver.
//
// ctx bounds the share: cancelling it stops an in-flight transfer that is
// blocked reporting to a consumer which has stopped reading. Pass the same
// context that runs the advertisement.
func (n *Node) RegisterShareHandler(ctx context.Context, code string, path string, progress chan TransferProgress, done ...func()) error {
	if code == "" {
		return fmt.Errorf("share code must not be empty")
	}
	if progress == nil {
		return fmt.Errorf("progress channel must not be nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	stop := func() {}
	if len(done) > 0 && done[0] != nil {
		stop = done[0]
	}

	file, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("open file: %w", err)
	}
	defer file.Close()
	fi, err := file.Stat()
	if err != nil {
		return fmt.Errorf("stat file: %w", err)
	}
	if fi.IsDir() {
		return fmt.Errorf("path is a directory: %s", path)
	}
	fullHash, err := hashFile(file)
	if err != nil {
		return fmt.Errorf("hash file: %w", err)
	}

	n.mu.Lock()
	n.shareSeq++
	seq := n.shareSeq
	n.mu.Unlock()

	state := &shareState{
		code:     code,
		seq:      seq,
		filePath: path,
		fileName: filepath.Base(path),
		fileSize: fi.Size(),
		fileHash: fmt.Sprintf("%x", fullHash),
		fileInfo: fi,
		progress: progress,
		ctx:      ctx,
		done:     stop,
	}

	n.mu.Lock()
	if n.shares == nil {
		n.shares = make(map[string]*shareState)
	}
	n.shares[code] = state
	n.mu.Unlock()

	n.handlerOnce.Do(func() {
		n.Host.SetStreamHandler(ProtocolID, n.serveShare)
	})
	return nil
}

func (n *Node) serveShare(s network.Stream) {
	defer s.Close()

	// The request arrives before any share code is known, so this read is
	// reachable by any peer that can open the protocol stream. Bound both how
	// long it may take and how much it may contain: without the deadline an
	// idle peer holds the handler forever, and without the limit a peer can
	// make the JSON decoder consume an unbounded stream.
	if err := s.SetDeadline(time.Now().Add(shareHandshakeTimeout)); err != nil {
		return
	}
	dec := json.NewDecoder(io.LimitReader(s, protocol.MaxMetadataSize))
	var req protocol.TransferRequest
	if err := dec.Decode(&req); err != nil {
		return
	}
	// One request per stream. Anything but whitespace after the value is a
	// second handshake, or garbage the sender would otherwise have treated as
	// the start of the encrypted stream. Only bytes the decoder has already
	// buffered are checked; waiting for more would reintroduce the stall the
	// deadline exists to prevent.
	if trailing, err := io.ReadAll(dec.Buffered()); err != nil || len(bytes.TrimSpace(trailing)) != 0 {
		return
	}
	// The request has arrived, so the read is over. The handshake deadline
	// was absolute and covers writes too, so it is cleared here; the body
	// below gets an idle budget on every write instead, which keeps a long
	// send alive and fails a receiver that stops reading.
	if err := s.SetDeadline(time.Time{}); err != nil {
		return
	}
	if req.Offset < 0 {
		return
	}
	if len(req.Challenge) != crypto.ChallengeBytes || len(req.Proof) == 0 {
		return
	}

	state := n.matchShare(req)
	if state == nil {
		return
	}
	if !state.handled.CompareAndSwap(false, true) {
		return
	}
	progress := state.progress
	ctx := state.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	// A stalled receiver must not pin this handler for the life of the
	// process. The idle deadline bounds silence; closing the stream when the
	// share's session ends bounds cancellation, because a write already
	// blocked in the transport cannot observe ctx any other way.
	stop := context.AfterFunc(ctx, func() { _ = s.Close() })
	defer stop()
	// Teardown order matters (defers run LIFO): the progress channel must
	// close before state.done() cancels the advertisement context.
	// forwardProgress selects on both, so cancelling first lets it observe
	// the cancelled context and drop the buffered final message, leaving
	// the sender stuck in running with the receiver already done.
	defer state.done()
	defer close(progress)
	defer n.ClearLocal(state.code)
	defer n.forgetShare(state.code)

	file, err := os.Open(state.filePath)
	if err != nil {
		_ = reportProgress(ctx, progress, TransferProgress{Err: fmt.Errorf("open file: %w", err)})
		return
	}
	defer file.Close()

	fi, err := file.Stat()
	if err != nil {
		_ = reportProgress(ctx, progress, TransferProgress{Err: fmt.Errorf("stat file: %w", err)})
		return
	}
	if fi.Size() != state.fileSize {
		_ = reportProgress(ctx, progress, TransferProgress{Err: fmt.Errorf("file changed during share: was %d bytes, now %d", state.fileSize, fi.Size())})
		return
	}

	if req.Offset > fi.Size() {
		_ = reportProgress(ctx, progress, TransferProgress{Err: fmt.Errorf("resume offset %d exceeds file size %d", req.Offset, fi.Size())})
		return
	}
	if _, err := file.Seek(req.Offset, io.SeekStart); err != nil {
		_ = reportProgress(ctx, progress, TransferProgress{Err: fmt.Errorf("seek: %w", err)})
		return
	}

	key, err := crypto.DeriveKey(state.code)
	if err != nil {
		_ = reportProgress(ctx, progress, TransferProgress{Err: fmt.Errorf("derive key: %w", err)})
		return
	}

	ew, err := crypto.NewEncryptedWriter(idleStream{Stream: s, timeout: fsiOTimeout}, key)
	if err != nil {
		_ = reportProgress(ctx, progress, TransferProgress{Err: fmt.Errorf("create encrypt: %w", err)})
		return
	}

	meta := FileMeta{
		Name: state.fileName,
		Size: state.fileSize,
		Hash: state.fileHash,
	}

	if err := protocol.WriteMetadata(ew, meta); err != nil {
		_ = reportProgress(ctx, progress, TransferProgress{Err: fmt.Errorf("send meta: %w", err)})
		return
	}

	sent := req.Offset
	buf := make([]byte, ioBufSize)
	for {
		n, err := file.Read(buf)
		if n > 0 {
			if _, werr := ew.Write(buf[:n]); werr != nil {
				_ = reportProgress(ctx, progress, TransferProgress{Err: fmt.Errorf("write stream: %w", werr)})
				return
			}
			sent += int64(n)
			if !reportProgress(ctx, progress, TransferProgress{
				FileName: meta.Name,
				Bytes:    sent,
				Total:    meta.Size,
			}) {
				return
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			_ = reportProgress(ctx, progress, TransferProgress{Err: fmt.Errorf("read file: %w", err)})
			return
		}
	}

	if err := ew.Close(); err != nil {
		_ = reportProgress(ctx, progress, TransferProgress{Err: fmt.Errorf("close encrypt: %w", err)})
		return
	}

	reportProgress(ctx, progress, TransferProgress{
		FileName: meta.Name,
		Bytes:    sent,
		Total:    meta.Size,
		Done:     true,
	})
}

func (n *Node) matchShare(req protocol.TransferRequest) *shareState {
	n.mu.Lock()
	codes := make([]string, 0, len(n.shares))
	for code := range n.shares {
		codes = append(codes, code)
	}
	n.mu.Unlock()
	for _, code := range codes {
		n.mu.Lock()
		state, ok := n.shares[code]
		n.mu.Unlock()
		if !ok {
			continue
		}
		if crypto.VerifyAuthProof(state.code, req.Challenge, req.Offset, req.Proof) {
			return state
		}
	}
	return nil
}

// sameFile reports whether two paths are the same file on disk.
//
// By identity, never as strings. A share holds the path the caller passed to
// ShareSession, while every path reaching the correlation has been through
// resolveWithinRoots, which calls EvalSymlinks. Those differ wherever the
// caller's path is not already canonical -- macOS temp directories live under
// /var, which is a symlink to /private/var -- and a string comparison then
// matches nothing at all. Linux agrees, which is how that passed there and
// failed on two other platforms.
func sameFile(a, b string) bool {
	if a == b {
		return true
	}
	ai, err := os.Stat(a)
	if err != nil {
		return false
	}
	bi, err := os.Stat(b)
	if err != nil {
		return false
	}
	return os.SameFile(ai, bi)
}

// noteShareResolved records that remote resolved the share held under code, so
// a later read of that file by that peer is recognised as fetching this share
// and not some other share of the same file.
//
// Keyed by the code the receiver presented, never by path. Two ShareSession
// calls on one file produce two codes, and marking both by path meant
// completing either one satisfied the other: the receiver could be handed a
// code that was never resolved, and the share it did resolve could be left
// waiting.
//
// Adds to the share's readers rather than claiming it for one. A resolve is
// cheap and says the peer is interested, not that it went on to read, so a
// single reader is wrong in both directions: first-writer-wins lets a peer
// that resolved and walked away block the peer that actually downloaded, and
// last-writer-wins lets the same bystander strip the claim from a download in
// progress. Either way the sender waits on a transfer that succeeded.
func (n *Node) noteShareResolved(code string, remote string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	state := n.shares[code]
	if state == nil {
		return
	}
	if state.readPeers == nil {
		state.readPeers = make(map[string]bool, 1)
	}
	state.readPeers[remote] = true
}

// completeShareRead reports that remote has finished reading path, when that
// read was the fetch of a share remote resolved.
//
// A share is served once. serveShare already refuses a second transfer of one
// code, and the read path had no such guard, so two receivers holding the same
// code could each complete it. This matches the transfer path: the first
// fetcher gets the file, and a second one is told the code is spent.
//
// The share is forgotten afterwards, as serveShare forgets it. Nothing else
// does on this path, so without that the share would stay advertised for the
// life of the process.
//
// The advertisement context is deliberately not consulted. It is cancelled
// routinely, the moment DHT advertising returns, which says nothing about
// whether the share was served; treating that as teardown would refuse exactly
// the fetches that arrive soon after advertising finishes.
func (n *Node) completeShareRead(remote string, path string) {
	n.mu.Lock()
	var found *shareState
	for _, state := range n.shares {
		if !state.readPeers[remote] || !sameFile(state.filePath, path) {
			continue
		}
		// remote resolved more than one code for this file. They are the same
		// fetch either way, so the oldest share wins -- chosen by registration
		// order, because ranging a map would pick an arbitrary one and the
		// receiver would be told a code was spent that it never presented.
		if found == nil || state.seq < found.seq {
			found = state
		}
	}
	if found != nil {
		delete(n.shares, found.code)
	}
	n.mu.Unlock()

	if found == nil || !found.handled.CompareAndSwap(false, true) {
		return
	}
	reportProgress(context.Background(), found.progress, TransferProgress{
		FileName: found.fileName,
		Bytes:    found.fileSize,
		Total:    found.fileSize,
		Done:     true,
	})

	// Teardown order matters, and it is the order serveShare already uses.
	// forwardProgress selects on both the progress channel and this share's
	// context, so cancelling first lets it observe the cancelled context and
	// drop the buffered final message -- leaving the sender waiting on an
	// event that was queued but never delivered. The receiver succeeded; the
	// sender hangs anyway. Closing the channel is what guarantees the queued
	// message is taken: forwardProgress drains it, emits the event, then sees
	// the close and returns.
	close(found.progress)
	found.done()

	// And the local advertisement goes, as serveShare removes it. Deleting the
	// share from the map is not enough: the rendezvous file on disk is what a
	// later lookup on this machine finds, so on a long-running sender every
	// completed read-path share would leave its code still discoverable for a
	// transfer that can no longer happen.
	n.ClearLocal(found.code)
}

// pinnedShare returns the share this remote resolved whose file is at path, or
// nil. A reader that never resolved the code is not fetching the share and is
// left alone, exactly as completeShareRead decides.
func (n *Node) pinnedShare(remote, path string) *shareState {
	n.mu.Lock()
	defer n.mu.Unlock()
	for _, state := range n.shares {
		if state.readPeers[remote] && sameFile(state.filePath, path) {
			return state
		}
	}
	return nil
}

func (n *Node) forgetShare(code string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	delete(n.shares, code)
}

// openPartial opens the staging file for a download without trusting whatever
// already sits at the path.
//
// The partial's name is predictable, so another process able to write to the
// output directory can put a symlink there and redirect this write outside it.
// The file is opened without O_TRUNC, then the opened descriptor is compared
// with the object the path now names: a mismatch means the path changed under
// the open, and nothing is written or truncated. All later writes, the hash of
// resumed bytes, and the permission change go through the descriptor, so a
// second swap of the path cannot redirect them.
// partialMode is the mode a partial is created with and kept at while the
// download runs. The mode that was asked for applies only when the file is
// replaced at the end, because until then the partial is the one thing in the
// output directory that must not be reachable by another account: a hard link
// to it would make every byte this download writes visible elsewhere, and no
// later check can tell that the link was added.
const partialMode os.FileMode = 0o600

func openPartial(path string, reuse bool) (*os.File, error) {
	flags := os.O_RDWR
	if !reuse {
		// O_EXCL never follows a link and never reuses an entry this attempt did
		// not create, so a link planted at the predictable partial name cannot
		// redirect the create: a dangling one fails with ErrExist instead of
		// creating its target.
		flags |= os.O_CREATE | os.O_EXCL
	}
	f, err := os.OpenFile(path, flags, partialMode)
	if err != nil {
		if !reuse && os.IsExist(err) {
			// A crash can leave a plain partial behind with no checkpoint to
			// resume it. Open it in place so the ownership checks below decide
			// whether it may be truncated, rather than trusting that it is ours.
			f, err = os.OpenFile(path, os.O_RDWR, 0)
		}
		if err != nil {
			return nil, err
		}
	}
	opened, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	named, err := os.Lstat(path)
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	// SameFile alone accepts hard links. Reject an inode that already has
	// another name before truncating it, then narrow the mode through the
	// descriptor so the partial is private for the rest of the transfer. A
	// process running as the same user can still reach it, and can already
	// write the output directory directly; this is about every other account.
	if !opened.Mode().IsRegular() || !named.Mode().IsRegular() || !os.SameFile(opened, named) || !singleLink(f) {
		_ = f.Close()
		return nil, fmt.Errorf("refusing to write %s: it is not the regular file this download opened", path)
	}
	if opened.Mode().Perm() != partialMode {
		if err := f.Chmod(partialMode); err != nil {
			_ = f.Close()
			return nil, fmt.Errorf("make %s private: %w", path, err)
		}
	}
	return f, nil
}

// RegisterReceive pulls the file behind code from pi into outputDir in
// the background, resuming any partial download. Progress closes when done.
func (n *Node) RegisterReceive(ctx context.Context, pi peer.AddrInfo, code string, outputDir string, progress chan TransferProgress) {
	go func() {
		defer close(progress)
		err := n.receiveFile(ctx, pi, code, outputDir, progress)
		if err != nil {
			// Best effort: if the caller cancelled, it is no longer reading, and
			// blocking here would strand this goroutine and the files it holds.
			reportProgress(ctx, progress, TransferProgress{Err: err})
		}
	}()
}

func (n *Node) receiveFile(ctx context.Context, pi peer.AddrInfo, code string, outputDir string, progress chan<- TransferProgress) error {
	// Claim before touching the resume state or the partial file. The file name
	// is not known until the sender's header arrives, but the checkpoint is keyed
	// by code alone and the partial by code and name, so the code is the
	// narrowest key available here and is the one that matters for cleanup.
	release, err := n.claimDownload(downloadClaimKey(outputDir, code))
	if err != nil {
		return err
	}
	defer release()

	if err := n.Host.Connect(ctx, pi); err != nil {
		return fmt.Errorf("connect: %w", err)
	}

	s, err := n.Host.NewStream(ctx, pi.ID, ProtocolID)
	if err != nil {
		return fmt.Errorf("open stream: %w", err)
	}
	defer s.Close()

	// The body is read in encrypted chunks that cannot look at ctx while they
	// block, so two bounds are added here: an idle deadline on every read, and
	// a close on cancellation. Without them a peer that stops mid-body leaves
	// this download parked in Read until the TCP stack gives up, long after
	// the caller has gone.
	stop := context.AfterFunc(ctx, func() { _ = s.Close() })
	defer stop()
	body := idleStream{Stream: s, timeout: fsiOTimeout}

	resume, hasResume, err := storage.LoadResume(outputDir, code)
	if err != nil {
		return fmt.Errorf("check resume: %w", err)
	}
	var outPath string
	var offset int64
	if hasResume {
		outPath, err = storage.PartialPath(outputDir, code, resume.FileName)
		if err != nil {
			return fmt.Errorf("resume path: %w", err)
		}
		offset = resume.Offset
	}

	challenge := make([]byte, crypto.ChallengeBytes)
	if _, err := crand.Read(challenge); err != nil {
		return fmt.Errorf("generate authentication challenge: %w", err)
	}
	proof, err := crypto.AuthProof(code, challenge, offset)
	if err != nil {
		return fmt.Errorf("create authentication proof: %w", err)
	}
	req := protocol.TransferRequest{Offset: offset, Challenge: challenge, Proof: proof}
	enc := json.NewEncoder(body)
	if err := enc.Encode(req); err != nil {
		return fmt.Errorf("send request: %w", err)
	}

	key, err := crypto.DeriveKey(code)
	if err != nil {
		return fmt.Errorf("derive key: %w", err)
	}

	er, err := crypto.NewEncryptedReader(body, key)
	if err != nil {
		return fmt.Errorf("create decrypt: %w", err)
	}

	var meta FileMeta
	if err := protocol.ReadMetadata(er, &meta); err != nil {
		return fmt.Errorf("read meta: %w", err)
	}
	if err := storage.CheckFileName(meta.Name); err != nil {
		return fmt.Errorf("peer sent invalid file name: %w", err)
	}
	if meta.Size < 0 {
		return fmt.Errorf("peer sent invalid file size %d", meta.Size)
	}
	// The digest arrives in the same header as the size, so there is no reason to
	// pull a body we already know cannot be placed. Refusing here also means no
	// partial is created for a transfer that was never going to finish, which is
	// what used to leave the next attempt resuming into bytes from a peer that
	// had already been told no.
	if meta.Hash == "" {
		if err := storage.ClearResume(outputDir, code); err != nil {
			return fmt.Errorf("clear resume state: %w", err)
		}
		return noDigestRefusal()
	}

	reuse := outPath != ""
	if outPath == "" {
		outPath, err = storage.PartialPath(outputDir, code, meta.Name)
		if err != nil {
			return fmt.Errorf("output path: %w", err)
		}
	} else if filepath.Base(meta.Name) != filepath.Base(resume.FileName) {
		return fmt.Errorf("resume file name changed from %s to %s", resume.FileName, meta.Name)
	}

	// The destination name is known from the header, so refuse before pulling a
	// body that would only be discarded at the rename.
	finalPath := filepath.Join(outputDir, filepath.Base(meta.Name))
	occupied, err := destinationExists(finalPath)
	if err != nil {
		return err
	}
	if occupied {
		return errDestinationExists(finalPath)
	}

	// Permissions are inherited from the destination rather than hardcoded, for
	// the same reason a push inherits them: an operator who chose 0700 must not
	// get world-readable files and directories because a constant won. Derived
	// before MkdirAll so a directory the download has to create is born with the
	// mode its parent implies rather than 0755.
	perm, err := inheritedPerm(outputDir)
	if err != nil {
		return fmt.Errorf("derive permissions for %s: %w", outputDir, err)
	}
	if err := os.MkdirAll(outputDir, perm.dir); err != nil {
		return fmt.Errorf("create output dir: %w", err)
	}

	out, err := openPartial(outPath, reuse)
	if err != nil {
		return fmt.Errorf("open output file: %w", err)
	}
	closed := false
	defer func() {
		if !closed {
			_ = out.Close()
		}
	}()

	if offset > 0 {
		info, err := out.Stat()
		if err != nil {
			return fmt.Errorf("stat output file: %w", err)
		}
		if offset > meta.Size || info.Size() < offset {
			return fmt.Errorf("resume offset %d is invalid for output size %d and source size %d", offset, info.Size(), meta.Size)
		}
		if err := out.Truncate(offset); err != nil {
			return fmt.Errorf("truncate partial output: %w", err)
		}
		if _, err := out.Seek(offset, io.SeekStart); err != nil {
			return fmt.Errorf("seek output: %w", err)
		}
	} else if err := out.Truncate(0); err != nil {
		return fmt.Errorf("truncate partial output: %w", err)
	}

	h := sha256.New()
	received := offset
	// saveCheckpoint persists resume state; failures are joined with the
	// error being returned so a lost checkpoint never masks the cause.
	saveCheckpoint := func() error {
		return storage.SaveResume(outputDir, storage.ResumeState{Code: code, FileName: meta.Name, FileSize: meta.Size, Offset: received})
	}
	if offset > 0 {
		if _, err := out.Seek(0, io.SeekStart); err != nil {
			return fmt.Errorf("seek output for hash: %w", err)
		}
		if _, err := io.CopyN(h, out, offset); err != nil {
			return fmt.Errorf("hash resumed output: %w", err)
		}
		if _, err := out.Seek(offset, io.SeekStart); err != nil {
			return fmt.Errorf("restore output position: %w", err)
		}
	}

	if err := saveCheckpoint(); err != nil {
		return fmt.Errorf("save state: %w", err)
	}

	buf := make([]byte, ioBufSize)
	for received < meta.Size {
		if err := ctx.Err(); err != nil {
			return errors.Join(err, saveCheckpoint())
		}

		n, err := er.Read(buf)
		if n > 0 {
			_, _ = h.Write(buf[:n])
			if werr := protocol.WriteFull(out, buf[:n]); werr != nil {
				return errors.Join(fmt.Errorf("write file: %w", werr), saveCheckpoint())
			}
			received += int64(n)
			// The checkpoint is saved on the way out even when the consumer is
			// gone: a cancelled transfer has still made progress worth resuming.
			if !reportProgress(ctx, progress, TransferProgress{
				FileName: meta.Name,
				Bytes:    received,
				Total:    meta.Size,
			}) {
				return errors.Join(ctx.Err(), saveCheckpoint())
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return errors.Join(fmt.Errorf("read stream: %w", err), saveCheckpoint())
		}
	}

	if received != meta.Size {
		return errors.Join(fmt.Errorf("unexpected end of transfer at %d of %d bytes", received, meta.Size), saveCheckpoint())
	}

	// The body has arrived; all that is left is whether these particular bytes are
	// the ones the sender promised. An absent digest was already refused before
	// any of this was read.
	//
	// saveCheckpoint runs before cleanupPartial on purpose: errors.Join evaluates
	// its arguments left to right, so the checkpoint is written and then cleared.
	// The other order would clear it and immediately write it back, leaving the
	// stale resume state this refuses to leave.
	closed = true
	if got := fmt.Sprintf("%x", h.Sum(nil)); !strings.EqualFold(got, meta.Hash) {
		_ = out.Close()
		return errors.Join(
			fmt.Errorf("hash mismatch: expected %s, got %s; nothing was placed", meta.Hash, got),
			saveCheckpoint(), cleanupPartial(outPath, outputDir, code))
	}
	// The mode passed to OpenFile only applies on creation and is masked by the
	// process umask, so it is set explicitly. Chmod goes through the open
	// descriptor, not the path: the descriptor is the file this download
	// verified, while the path could have been swapped for a symlink since.
	// This is the same reason the push path chmods its staging file.
	if err := out.Chmod(perm.file); err != nil {
		_ = out.Close()
		return errors.Join(fmt.Errorf("set permissions on %s: %w", outPath, err), cleanupPartial(outPath, outputDir, code))
	}
	if err := out.Close(); err != nil {
		return fmt.Errorf("close output file: %w", err)
	}
	closed = true
	// Publishing is atomic and refuses an occupied destination. The check above
	// saved the download; this is what decides, because a check-then-rename
	// leaves a window a concurrent download or another process can slip into.
	if err := publishIfAbsent(outPath, finalPath); err != nil {
		return errors.Join(err, cleanupPartial(outPath, outputDir, code))
	}

	if err := storage.ClearResume(outputDir, code); err != nil {
		return fmt.Errorf("clear resume state: %w", err)
	}
	// The file has already landed, so a consumer that has gone away costs
	// nothing to ignore here.
	reportProgress(ctx, progress, TransferProgress{
		FileName: meta.Name,
		Bytes:    received,
		Total:    meta.Size,
		Done:     true,
	})
	return nil
}

// fetchChunkBytes is how much of a file one read-path call pulls. It sits well
// under the read cap: a read opens a stream per call, so a larger chunk means
// fewer streams, but too large a chunk stalls an interactive reader behind a
// big transfer.
const fetchChunkBytes = 4 * 1024 * 1024

// FetchFS pulls the file behind code from a paired peer over the read path,
// resuming any partial download and verifying the result against the hash the
// sender computed when it registered the share.
//
// This is the work receiveFile does, sourced from the fs protocol instead of the
// transfer protocol, so a fetch from a paired device uses one protocol rather
// than two. Resume, progress, and the final full-file hash all carry over,
// because losing them would be a regression the caller never asked for.
func (n *Node) FetchFS(ctx context.Context, pi peer.AddrInfo, code string, outputDir string, progress chan<- TransferProgress) error {
	info, err := n.ResolveShare(ctx, pi, code)
	if err != nil {
		return fmt.Errorf("resolve share: %w", err)
	}
	if info == nil {
		return fmt.Errorf("share %s is not served over the read path", code)
	}
	if err := storage.CheckFileName(info.Name); err != nil {
		return fmt.Errorf("peer sent invalid file name: %w", err)
	}

	// The claim is the resume checkpoint's identity, not the file name: the
	// share-code route learns the name only after its stream is open, so it
	// cannot key on it, and both routes write the same checkpoint. See
	// downloadClaimKey.
	release, err := n.claimDownload(downloadClaimKey(outputDir, code))
	if err != nil {
		return err
	}
	defer release()

	// The digest comes from the resolve, so it is known before a single content
	// byte is requested. Refusing here means no read stream is opened and no
	// partial is staged for a transfer that cannot land.
	if info.SHA256 == "" {
		if err := storage.ClearResume(outputDir, code); err != nil {
			return fmt.Errorf("clear resume state: %w", err)
		}
		return noDigestRefusal()
	}

	// The name is known from the resolve, so an occupied destination can be
	// refused before the read stream is even opened.
	finalPath := filepath.Join(outputDir, info.Name)
	occupied, err := destinationExists(finalPath)
	if err != nil {
		return err
	}
	if occupied {
		return errDestinationExists(finalPath)
	}

	// A resume whose file name no longer matches is a different file sharing
	// the same code, so it is discarded rather than mixed in.
	resume, hasResume, err := storage.LoadResume(outputDir, code)
	if err != nil {
		return fmt.Errorf("check resume: %w", err)
	}
	var outPath string
	var offset int64
	if hasResume && filepath.Base(resume.FileName) == info.Name {
		outPath, err = storage.PartialPath(outputDir, code, resume.FileName)
		if err != nil {
			return fmt.Errorf("resume path: %w", err)
		}
		offset = resume.Offset
	}

	// Same reasoning as the share route above: derive the modes from the
	// destination so a created directory and the file inside it inherit rather
	// than defaulting to world-readable.
	perm, err := inheritedPerm(outputDir)
	if err != nil {
		return fmt.Errorf("derive permissions for %s: %w", outputDir, err)
	}
	if err := os.MkdirAll(outputDir, perm.dir); err != nil {
		return fmt.Errorf("create output dir: %w", err)
	}
	reuse := outPath != ""
	if outPath == "" {
		outPath, err = storage.PartialPath(outputDir, code, info.Name)
		if err != nil {
			return fmt.Errorf("output path: %w", err)
		}
	}

	out, err := openPartial(outPath, reuse)
	if err != nil {
		return fmt.Errorf("open output file: %w", err)
	}
	closed := false
	defer func() {
		if !closed {
			_ = out.Close()
		}
	}()

	// Hash what a previous attempt already wrote, so the final digest covers
	// the whole file rather than only this run's bytes.
	h := sha256.New()
	var received int64
	if offset > 0 {
		fi, err := out.Stat()
		if err != nil {
			return fmt.Errorf("stat output file: %w", err)
		}
		if offset > fi.Size() {
			return fmt.Errorf("resume offset %d is past the end of the output (%d bytes)", offset, fi.Size())
		}
		if err := out.Truncate(offset); err != nil {
			return fmt.Errorf("truncate partial output: %w", err)
		}
		if _, err := out.Seek(0, io.SeekStart); err != nil {
			return fmt.Errorf("seek output for hash: %w", err)
		}
		if _, err := io.CopyN(h, out, offset); err != nil {
			return fmt.Errorf("hash resumed output: %w", err)
		}
		received = offset
		if _, err := out.Seek(offset, io.SeekStart); err != nil {
			return fmt.Errorf("restore output position: %w", err)
		}
	} else if err := out.Truncate(0); err != nil {
		return fmt.Errorf("truncate partial output: %w", err)
	}

	saveCheckpoint := func() error {
		return storage.SaveResume(outputDir, storage.ResumeState{
			Code: code, FileName: info.Name, FileSize: info.Size, Offset: received,
		})
	}
	if err := saveCheckpoint(); err != nil {
		return fmt.Errorf("save state: %w", err)
	}

	for {
		if err := ctx.Err(); err != nil {
			return errors.Join(err, saveCheckpoint())
		}
		readReq := FSRequest{Op: OpRead, Offset: received, Length: fetchChunkBytes}
		// setPath rather than a plain field: the path can hold bytes JSON
		// cannot, and the asking device still has them here.
		readReq.setPath(info.Path)
		_, entry, data, eof, err := n.ReadFS(ctx, pi, readReq)
		if err != nil {
			return errors.Join(fmt.Errorf("read from peer: %w", err), saveCheckpoint())
		}
		if len(data) == 0 {
			break
		}
		if _, err := h.Write(data); err != nil {
			return errors.Join(fmt.Errorf("hash: %w", err), saveCheckpoint())
		}
		if err := protocol.WriteFull(out, data); err != nil {
			return errors.Join(fmt.Errorf("write file: %w", err), saveCheckpoint())
		}
		received += int64(len(data))
		// As in receiveFile: a cancelled fetch still made progress worth
		// resuming, so the checkpoint is saved on the way out.
		if !reportProgress(ctx, progress, TransferProgress{FileName: info.Name, Bytes: received, Total: sizeOf(entry, received)}) {
			return errors.Join(ctx.Err(), saveCheckpoint())
		}

		// The peer's own size is authoritative, not the chunk length: the read
		// caps what it returns, so a short read does not mean the end.
		if eof {
			break
		}
	}

	if info.Size > 0 && received != info.Size {
		return errors.Join(
			fmt.Errorf("unexpected end of fetch at %d of %d bytes", received, info.Size),
			saveCheckpoint())
	}

	// Verify against the sender's own hash, so a corrupted read is reported as
	// a failure rather than landing on disk as a completed file. An absent
	// digest was already refused before the content was requested.
	closed = true
	if got := fmt.Sprintf("%x", h.Sum(nil)); !strings.EqualFold(got, info.SHA256) {
		_ = out.Close()
		return errors.Join(
			fmt.Errorf("hash mismatch: expected %s, got %s; nothing was placed", info.SHA256, got),
			saveCheckpoint(), cleanupPartial(outPath, outputDir, code))
	}
	// Explicit, for the same reason as the share route: the mode given to
	// OpenFile applies only on creation and is masked by the process umask,
	// and the change goes through the descriptor rather than the path.
	if err := out.Chmod(perm.file); err != nil {
		_ = out.Close()
		return errors.Join(fmt.Errorf("set permissions on %s: %w", outPath, err), cleanupPartial(outPath, outputDir, code))
	}
	if err := out.Close(); err != nil {
		return fmt.Errorf("close output file: %w", err)
	}
	closed = true
	// Atomic publish, for the same reason as the share route: the check above
	// saved the download, this decides.
	if err := publishIfAbsent(outPath, finalPath); err != nil {
		return errors.Join(err, cleanupPartial(outPath, outputDir, code))
	}
	if err := storage.ClearResume(outputDir, code); err != nil {
		return fmt.Errorf("clear resume state: %w", err)
	}
	// The file has already landed; a consumer that has gone away costs nothing.
	reportProgress(ctx, progress, TransferProgress{FileName: info.Name, Bytes: received, Total: received, Done: true})
	return nil
}

// sizeOf reports the peer's idea of the total, falling back to the bytes already
// received when the entry is missing.
func sizeOf(entry *FSEntry, received int64) int64 {
	if entry == nil || entry.Size <= 0 {
		return received
	}
	return entry.Size
}

func hashFile(file *os.File) ([]byte, error) {
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	h := sha256.New()
	if _, err := io.Copy(h, file); err != nil {
		return nil, err
	}
	return h.Sum(nil), nil
}
