package p2p

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/shx-dow/lantern-go/internal/blockwire"
	"github.com/shx-dow/lantern-go/internal/delta"
	"github.com/shx-dow/lantern-go/internal/protocol"
	"github.com/shx-dow/lantern-go/internal/storage"
)

// FSProtocolID is the libp2p stream protocol for remote filesystem reads.
// It is the read-oriented sibling of ListProtocolID: listings answer "what
// is there", this answers "give me the bytes" without a share code, a
// staging copy, or a transfer session.
//
// Security note: confidentiality and peer authentication come from the
// libp2p transport, which is already noise/TLS encrypted and verifies the
// remote peer's identity key. Pairing (isTrusted) is the authorization
// layer. Unlike a transfer there is no code-derived key here, because
// there is no code; a per-pair application key is future work.
const FSProtocolID = "/lantern/fs/1.0.0"

// Op selects the filesystem operation.
type Op string

const (
	// OpStat returns metadata for one path.
	OpStat Op = "stat"
	// OpList returns one directory level.
	OpList Op = "list"
	// OpRead returns a byte range of one file.
	OpRead Op = "read"
	// OpWrite stores content at a path. Unlike the other ops, the content
	// travels request-first: the request frame is followed by ContentLen
	// raw bytes on the stream.
	OpWrite Op = "write"
	// OpResolveShare asks which local path, if any, is advertised under a
	// share code. It is how a fetch from a paired device becomes a read
	// instead of a transfer: the receiver holds the code, and only the sender
	// knows the path.
	OpResolveShare Op = "resolve-share"
)

// Read length policy. A zero length means "to the end of file, capped";
// anything above MaxReadLength is rejected rather than silently clamped,
// so a caller never believes it received more than it did.
const (
	DefaultReadLength = 256 * 1024
	MaxReadLength     = 8 * 1024 * 1024

	// fsContentChunk bounds how much content one stream write carries. It is
	// the unit at which a sender refreshes its deadline, so it is also the
	// amount of progress a slow receiver must accept before the transfer is
	// considered idle.
	fsContentChunk = 32 * 1024
)

// fsiOTimeout bounds how long an fs stream waits for progress, and how long
// the dial and stream setup before it may take. On the content stream it
// measures silence rather than total transfer time, so a slow link that keeps
// delivering bytes is allowed to finish. It is a variable so tests can
// shorten it.
var fsiOTimeout = 30 * time.Second

// idleStream refreshes a stream's deadline around every read and write, so
// fsiOTimeout bounds how long a peer may stay silent rather than how long a
// transfer may take. An absolute deadline on the whole stream made a large
// push fail after 30 seconds even while it was still moving bytes.
//
// It embeds network.Stream so callers keep every other method, including
// Close, Reset, and Conn.
type idleStream struct {
	network.Stream
	timeout time.Duration
}

func (c idleStream) Read(p []byte) (int, error) {
	if err := c.Stream.SetReadDeadline(time.Now().Add(c.timeout)); err != nil {
		return 0, err
	}
	return c.Stream.Read(p)
}

func (c idleStream) Write(p []byte) (int, error) {
	if err := c.Stream.SetWriteDeadline(time.Now().Add(c.timeout)); err != nil {
		return 0, err
	}
	return c.Stream.Write(p)
}

// FSRequest is one filesystem operation. Path is always resolved by the
// serving side inside its shared roots; the caller cannot widen scope.
//
// For OpWrite, ContentLen bytes of raw content follow the request frame and
// Overwrite says whether replacing an existing file is permitted. The caller
// cannot widen scope and cannot force a replace it was not granted.
type FSRequest struct {
	TreeSum  string `json:"tree_sum_v1,omitempty"`
	Delta    bool   `json:"delta_v1,omitempty"`
	Snappy   bool   `json:"snappy_v1,omitempty"`
	Adaptive bool   `json:"adaptive,omitempty"`
	Op       Op     `json:"op"`
	Path     string `json:"path"`
	// PathB64 carries Path when Path is not valid UTF-8, which encoding/json
	// cannot represent exactly. Empty when Path is representable, so the
	// common case costs nothing on the wire. See protocol.Base64Of.
	PathB64        string `json:"path_b64,omitempty"`
	Offset         int64  `json:"offset,omitempty"`
	Length         int64  `json:"length,omitempty"`
	WantFileSHA256 bool   `json:"want_file_sha256,omitempty"`
	Overwrite      bool   `json:"overwrite,omitempty"`
	ContentLen     int64  `json:"content_len,omitempty"`
	// SHA256 is the sender's hex digest of the ContentLen bytes that follow,
	// for OpWrite. It is required from protocol revision 2 onward: the
	// receiving device compares what it stored against it before anything is
	// renamed or expanded into place, so a corrupted push is never landed.
	// A request without one is refused rather than trusted.
	SHA256 string `json:"sha256,omitempty"`
	// Code is the share code for OpResolveShare; the other ops ignore it.
	Code string `json:"code,omitempty"`
	// Unpack asks the receiver to expand a zip archive into a directory once
	// its digest has been verified. It is explicit rather than inferred from a
	// .zip name, because a peer pushing backup.zip must get a file, not a tree
	// nobody asked for.
	Unpack bool `json:"unpack,omitempty"`
}

// path returns the request's path as bytes, preferring the base64 companion.
func (r *FSRequest) path() (string, error) {
	return protocol.FromBase64(r.Path, r.PathB64, "path_b64")
}

// setPath records p on the request, choosing the field that can hold it.
func (r *FSRequest) setPath(p string) {
	r.Path = p
	r.PathB64 = protocol.Base64Of(p)
}

// FSEntry describes one path: a file or a directory.
type FSEntry struct {
	Name string `json:"name"`
	// NameB64 carries Name when it is not valid UTF-8. Without it a listing
	// hands the asking device a name it cannot ask for again, because the
	// replacement character is not in the file.
	NameB64 string `json:"name_b64,omitempty"`
	Size    int64  `json:"size"`
	ModTime string `json:"mod_time"`
	IsDir   bool   `json:"is_dir"`
}

// name returns the entry's name as bytes, preferring the base64 companion.
func (e *FSEntry) name() (string, error) {
	return protocol.FromBase64(e.Name, e.NameB64, "name_b64")
}

// setName records n on the entry, choosing the field that can hold it.
func (e *FSEntry) setName(n string) {
	e.Name = n
	e.NameB64 = protocol.Base64Of(n)
}

// restoreName restores the original filename when JSON could not carry its bytes.
func (e *FSEntry) restoreName() error {
	name, err := e.name()
	if err != nil {
		return err
	}
	e.setName(name)
	return nil
}

// FSResponse is the reply header, written as one length-delimited JSON
// frame. When Op was OpRead and Err is empty, exactly Bytes of raw file
// content follow the frame on the stream.
type FSResponse struct {
	Same     bool      `json:"same,omitempty"`
	Delta    bool      `json:"delta_v1,omitempty"`
	Snappy   bool      `json:"snappy_v1,omitempty"`
	Adaptive bool      `json:"adaptive,omitempty"`
	Entries  []FSEntry `json:"entries,omitempty"`
	Entry    *FSEntry  `json:"entry,omitempty"`
	Bytes    int64     `json:"bytes,omitempty"`
	EOF      bool      `json:"eof,omitempty"`
	// PathB64 carries Path when Path is not valid UTF-8, which encoding/json
	// would silently replace with U+FFFD. Only OpResolveShare sets it, and a
	// fetch is built from it, so a lost byte there asks for the wrong file.
	PathB64 string `json:"path_b64,omitempty"`
	// SHA256 is the lowercase hex digest of what was stored or served.
	//
	// On a successful OpWrite it is the digest of what landed, so the sender can
	// confirm the copy. On an OpResolveShare it is the digest of the file being
	// offered, and it is the digest the fetching device verifies against before
	// placing anything. On an OpRead it is the digest of the content bytes that
	// follow this frame, so a download can verify a chunk before it writes it.
	SHA256 string `json:"sha256,omitempty"`

	FileSHA256 string `json:"file_sha256,omitempty"`

	// Version is the fs protocol revision the responder speaks, sent on every
	// response so a peer can see what it is talking to. A revision 1 peer leaves
	// it zero.
	//
	// Nothing branches on it yet. The break with an older peer is detected by the
	// digest being absent, and the refusal names the required revision; this field
	// is what lets a future build detect the mismatch up front instead of at the
	// first refusal.
	Version int `json:"version,omitempty"`
	// Ready is set in the pre-content acknowledgement of an OpWrite, once
	// policy, overwrite, and the size cap have all been satisfied. The
	// sender waits for it before sending any content.
	Ready bool `json:"ready,omitempty"`
	// More is set on a write receipt when the rest of the listing follows in
	// further frames. A directory can describe more entries than fit in one
	// capped metadata frame; before revision 4 such a push was refused after
	// its tree had already been expanded, so the sender saw a failure for a
	// push that had landed.
	More bool `json:"more,omitempty"`
	// Truncated is set on a write receipt when the listing was cut at the
	// receiver's entry limit. The push itself succeeded; only the count of
	// entries reported back is short.
	Truncated bool `json:"truncated,omitempty"`
	// Path is set by OpResolveShare when the code resolves to a file this peer
	// will serve over the read path. An empty Path with no Error means the
	// code is not resolvable that way, which is the receiver's cue to use the
	// transfer path instead.
	Path  string `json:"path,omitempty"`
	Error string `json:"error,omitempty"`
}

// FSProtocolVersion is the fs protocol revision this build speaks.
//
// Revision 2 is the one in which a write carries the sender's digest
// (FSRequest.SHA256) and every response that serves content reports one
// (FSResponse.SHA256). Revision 3 adds the digest to an OpRead response, so a
// download can verify each chunk before placing it. Revision 4 splits a write
// receipt across frames (FSResponse.More), so a tree too large to describe in
// one frame still gets a success answer instead of a refusal after landing. A
// peer may omit a digest and content with no digest cannot be verified, so this
// build refuses to place it rather than storing bytes it cannot vouch for.
// Refusing is deliberate and is a break: upgrade both ends of the pair.
// Revision 5 adds the optional download-v1 operation with framed binary blocks.
// Revision 6 adds optional two-stream downloads negotiated by both endpoints.
const FSProtocolVersion = 6

// fail builds a refusal. It stamps the protocol version so the peer can be told
// which revision it was talking to, which is the difference between an
// actionable error and a mysterious one on a mixed-version pair.
func fail(msg string) FSResponse { return FSResponse{Error: msg, Version: FSProtocolVersion} }

// stamped tags a non-error response with this build's protocol revision, so a
// peer can tell a revision 1 device from a revision 2 one even on a success.
func stamped(r FSResponse) FSResponse {
	r.Version = FSProtocolVersion
	return r
}

// RegisterFSHandler installs the filesystem stream handler (idempotent).
// Call SetListAccess first: the fs protocol is gated by the same roots and
// the same pairing predicate as listings.
func (n *Node) RegisterFSHandler() {
	n.fsOnce.Do(func() {
		n.Host.SetStreamHandler(FSProtocolID, n.serveFS)
		n.Host.SetStreamHandler(treeProtocolID, n.serveFS)
	})
}

func (n *Node) serveFS(raw network.Stream) {
	if rejectLimitedPayload(raw) {
		return
	}
	defer raw.Close()
	remote := raw.Conn().RemotePeer().String()

	// Every read and write below goes through the idle wrapper, so the
	// deadline bounds silence rather than the whole transfer. Before this, a
	// push that took longer than 30 seconds failed even while it was still
	// moving bytes.
	s := idleStream{Stream: raw, timeout: fsiOTimeout}

	var req FSRequest
	if err := protocol.ReadMetadata(s, &req); err != nil {
		_ = protocol.WriteMetadata(s, fail("bad request"))
		return
	}
	if raw.Protocol() == treeProtocolID && (req.Op != OpWrite || !req.Unpack) {
		_ = protocol.WriteMetadata(s, fail("expected directory write"))
		return
	}
	// A path that JSON could not carry arrives in PathB64. Restore it before
	// anything resolves it, so the receiver never works from a name that has
	// already lost bytes.
	if restored, err := req.path(); err != nil {
		_ = protocol.WriteMetadata(s, fail(fmt.Sprintf("bad request: %v", err)))
		return
	} else {
		req.setPath(restored)
	}

	// Reads are bounded per peer as well as per device: an empty root list
	// means this peer may read nothing, which is what a device paired at
	// TierNone gets. Refusing here rather than in the HTTP layer matters,
	// because this stream handler is reachable by any paired peer, not only
	// by a local API caller.
	//
	// OpWrite is gated differently, and only just. A node with no pairing
	// resolver has no trust store and cannot authorise anything, so it refuses
	// every write regardless of what the write grant says — that check stays
	// ahead of the policy so a misconfigured grant cannot hand access to a
	// stranger. Beyond it the decision is grantWrite's: tier, writable roots
	// and size cap, which is what actually governs a write. Gating writes on
	// the number of read roots, as this handler used to, refused a push from a
	// peer the device was willing to accept writes from whenever the operator
	// configured writable roots and no shared roots.
	var roots []string
	if req.Op == OpWrite {
		if !n.trustConfigured() {
			_ = protocol.WriteMetadata(s, fail("not paired for write access"))
			return
		}
	} else {
		roots = n.rootsFor(remote)
		if len(roots) == 0 {
			_ = protocol.WriteMetadata(s, fail("not paired for read access"))
			return
		}
	}

	switch req.Op {
	case OpStat:
		_ = protocol.WriteMetadata(s, n.fsStat(roots, req.Path))
	case OpList:
		_ = protocol.WriteMetadata(s, n.fsList(roots, req.Path))
	case OpRead, opDownload, opStripe:
		n.fsRead(s, remote, roots, req)
	case OpResolveShare:
		n.fsResolveShare(s, remote, req)
	case OpWrite:
		n.fsWrite(s, remote, req)
	default:
		_ = protocol.WriteMetadata(s, fail(fmt.Sprintf("unknown op %q", req.Op)))
	}
}

// SharedFile is what a peer reports when a share code resolves to a file it
// is willing to serve over the read path. SHA256 is the hash the sender
// computed when the share was registered, so the receiver can verify the bytes
// it reads against the sender's own record of them.
type SharedFile struct {
	Path   string
	Name   string
	Size   int64
	SHA256 string
}

// fsResolveShare answers "which path is this code?" for a paired peer.
//
// The answer is withheld unless the file sits inside the shared roots this
// peer is allowed to read. That matters beyond tidiness: a path outside those
// roots would otherwise disclose the existence and location of a file the peer
// has no right to know about, and would tell a stranger which of their guessed
// codes are live.
//
// Silence is not an error. A code that is unadvertised, already consumed, or
// outside the roots all produce an empty answer, which tells the receiver to
// fall back to the transfer path — still correct for unpaired peers.
func (n *Node) fsResolveShare(s network.Stream, remote string, req FSRequest) {
	roots := n.rootsFor(remote)
	if len(roots) == 0 {
		_ = protocol.WriteMetadata(s, fail("not paired for read access"))
		return
	}
	info := n.resolveShare(req.Code, roots)
	if info == nil {
		_ = protocol.WriteMetadata(s, stamped(FSResponse{}))
		return
	}
	entry := &FSEntry{Size: info.Size}
	entry.setName(info.Name)

	// Record who asked, against the code they asked with. A read by this peer
	// of this file is then a fetch of this share, and a read by anyone else is
	// not -- so an unrelated reader of the same file cannot complete a share it
	// never asked for.
	n.noteShareResolved(req.Code, remote)

	_ = protocol.WriteMetadata(s, stamped(FSResponse{
		Path:    info.Path,
		PathB64: protocol.Base64Of(info.Path),
		Entry:   entry,
		SHA256:  info.SHA256,
	}))
}

// resolveShare maps code to a path inside roots, or nil. Containment is decided
// by resolveWithinRoots, the same resolver the read path uses, so a share
// cannot be resolved to somewhere a read would refuse.
func (n *Node) resolveShare(code string, roots []string) *SharedFile {
	n.mu.Lock()
	state := n.shares[code]
	n.mu.Unlock()
	if state == nil {
		return nil
	}
	resolved, err := resolveWithinRoots(roots, state.filePath)
	if err != nil {
		return nil
	}
	fi, err := statRooted(roots, resolved)
	if err != nil || fi.IsDir() {
		return nil
	}
	return &SharedFile{Path: resolved, Name: fi.Name(), Size: fi.Size(), SHA256: state.fileHash}
}

// ResolveShare asks pi which path, if any, code names on that peer. ok is false
// when the code does not resolve over the read path, which is not an error: it
// is the signal to use the transfer path.
func (n *Node) ResolveShare(ctx context.Context, pi peer.AddrInfo, code string) (info *SharedFile, err error) {
	ctx, cancel := context.WithTimeout(ctx, fsiOTimeout)
	defer cancel()

	if err := n.Host.Connect(ctx, pi); err != nil {
		return nil, fmt.Errorf("connect: %w", err)
	}
	s, err := n.openPayloadStream(ctx, pi.ID, FSProtocolID)
	if err != nil {
		return nil, fmt.Errorf("open stream: %w", err)
	}
	defer s.Close()
	stop := context.AfterFunc(ctx, func() { _ = s.Reset() })
	defer stop()
	if err := s.SetDeadline(time.Now().Add(fsiOTimeout)); err != nil {
		return nil, err
	}
	if err := protocol.WriteMetadata(s, FSRequest{Op: OpResolveShare, Code: code}); err != nil {
		return nil, fmt.Errorf("send request: %w", err)
	}
	var resp FSResponse
	if err := protocol.ReadMetadata(s, &resp); err != nil {
		return nil, fmt.Errorf("read response: %w", err)
	}
	if resp.Error != "" {
		// An older peer does not know this op. That is not a failure of the
		// fetch, only of this shortcut, so it is reported as "not resolvable".
		return nil, nil
	}
	if resp.Path == "" && resp.PathB64 == "" {
		return nil, nil
	}
	// The shared path may hold bytes JSON could not carry, in which case the
	// peer sent them alongside. Restore them here: every later read is built
	// from this value, so a lost byte here asks for the wrong file for the
	// rest of the fetch.
	sharedPath, err := protocol.FromBase64(resp.Path, resp.PathB64, "path_b64")
	if err != nil {
		return nil, fmt.Errorf("remote share path: %w", err)
	}
	if resp.Entry != nil {
		if err := resp.Entry.restoreName(); err != nil {
			return nil, fmt.Errorf("remote entry: %w", err)
		}
	}
	out := &SharedFile{
		Path:   sharedPath,
		SHA256: resp.SHA256,
		Name:   filepath.Base(sharedPath),
	}
	// The size matters: the fetch uses it to detect a truncated read and to
	// write valid resume state, and a zero here would silently invalidate
	// every checkpoint.
	if resp.Entry != nil {
		out.Name = resp.Entry.Name
		out.Size = resp.Entry.Size
	}
	if out.Name == "" {
		out.Name = filepath.Base(resp.Path)
	}
	return out, nil
}

func entryFor(fi os.FileInfo) *FSEntry {
	e := &FSEntry{
		Size:    fi.Size(),
		ModTime: fi.ModTime().UTC().Format(time.RFC3339),
		IsDir:   fi.IsDir(),
	}
	e.setName(fi.Name())
	return e
}

func (n *Node) fsStat(roots []string, path string) FSResponse {
	resolved, err := resolveRequestedPath(roots, path)
	if err != nil {
		return fail(err.Error())
	}
	fi, err := statRooted(roots, resolved)
	if err != nil {
		return fail(err.Error())
	}
	return stamped(FSResponse{Entry: entryFor(fi)})
}

func (n *Node) fsList(roots []string, path string) FSResponse {
	files, err := listRootsLocal(roots, path)
	if err != nil {
		return fail(err.Error())
	}
	entries := make([]FSEntry, 0, len(files))
	for _, f := range files {
		e := FSEntry(f)
		e.setName(filepath.Base(e.Name))
		entries = append(entries, e)
	}
	return stamped(FSResponse{Entries: entries})
}

// maybeCompleteShareRead completes a share when this read was the one that
// finished it. A read that stops short -- a partial range, or one that ends
// before the last byte -- is not a fetch that completed.
//
// size is the size of the file this read opened, not of whatever occupies the
// path now. Stat-ing the path again here would ask a different question: a
// file replaced mid-read leaves the open handle delivering every original byte
// to a receiver whose hash check passes, while the replacement on disk has a
// size that does not match, and the completion would be skipped for a
// transfer that plainly succeeded.
func (n *Node) maybeCompleteShareRead(remote string, resolved string, eof bool, offset int64, last int64, size int64) {
	if !eof || size != offset+last {
		return
	}
	n.completeShareRead(remote, resolved)
}

func (n *Node) fsRead(s network.Stream, remote string, roots []string, req FSRequest) {
	if req.Offset < 0 {
		_ = protocol.WriteMetadata(s, fail("offset must not be negative"))
		return
	}
	resolved, err := resolveRequestedPath(roots, req.Path)
	if err != nil {
		_ = protocol.WriteMetadata(s, fail(err.Error()))
		return
	}

	// The containment check above resolved symlinks, but the path is opened
	// again below. This point is where a directory can be swapped for a
	// symlink in between; a test uses it to prove the open cannot follow one
	// out of the shared tree.
	beforeRead(resolved)

	f, err := openRooted(roots, resolved)
	if err != nil {
		_ = protocol.WriteMetadata(s, fail(err.Error()))
		return
	}
	defer f.Close()

	fi, err := f.Stat()
	if err != nil {
		_ = protocol.WriteMetadata(s, fail(err.Error()))
		return
	}
	if fi.IsDir() {
		_ = protocol.WriteMetadata(s, fail("path is a directory"))
		return
	}

	// A fetch reads the file it resolved in fixed ranges, and each range opens
	// the path afresh. If another file has taken that path since the share was
	// hashed, serving it would splice foreign bytes into the transfer and only
	// fail at the receiver's final hash check, after the whole source had been
	// read. Refusing here keeps a fetch to the file that was advertised.
	pin := n.pinnedShare(remote, resolved)
	if pin != nil && (!os.SameFile(pin.fileInfo, fi) || fi.Size() != pin.fileSize) {
		_ = protocol.WriteMetadata(s, fail("the file behind this share changed on disk after it was advertised; nothing was read"))
		return
	}

	if req.Op == opStripe {
		if pin != nil || !fi.Mode().IsRegular() || fi.Size() != req.ContentLen || fi.Size() < parallelMinimum {
			_ = protocol.WriteMetadata(s, fail("invalid stripe source"))
			return
		}
		if protocol.WriteMetadata(s, stamped(FSResponse{Bytes: fi.Size(), Adaptive: true})) == nil {
			_ = sendStripe(s, f.File, fi.Size(), 1)
		}
		return
	}
	if req.Op == opDownload {
		if serveDownload(s, f.File, fi, resolved, req.Adaptive && pin == nil, req.Snappy) == nil {
			n.maybeCompleteShareRead(remote, resolved, true, 0, fi.Size(), fi.Size())
		}
		return
	}

	length := req.Length
	if length <= 0 {
		length = DefaultReadLength
	}
	if length > MaxReadLength {
		_ = protocol.WriteMetadata(s, fail(fmt.Sprintf("length %d exceeds max %d", length, MaxReadLength)))
		return
	}

	// Clamp to what actually exists so the header never over-promises.
	remaining := fi.Size() - req.Offset
	if remaining < 0 {
		remaining = 0
	}
	eof := remaining <= length
	if remaining < length {
		length = remaining
	}

	if _, err := f.Seek(req.Offset, io.SeekStart); err != nil {
		_ = protocol.WriteMetadata(s, fail(err.Error()))
		return
	}

	// Read the range before sending its header, because the header carries the
	// digest of exactly these bytes. The read length is capped at MaxReadLength,
	// so this buffers at most 8 MiB per call; a trailer frame after the content
	// would avoid that at the cost of changing the framing every reader knows.
	content := make([]byte, length)
	if length > 0 {
		if _, err := io.ReadFull(f, content); err != nil {
			_ = protocol.WriteMetadata(s, fail(fmt.Sprintf("read %d bytes at offset %d: %v", length, req.Offset, err)))
			return
		}
	}
	sum := sha256.Sum256(content)
	resp := stamped(FSResponse{
		Entry:  entryFor(fi),
		Bytes:  length,
		EOF:    eof,
		SHA256: hex.EncodeToString(sum[:]),
	})
	// Continue on the authorized handle, bounded by its original size.
	if req.WantFileSHA256 && req.Offset == 0 && !eof {
		h := sha256.New()
		h.Write(content)
		if _, err := io.CopyN(h, f, fi.Size()-length); err != nil {
			_ = protocol.WriteMetadata(s, fail(fmt.Sprintf("hash file: %v", err)))
			return
		}
		resp.FileSHA256 = hex.EncodeToString(h.Sum(nil))
		afterReadHash(resolved)
		after, err := f.Stat()
		if err != nil || !os.SameFile(fi, after) || fi.Size() != after.Size() || !fi.ModTime().Equal(after.ModTime()) {
			_ = protocol.WriteMetadata(s, fail("the file changed while its whole-file digest was being computed; nothing was read"))
			return
		}
	}
	if err := protocol.WriteMetadata(s, resp); err != nil {
		return
	}

	if length == 0 {
		n.maybeCompleteShareRead(remote, resolved, eof, req.Offset, 0, fi.Size())
		return
	}
	if err := protocol.WriteFull(s, content); err != nil {
		// The header is already sent; there is no second channel to
		// report on, so the receiver surfaces a short read instead.
		return
	}

	// This read finished a share, if it is the read that finishes one.
	//
	// A paired receiver resolving a share code is answered by this node, and
	// then reads the file over this protocol rather than taking the transfer
	// protocol at all. Nothing else reported that: serveShare never runs, so
	// the sender's session saw no progress and no completion, and `lantern
	// send` waited for an event that could never arrive.
	//
	// Correlated by peer, not by path. A peer that merely reads the same file
	// without ever presenting the code is not fetching the share, and must not
	// complete it.
	//
	// After the copy, never before. Reporting here used to happen above the
	// copy, so for any file under one chunk -- which is nearly all of them --
	// the sender claimed success, and deleted its share, before a single byte
	// had been written. A connection that failed mid-copy left the sender
	// reporting a transfer that never happened.
	n.maybeCompleteShareRead(remote, resolved, eof, req.Offset, length, fi.Size())
}

// resolveWritePath resolves a write destination under a write policy. It is
// deliberately stricter than the read resolver, and it differs in one
// important way: a write target usually does not exist yet, so it cannot be
// symlink-resolved whole. Instead the parent directory is resolved in full
// (which both proves containment and collapses any symlinked ancestor) and
// the base name is joined onto it. An existing symlink at the destination is
// refused outright rather than followed.
func resolveWritePath(pol WritePolicy, path string) (string, error) {
	if strings.TrimSpace(path) == "" {
		return "", errors.New("path must not be empty")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("resolve path: %w", err)
	}
	// Check the mode before anything else, so a device that has writes
	// switched off says so rather than blaming its roots.
	if pol.Mode == WriteDenied || pol.Mode == "" {
		return "", errors.New("writes are not permitted on this device; it must be started with write access enabled")
	}
	if pol.Mode != WriteSharedRoots {
		return "", fmt.Errorf("unknown write mode %q", pol.Mode)
	}

	// A relative destination is interpreted by the receiving device, not
	// against the sender's working directory: a bare filename lands in the
	// first writable root, which is what a caller passing "report.txt"
	// means. Absolute paths are honoured as given.
	if !filepath.IsAbs(path) {
		if len(pol.Roots) == 0 {
			return "", errors.New("no writable roots are configured on this device")
		}
		root, err := filepath.Abs(pol.Roots[0])
		if err != nil {
			return "", fmt.Errorf("resolve writable root: %w", err)
		}
		abs = filepath.Join(root, path)
	}
	base := filepath.Base(abs)
	if base == "." || base == ".." || base == string(os.PathSeparator) {
		return "", fmt.Errorf("path %q must name a file", path)
	}
	parent := filepath.Dir(abs)

	roots := pol.Roots
	if len(roots) == 0 {
		// No roots configured means no writable location. Falling back to
		// the read roots would silently widen the blast radius.
		return "", errors.New("no writable roots are configured on this device")
	}

	resolvedParent, err := resolveNewParent(roots, parent)
	if err != nil {
		// Name the roots, because with per-peer narrowing they are usually a
		// subset and the generic "outside shared dirs" reads like the device
		// is misconfigured rather than the peer being confined.
		return "", fmt.Errorf("%w; this peer may write only in: %s", err, strings.Join(roots, ", "))
	}
	dst := filepath.Join(resolvedParent, base)
	if fi, err := os.Lstat(dst); err == nil && fi.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("refusing to write through a symlink: %q", path)
	}
	return dst, nil
}

// writePerm holds the modes a push creates: one for missing parent
// directories, one for the stored file.
type writePerm struct {
	dir  os.FileMode
	file os.FileMode
}

// inheritedPerm derives the modes for a push destination from the nearest
// existing ancestor directory of dir.
//
// A push never widens access. If the shared root is 0700, created directories
// are 0700 and the stored file is 0600; if the root is 0755, they are 0755 and
// 0644. The file mode is the directory mode without the execute bits, which is
// the usual relationship between a directory and the files inside it.
//
// Nothing is forced on. If the nearest ancestor is not owner-writable, the
// derived directory is not writable either, so the push fails at the create
// with an ordinary permission error rather than succeeding by widening rights
// the operator deliberately removed. Owner-read is the only floor, so a file is
// never created that its own owner cannot read.
func inheritedPerm(dir string) (writePerm, error) {
	fi, err := nearestExistingDir(dir)
	if err != nil {
		return writePerm{}, err
	}
	base := fi.Mode().Perm()
	return writePerm{
		dir:  base,
		file: base&^0o111 | 0o400,
	}, nil
}

// nearestExistingDir walks up from dir to the closest ancestor that exists, and
// returns its FileInfo. It mirrors resolveNewParent's walk, so the permissions
// come from the same directory that proved containment.
func nearestExistingDir(dir string) (os.FileInfo, error) {
	probe := dir
	for {
		fi, err := os.Stat(probe)
		if err == nil {
			if !fi.IsDir() {
				return nil, fmt.Errorf("%s is not a directory", probe)
			}
			return fi, nil
		}
		if !os.IsNotExist(err) {
			return nil, fmt.Errorf("resolve path: %w", err)
		}
		parent := filepath.Dir(probe)
		if parent == probe {
			return nil, fmt.Errorf("no existing ancestor for %q", dir)
		}
		probe = parent
	}
}

// resolveNewParent resolves a destination directory that may not exist yet.
// It anchors on the nearest existing ancestor, proves that ancestor sits
// inside roots, and rejoins the remaining plain names. Callers must
// re-check the result after creating the missing directories, since an
// ancestor could be replaced with a symlink in between.
func resolveNewParent(roots []string, parent string) (string, error) {
	missing := 0
	probe := parent
	for {
		if _, err := os.Lstat(probe); err == nil {
			break
		} else if !os.IsNotExist(err) {
			return "", fmt.Errorf("resolve path: %w", err)
		}
		next := filepath.Dir(probe)
		if next == probe {
			return "", fmt.Errorf("no existing ancestor for %q", parent)
		}
		probe = next
		missing++
		if missing > 64 {
			return "", fmt.Errorf("path %q is nested too deeply", parent)
		}
	}
	resolved, err := resolveWithinRoots(roots, probe)
	if err != nil {
		return "", err
	}
	if missing == 0 {
		return resolved, nil
	}
	rel, err := filepath.Rel(probe, parent)
	if err != nil {
		return "", fmt.Errorf("resolve path: %w", err)
	}
	return filepath.Join(resolved, rel), nil
}

// fsWrite stores content that follows the request frame. The file is
// written to a sibling temp file and renamed into place, so a reader never
// observes a half-written destination and a failed transfer leaves the
// previous contents intact.
func (n *Node) fsWrite(s network.Stream, remote string, req FSRequest) {
	pol, err := n.grantWrite(remote)
	if err != nil {
		_ = protocol.WriteMetadata(s, fail(err.Error()))
		return
	}
	// Refuse before reading any content, and tell the sender so it does not
	// push a payload that was never going to be stored.
	reject := func(msg string) {
		_ = protocol.WriteMetadata(s, fail(msg))
	}

	policy := *pol
	if policy.Journal == nil {
		policy.Journal = n.RecoveryJournal()
	}
	pol = &policy
	if pol.Journal != nil {
		if _, err := pol.Journal.Recover(nil); err != nil {
			reject(fmt.Sprintf("directory recovery needs attention before new writes: %v", err))
			return
		}
	}

	// Windows resolves device names, treats ':' as the start of a stream, and
	// strips trailing dots and spaces, so a peer-supplied name can land
	// somewhere other than it says. Refuse on the platform that does that; the
	// same name is ordinary on Unix, where refusing it would break a push that
	// works.
	if runtime.GOOS == "windows" {
		if err := storage.CheckWindowsName(req.Path); err != nil {
			reject(err.Error())
			return
		}
	}

	resolved, err := resolveWritePath(*pol, req.Path)
	if err != nil {
		reject(err.Error())
		return
	}

	max := pol.MaxBytes
	if max <= 0 {
		max = DefaultMaxWriteBytes
	}
	if req.ContentLen < 0 {
		reject("content_len must not be negative")
		return
	}
	if req.ContentLen > max {
		reject(fmt.Sprintf("content_len %d exceeds the %d byte limit for this device", req.ContentLen, max))
		return
	}

	existing, err := os.Lstat(resolved)
	if err == nil {
		fi := existing
		// A file push needs a file-shaped destination; an archive expands into
		// a directory, so a directory is the right shape of thing to find
		// there. Either way a mismatched shape is refused rather than replaced,
		// because a peer should not be able to turn a file into a tree by
		// naming a path that happens to exist.
		if req.Unpack && !fi.IsDir() {
			reject("destination exists and is not a directory")
			return
		}
		if !req.Unpack && fi.IsDir() {
			reject("path is a directory")
			return
		}
		if !req.Overwrite {
			reject("destination exists; set overwrite to replace it")
			return
		}
	} else if !os.IsNotExist(err) {
		reject(err.Error())
		return
	}

	var candidate os.FileInfo
	if existing != nil && req.Overwrite && req.Delta && !req.Unpack && existing.Size() == req.ContentLen {
		candidate = repeatCandidate(existing)
	}

	// A peer that offers no digest cannot be verified, so its content is not
	// stored. This is the last pre-content refusal rather than the first: a peer
	// that is already ineligible for a write should hear why that is, and not be
	// told to upgrade instead.
	//
	// It also sits before MkdirAll and CreateTemp below, so a refused push leaves
	// nothing at all behind — not content, and not an empty directory tree
	// materialised inside a writable root on behalf of the peer being refused.
	if req.SHA256 == "" {
		reject(fmt.Sprintf("write requires the sender's digest (fs protocol v%d); this device refuses content it cannot verify, so upgrade the sending device", FSProtocolVersion))
		return
	}

	dir := filepath.Dir(resolved)
	// A confirmed identical file has no new permissions to inherit.
	if candidate != nil && s.Protocol() != treeProtocolID && useDelta(req.ContentLen) && n.confirmSame(s, remote, req, resolved, candidate, pol) {
		return
	}
	// A push takes its permissions from the directory it lands in, rather than
	// hardcoding a mode. An operator who chose 0700 for a shared root must not
	// get 0755 directories and 0644 files from a paired peer: the root stays
	// private today, and every push-created path becomes readable the moment
	// someone relaxes it. MkdirAll only applies the mode to directories it
	// actually creates, so an existing parent keeps its own.
	perm, err := inheritedPerm(dir)
	if err != nil {
		reject(err.Error())
		return
	}
	// A verified no-op only reads existing files. Avoid staging, creating
	// parents and opening the block cache. Any real write still runs the
	// parent creation and containment recheck below.
	tree := s.Protocol() == treeProtocolID
	deltaEnabled := req.Delta && useDelta(req.ContentLen) && (tree || !req.Unpack)
	if deltaEnabled && existing != nil && req.Overwrite {
		if tree && pol.Journal != nil && validTreeLength(req) && len(req.TreeSum) == 64 && req.ContentLen <= 20<<20 {
			roots := n.rootsFor(remote)
			path, err := resolveRequestedPath(roots, resolved)
			if err == nil && path == resolved && confirmTree(s, req, resolved, perm, pol, roots) {
				return
			}
		}
	}
	if err := os.MkdirAll(dir, perm.dir); err != nil {
		reject(err.Error())
		return
	}
	// Re-verify containment now that the parents exist: creating them was a
	// window in which an ancestor could have been swapped for a symlink.
	if recheck, err := resolveWritePath(*pol, req.Path); err != nil || recheck != resolved {
		reject(fmt.Sprintf("destination changed underneath the write; refusing (%v)", err))
		return
	}

	var cache *delta.Cache
	if deltaEnabled && pol.Journal != nil {
		state := filepath.Dir(filepath.Dir(pol.Journal.Path()))
		cache = delta.Open(state, remote, resolved)
		defer cache.Close()
	}
	if tree {
		check := false
		if existing != nil && cache != nil && req.Overwrite {
			path, err := resolveRequestedPath(n.rootsFor(remote), resolved)
			check = err == nil && path == resolved
		}
		receiveTree(s, req, resolved, perm, pol, cache, check)
		return
	}
	tmp, err := os.CreateTemp(dir, ".lantern-push-*")
	if err != nil {
		reject(err.Error())
		return
	}
	tmpPath := tmp.Name()
	// The staging file is removed unless it was renamed into place as the
	// destination. A directory push never renames it — the archive is expanded
	// and then has no further use — so the flag, not the success of the
	// transfer, is what decides whether it stays.
	renamed := false
	defer func() {
		tmp.Close()
		if !renamed {
			_ = os.Remove(tmpPath)
		}
	}()

	// Agree to receive before a single content byte moves, so a sender is
	// never asked to push a payload that was going to be refused anyway.
	compressed := req.Snappy && useCompression(req.ContentLen) && !req.Unpack
	seed := cache.Empty()
	if err := protocol.WriteMetadata(s, stamped(FSResponse{Ready: true, Snappy: compressed, Delta: cache != nil && !seed})); err != nil {
		return
	}

	hasher := sha256.New()
	var payload io.Reader = s
	if compressed {
		payload = &blockwire.Reader{R: s, Remaining: req.ContentLen, Tree: cache != nil && !seed}
	}
	var written int64
	var copyErr error
	dst := io.MultiWriter(tmp, hasher)
	if seed {
		written, copyErr = cache.SeedFile(payload, dst, req.ContentLen)
	} else if cache != nil {
		written, copyErr = cache.ReceiveFile(struct {
			io.Reader
			io.Writer
		}{payload, s}, dst, req.ContentLen)
	} else {
		written, copyErr = io.CopyN(dst, payload, req.ContentLen)
	}
	if copyErr != nil {
		reject(fmt.Sprintf("receive content: %v", copyErr))
		return
	}
	if written != req.ContentLen {
		reject(fmt.Sprintf("short content: got %d of %d bytes", written, req.ContentLen))
		return
	}

	// Verify while the bytes are still in the staging file.
	if got := hex.EncodeToString(hasher.Sum(nil)); !strings.EqualFold(got, req.SHA256) {
		// The staging file is removed by the deferred cleanup above, so a
		// mismatch leaves the destination exactly as it was.
		reject(fmt.Sprintf("digest mismatch: sender computed %s, arrived as %s; nothing was placed", req.SHA256, got))
		return
	}

	if err := tmp.Sync(); err != nil {
		_ = protocol.WriteMetadata(s, fail(err.Error()))
		return
	}
	if err := tmp.Close(); err != nil {
		_ = protocol.WriteMetadata(s, fail(err.Error()))
		return
	}
	if err := os.Chmod(tmpPath, perm.file); err != nil {
		_ = protocol.WriteMetadata(s, fail(err.Error()))
		return
	}

	// The existence check above is a courtesy, not the guarantee: between it
	// and the publish another writer can create the destination. A test uses
	// this point to reproduce that window.
	beforePlace(resolved)

	var resp FSResponse
	digestHex := hex.EncodeToString(hasher.Sum(nil))
	if req.Unpack {
		// The archive's digest was verified against the bytes that arrived, so
		// its contents are as trustworthy as a pushed file's. Expanding it is
		// the last thing that happens before the tree lands.
		//
		// The listing of the staged tree is captured here and sent in pages
		// below. Refusing a tree whose listing was too large meant a push that
		// had landed was answered with a failure, and a retry then met
		// "destination exists".
		var entries []FSEntry
		_, err := expandArchive(tmpPath, resolved, perm, req.Overwrite, pol, func(listed []FSEntry) error {
			entries = listed
			return nil
		})
		if err != nil {
			_ = protocol.WriteMetadata(s, fail(err.Error()))
			return
		}
		resp = stamped(FSResponse{Bytes: written, EOF: true, SHA256: digestHex})
		if err := writeReceipt(s, resp, entries); err != nil {
			return
		}
		return
	}

	err = pol.publish(func() error {
		if req.Overwrite {
			return storage.ReplaceStagedFile(tmpPath, resolved)
		}
		return storage.PublishFileIfAbsent(tmpPath, resolved)
	})
	if err != nil {
		if !req.Overwrite && errors.Is(err, os.ErrExist) {
			reject("destination exists; set overwrite to replace it")
		} else {
			reject(err.Error())
		}
		return
	}
	renamed = req.Overwrite
	fi, err := os.Stat(resolved)
	if err != nil {
		_ = protocol.WriteMetadata(s, fail(err.Error()))
		return
	}
	resp = stamped(FSResponse{Entry: entryFor(fi), Bytes: written, EOF: true, SHA256: digestHex})
	_ = protocol.WriteMetadata(s, resp)
}

// maxReceiptEntries bounds how many entries of a pushed tree are reported back.
// A tree larger than this still lands; the receipt is cut and flagged, because
// the answer to "did my push land?" is not worth streaming without limit.
const maxReceiptEntries = 65536

// receiptPageEntries is the starting size of one receipt frame. It is reduced
// further when a frame turns out not to fit, so very long names cannot push a
// page over the metadata cap.
const receiptPageEntries = 128

// writeReceipt sends the listing of a tree that just landed, splitting it across
// frames that each fit the metadata cap. Every frame but the last carries More
// so the sender keeps reading; a revision 3 sender reads the first frame and
// stops, which is no worse than the refusal it used to get.
func writeReceipt(s io.Writer, base FSResponse, entries []FSEntry) error {
	if len(entries) > maxReceiptEntries {
		entries = entries[:maxReceiptEntries]
		base.Truncated = true
	}
	base.Entries = nil
	if len(entries) == 0 {
		return protocol.WriteMetadata(s, base)
	}
	for i, page := 0, 1; ; page++ {
		end := i + receiptPageEntries
		if end > len(entries) {
			end = len(entries)
		}
		frame := base
		for {
			frame.Entries = entries[i:end]
			frame.More = end < len(entries) && page < maxReceiptPages
			frame.Truncated = base.Truncated || (!frame.More && end < len(entries))
			if protocol.CheckMetadata(frame) == nil {
				break
			}
			if end-i <= 1 {
				frame.Entries = nil
				frame.More = false
				frame.Truncated = true
				return protocol.WriteMetadata(s, frame)
			}
			end = i + (end-i)/2
		}
		if err := protocol.WriteMetadata(s, frame); err != nil {
			return err
		}
		if !frame.More {
			return nil
		}
		i = end
	}
}

// beforeRead runs between the containment check and the open of a read. It is
// a variable so a test can replace a path component with a symlink in that
// window. Nothing sets it outside tests.
var beforeRead = func(string) {}
var afterReadHash = func(string) {}

// beforePlace runs between the digest check and the publish. It is a variable
// so a test can create the destination in that window, which is the race an
// overwrite:false write has to survive. Nothing sets it outside tests.
var beforePlace = func(string) {}

// Isolated subprocess tests interrupt the final move after backup.
var publishExpandedTree = storage.PublishDirIfAbsent

// The receipt walk already lists parents before descendants. Reverse it to
// flush each directory after its children, without scanning the tree again.
func syncStagedDirectories(stage string, entries []FSEntry) error {
	for i := len(entries) - 1; i >= 0; i-- {
		if entries[i].IsDir {
			if err := storage.SyncDirectory(filepath.Join(stage, filepath.FromSlash(entries[i].Name))); err != nil {
				return err
			}
		}
	}
	if err := storage.SyncDirectory(stage); err != nil {
		return err
	}
	return storage.SyncDirectory(filepath.Dir(stage))
}

// expandArchive expands the verified archive at zipPath into the directory
// dest, and returns what landed.
//
// It expands into a sibling temporary directory and renames that into place,
// so the destination is either absent or complete: a reader never sees a
// half-expanded tree, and a failure removes the staging directory rather than
// leaving debris where the tree should be. The staging directory is a sibling
// so the final rename stays on one filesystem, which is what makes it atomic.
//
// confirm, when set, sees the staged listing before the destination is
// touched. A caller that has to answer with that listing uses it to prove the
// answer can be sent, so a reply that does not fit fails while nothing has
// been placed.
func expandArchive(zipPath, dest string, perm writePerm, overwrite bool, pol *WritePolicy, validateReceipt func([]FSEntry) error) ([]FSEntry, error) {
	return stageTree(dest, perm, overwrite, false, pol, validateReceipt, func(stage string, _ os.FileInfo) error {
		return storage.UnpackZip(zipPath, stage, storage.ExtractPerm{Dir: perm.dir, File: perm.file})
	})
}

// Both transports share the same staging, receipt, publication and recovery rules.
func stageTree(dest string, perm writePerm, overwrite, reuse bool, pol *WritePolicy, validateReceipt func([]FSEntry) error, populate func(string, os.FileInfo) error) ([]FSEntry, error) {
	dir := filepath.Dir(dest)

	before, err := os.Lstat(dest)
	if err == nil && (!overwrite || !before.IsDir()) {
		return nil, fmt.Errorf("destination exists and cannot be replaced")
	}
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}

	if before != nil {
		// On Windows, SameFile can look up an Lstat result's identity by
		// path on first use. Capture it through a handle before staging,
		// so a later rename cannot change which directory we compare.
		dirHandle, err := os.Open(dest)
		if err != nil {
			return nil, err
		}
		opened, err := dirHandle.Stat()
		_ = dirHandle.Close()
		if err != nil {
			return nil, err
		}
		if !opened.IsDir() || !os.SameFile(before, opened) {
			return nil, fmt.Errorf("destination %s changed before the push was staged; retry", dest)
		}
		before = opened
	}

	stage, err := os.MkdirTemp(dir, replacementStagePrefix+"*")
	if err != nil {
		return nil, fmt.Errorf("stage expansion: %w", err)
	}
	// Everything the expansion created lives under stage; remove it on any
	// failure, whether the failure is the extraction or the rename.
	done := false
	defer func() {
		if !done {
			_ = os.Chmod(stage, perm.dir)
			_ = os.RemoveAll(stage)
		}
	}()

	if err := os.Chmod(stage, perm.dir); err != nil {
		return nil, err
	}
	if err := populate(stage, before); err != nil {
		return nil, err
	}

	// List the staging tree before changing the destination, so a failed
	// listing leaves an existing tree in place.
	entries, err := listTree(stage)
	if err != nil {
		return nil, err
	}

	if err := validateReceipt(entries); err != nil {
		return nil, err
	}
	if err := syncStagedDirectories(stage, entries); err != nil {
		return nil, fmt.Errorf("sync expanded tree: %w", err)
	}

	err = pol.publish(func() error {
		replacementMu.Lock()
		defer replacementMu.Unlock()

		current, err := os.Lstat(dest)
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		if (before == nil) != (current == nil) || (before != nil && !os.SameFile(before, current)) {
			return fmt.Errorf("destination %s changed while the push was staged; retry", dest)
		}
		if before == nil {
			if err := publishExpandedTree(stage, dest); err != nil {
				return fmt.Errorf("place expanded tree: %w", err)
			}
			done = true
			return storage.SyncDirectory(dir)
		}

		journal := pol.Journal
		if journal == nil {
			return fmt.Errorf("cannot replace directory %s: no recovery journal is configured", dest)
		}
		replaced, err := os.MkdirTemp(dir, replacementBackupPrefix+"*")
		if err != nil {
			return err
		}
		if err := os.Remove(replaced); err != nil {
			return err
		}

		original, err := identifyTree(dest)
		if err != nil {
			return fmt.Errorf("identify destination before replacement: %w", err)
		}
		afterOriginal, err := os.Lstat(dest)
		if err != nil {
			return fmt.Errorf("destination %s changed while replacement was prepared: %w", dest, err)
		}
		if !afterOriginal.IsDir() || !os.SameFile(before, afterOriginal) {
			return fmt.Errorf("destination %s changed while replacement was prepared; retry", dest)
		}
		staged, err := identifyTree(stage)
		if err != nil {
			return fmt.Errorf("identify staged tree: %w", err)
		}
		// A complete match includes paths, modes, file contents and empty
		// directories. Return real destination metadata and discard the
		// private stage instead of journaling a redundant replacement.
		if reuse && original.Digest == staged.Digest && original.Entries == staged.Entries && original.Bytes == staged.Bytes {
			entries, err = listTree(dest)
			if err != nil {
				return err
			}
			return requireTreeIdentity(dest, original)
		}
		roots, err := normalizeRecoveryRoots(pol.Roots)
		if err != nil {
			return err
		}
		id, err := journal.record(recoveryEntry{
			Dest:     dest,
			Backup:   replaced,
			Stage:    stage,
			Roots:    roots,
			Original: original,
			Staged:   staged,
		})
		if err != nil {
			return fmt.Errorf("record directory replacement: %w", err)
		}

		if err := storage.PublishDirIfAbsent(dest, replaced); err != nil {
			if forgetErr := journal.forget(id); forgetErr != nil {
				return fmt.Errorf("replace destination: %w; recovery journal %s could not be updated: %v", err, journal.Path(), forgetErr)
			}
			return fmt.Errorf("replace destination: %w", err)
		}
		// A writer can swap the destination between Lstat and Rename.
		// Check the object actually moved before allowing its removal.
		moved, movedErr := os.Lstat(replaced)
		if movedErr != nil || !os.SameFile(before, moved) {
			cause := fmt.Errorf("destination %s changed during replacement; retry", dest)
			if movedErr != nil {
				cause = fmt.Errorf("destination %s changed during replacement; retry: %v", dest, movedErr)
			}
			if restoreErr := storage.PublishDirIfAbsent(replaced, dest); restoreErr != nil {
				return fmt.Errorf("%w; the previous tree remains at %s: %v; recovery journal %s retained", cause, replaced, restoreErr, journal.Path())
			}
			if forgetErr := journal.forget(id); forgetErr != nil {
				return fmt.Errorf("%w; restored the displaced tree but recovery journal %s could not be updated: %v", cause, journal.Path(), forgetErr)
			}
			return cause
		}
		if err := requireTreeIdentity(replaced, original); err != nil {
			return fmt.Errorf("previous tree at %s changed after being moved aside: %w; recovery journal %s retained", replaced, err, journal.Path())
		}

		restoreOriginal := func(cause error) error {
			if err := storage.PublishDirIfAbsent(replaced, dest); err != nil {
				return fmt.Errorf("%w; the previous tree remains at %s: %v; recovery journal %s retained", cause, replaced, err, journal.Path())
			}
			if err := requireTreeIdentity(dest, original); err != nil {
				return fmt.Errorf("%w; restored original at %s could not be verified: %v; recovery journal %s retained", cause, dest, err, journal.Path())
			}
			if err := journal.forget(id); err != nil {
				return fmt.Errorf("%w; original tree was restored but recovery journal %s could not be updated: %v", cause, journal.Path(), err)
			}
			return cause
		}

		if err := journal.syncDir(dir); err != nil {
			return restoreOriginal(fmt.Errorf("sync original backup: %w", err))
		}
		if err := publishExpandedTree(stage, dest); err != nil {
			return restoreOriginal(fmt.Errorf("place expanded tree: %w", err))
		}
		done = true
		if err := journal.syncDir(dir); err != nil {
			return fmt.Errorf("sync replacement at %s: %w; backup and journal retained", dest, err)
		}

		if err := requireTreeIdentity(dest, staged); err != nil {
			return fmt.Errorf("published tree at %s changed while it was placed: %w; previous tree remains at %s; recovery journal %s retained",
				dest, err, replaced, journal.Path())
		}
		if err := requireTreeIdentity(replaced, original); err != nil {
			return fmt.Errorf("previous tree at %s changed before cleanup: %w; recovery journal %s retained",
				replaced, err, journal.Path())
		}
		if err := os.RemoveAll(replaced); err != nil {
			return fmt.Errorf("completed replacement at %s but the previous tree %s could not be removed: %w; recovery journal %s retained",
				dest, replaced, err, journal.Path())
		}
		if err := journal.forget(id); err != nil {
			return fmt.Errorf("directory replacement at %s completed but recovery journal %s could not be updated: %w",
				dest, journal.Path(), err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	// Only actual publication transfers ownership of the stage.
	return entries, nil
}

// listTree describes the tree under root, relative to it. It is a variable so a
// test can fail the walk and prove that a tree which cannot be described is not
// placed.
var listTree = walkTree

// walkTree walks the directory a push just created and describes each entry.
// It is bounded by the extraction caps, so the walk cannot run away.
func walkTree(root string) ([]FSEntry, error) {
	var entries []FSEntry
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == root {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		entries = append(entries, FSEntry{
			Name:    filepath.ToSlash(rel),
			Size:    fi.Size(),
			IsDir:   fi.IsDir(),
			ModTime: fi.ModTime().UTC().Format(time.RFC3339),
		})
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("list expanded tree: %w", err)
	}
	return entries, nil
}

// WriteFS stores content at path on pi. It is the client half of OpWrite and
// is the only way a peer can change another device's filesystem, so the
// remote's policy has the final say on whether it lands.
func (n *Node) WriteFS(ctx context.Context, pi peer.AddrInfo, path string, content []byte, overwrite bool) (FSEntry, string, error) {
	entry, _, digest, _, err := n.writeFS(ctx, pi, path, content, overwrite, false)
	return entry, digest, err
}

// WriteDirFS pushes a zip archive that pi expands into a directory at path,
// returning the entries that landed and the digest of the archive as sent.
//
// The content is still delivered as one verified write, so a push of a
// directory carries exactly the safety properties of a push of a file: the
// remote resolves the destination under its own write policy, refuses to
// replace without overwrite, verifies the digest before expanding, and stages
// the tree before renaming it into place. What is new is only that the result
// is a directory, so a single write can create many paths — which is why the
// destination must already be inside a writable root and why nothing is
// expanded until the digest has been checked.
func (n *Node) WriteDirFS(ctx context.Context, pi peer.AddrInfo, path string, archive []byte, overwrite bool) ([]FSEntry, string, bool, error) {
	_, entries, digest, truncated, err := n.writeFS(ctx, pi, path, archive, overwrite, true)
	return entries, digest, truncated, err
}

func (n *Node) writeFS(ctx context.Context, pi peer.AddrInfo, path string, content []byte, overwrite, unpack bool) (FSEntry, []FSEntry, string, bool, error) {
	sum := sha256.Sum256(content)
	return n.writeStreamFS(ctx, pi, path, int64(len(content)), hex.EncodeToString(sum[:]), bytes.NewReader(content), overwrite, unpack)
}

// WriteStreamFS stores size bytes read from body at path on pi, verifying it
// against digest. It is the streaming form of WriteFS: a push hashes its
// source once and sends it from disk, so the memory a push needs does not grow
// with the file.
//
// The digest travels with the request because the receiver verifies the bytes
// before it places anything, so it has to be known before the first byte is
// sent. A caller that cannot produce it up front can still buffer, but nothing
// in the daemon does.
func (n *Node) WriteStreamFS(ctx context.Context, pi peer.AddrInfo, path string, size int64, digest string, body io.Reader, overwrite bool) (FSEntry, string, error) {
	entry, _, sum, _, err := n.writeStreamFS(ctx, pi, path, size, digest, body, overwrite, false)
	return entry, sum, err
}

// WriteStreamDirFS is WriteStreamFS for a zip archive that pi expands into a
// directory at path.
func (n *Node) WriteStreamDirFS(ctx context.Context, pi peer.AddrInfo, path string, size int64, digest string, body io.Reader, overwrite bool) ([]FSEntry, string, bool, error) {
	_, entries, sum, truncated, err := n.writeStreamFS(ctx, pi, path, size, digest, body, overwrite, true)
	return entries, sum, truncated, err
}

func (n *Node) writeStreamFS(ctx context.Context, pi peer.AddrInfo, path string, size int64, digest string, body io.Reader, overwrite, unpack bool) (FSEntry, []FSEntry, string, bool, error) {
	if size < 0 {
		return FSEntry{}, nil, "", false, fmt.Errorf("content length %d must not be negative", size)
	}
	// A receiver refuses content it cannot verify, so refuse here rather than
	// open a stream that can only end in that refusal.
	if digest == "" {
		return FSEntry{}, nil, "", false, errors.New("a streamed write needs the digest of the content")
	}

	raw, err := n.openFSStream(ctx, pi)
	if err != nil {
		return FSEntry{}, nil, "", false, err
	}
	defer raw.Close()
	stop := context.AfterFunc(ctx, func() { _ = raw.Reset() })
	defer stop()
	s := idleStream{Stream: raw, timeout: fsiOTimeout}

	req := FSRequest{
		Op:         OpWrite,
		Snappy:     !unpack && useCompression(size),
		Delta:      !unpack && useDelta(size),
		Path:       path,
		PathB64:    protocol.Base64Of(path),
		ContentLen: size,
		Overwrite:  overwrite,
		Unpack:     unpack,
		SHA256:     digest,
	}
	if err := protocol.WriteMetadata(s, req); err != nil {
		return FSEntry{}, nil, "", false, fmt.Errorf("send request: %w", err)
	}
	// The remote refuses before reading content when policy, overwrite, or
	// the size cap says no, so send the body only once it has agreed.
	var ack FSResponse
	if err := protocol.ReadMetadata(s, &ack); err != nil {
		return FSEntry{}, nil, "", false, fmt.Errorf("read write acknowledgement: %w", err)
	}
	if ack.Error != "" {
		return FSEntry{}, nil, "", false, fmt.Errorf("remote: %s", ack.Error)
	}
	if !ack.Ready {
		return FSEntry{}, nil, "", false, errors.New("remote did not accept the write")
	}

	// Copy in bounded chunks, resetting the deadline before each write. A
	// single Write carrying the whole file blocks inside the transport and
	// never gives the idle wrapper a chance to refresh the deadline, so a
	// slow but healthy receiver would still time out here.
	var payload io.Writer = s
	if ack.Snappy {
		if !req.Snappy {
			return FSEntry{}, nil, "", false, errors.New("unexpected compressed upload")
		}
		payload = &blockwire.Writer{W: s}
	}
	var sent int64
	switch {
	case ack.Same:
		if !req.Delta || !overwrite || !ack.Delta {
			return FSEntry{}, nil, "", false, errors.New("unexpected unchanged upload")
		}
		sent = size
		delta.Stats{Total: size}.Trace()
	case ack.Delta:
		if !req.Delta {
			return FSEntry{}, nil, "", false, errors.New("unexpected delta upload")
		}
		var stats delta.Stats
		sent, err = stats.SendFile(struct {
			io.Reader
			io.Writer
		}{s, payload}, body, size)
		stats.Trace()
	default:
		sent, err = io.CopyBuffer(payload, io.LimitReader(body, size), make([]byte, fsContentChunk))
		if req.Delta {
			delta.Stats{Total: size, Sent: sent}.Trace()
		}
	}
	if err != nil {
		return FSEntry{}, nil, "", false, fmt.Errorf("send content: %w", err)
	}
	if sent != size {
		return FSEntry{}, nil, "", false, fmt.Errorf("the source ended after %d of the %d bytes the request promised", sent, size)
	}

	resp, err := readReceipt(s)
	if err != nil {
		return FSEntry{}, nil, "", false, err
	}
	var entry FSEntry
	if resp.Entry != nil {
		if err := resp.Entry.restoreName(); err != nil {
			return FSEntry{}, nil, "", false, fmt.Errorf("remote entry: %w", err)
		}
		entry = *resp.Entry
	}
	return entry, resp.Entries, resp.SHA256, resp.Truncated, nil
}

// maxReceiptPages bounds how many frames a sender will read for one answer. The
// writer uses the same limit, including when pages shrink to fit long paths.
const maxReceiptPages = maxReceiptEntries/receiptPageEntries + 8

// readReceipt reads one answer frame, following More until the listing is
// complete. Frames after the first only carry entries; the entry, digest and
// flags come from the first.
func readReceipt(s io.Reader) (FSResponse, error) {
	var all FSResponse
	for page := 0; ; page++ {
		if page >= maxReceiptPages {
			return all, fmt.Errorf("the receiver sent more than %d receipt frames", maxReceiptPages)
		}
		var frame FSResponse
		if err := protocol.ReadMetadata(s, &frame); err != nil {
			return all, fmt.Errorf("push unconfirmed. The receiver may have saved the data. Check the destination before retrying. Could not read the full receipt: %w", err)
		}
		if frame.Error != "" {
			return all, fmt.Errorf("remote: %s", frame.Error)
		}
		if page == 0 {
			all = frame
			all.Entries = nil
		}
		all.Entries = append(all.Entries, frame.Entries...)
		all.Truncated = all.Truncated || frame.Truncated
		if !frame.More {
			return all, nil
		}
	}
}

// openFSStream limits connection setup. The caller controls the lifetime of
// the open stream, with idle deadlines applying to individual reads and writes.
func (n *Node) openFSStream(ctx context.Context, pi peer.AddrInfo) (network.Stream, error) {
	setup, cancel := context.WithTimeout(ctx, fsiOTimeout)
	defer cancel()
	stream, err := n.openPeerPayload(setup, pi, FSProtocolID)
	if err != nil {
		return nil, fmt.Errorf("open stream: %w", err)
	}
	return stream, nil
}

// FSResult is the answer to one filesystem operation. Data carries the content
// of an OpRead; SHA256 is the serving device's digest of exactly those bytes,
// so the caller can verify them before it uses or places them. SHA256 is empty
// on operations that serve no content, and on a peer too old to send one.
type FSResult struct {
	Entries []FSEntry
	Entry   *FSEntry
	Data    []byte
	EOF     bool
	SHA256  string

	FileSHA256 string
}

// ReadFS runs one filesystem op against pi and returns its parts. It is
// ReadFSResult with the digest dropped, for callers that only need the
// content.
func (n *Node) ReadFS(ctx context.Context, pi peer.AddrInfo, req FSRequest) ([]FSEntry, *FSEntry, []byte, bool, error) {
	res, err := n.ReadFSResult(ctx, pi, req)
	return res.Entries, res.Entry, res.Data, res.EOF, err
}

// ReadFSResult runs one filesystem op against pi, keeping the serving device's
// digest of any content it sent. It is the client half and the only entry
// point callers outside this package need.
func (n *Node) ReadFSResult(ctx context.Context, pi peer.AddrInfo, req FSRequest) (FSResult, error) {
	raw, err := n.openFSStream(ctx, pi)
	if err != nil {
		return FSResult{}, err
	}
	defer raw.Close()
	stop := context.AfterFunc(ctx, func() { _ = raw.Reset() })
	defer stop()
	s := idleStream{Stream: raw, timeout: fsiOTimeout}
	// Fill the base64 companion here rather than trusting the caller. Callers
	// live in another package and cannot reach the setter, and a path that
	// loses a byte here is lost for the whole transfer.
	req.setPath(req.Path)
	if err := protocol.WriteMetadata(s, req); err != nil {
		return FSResult{}, fmt.Errorf("send request: %w", err)
	}
	var resp FSResponse
	if err := protocol.ReadMetadata(s, &resp); err != nil {
		return FSResult{}, fmt.Errorf("read response: %w", err)
	}
	if resp.Error != "" {
		return FSResult{}, fmt.Errorf("remote: %s", resp.Error)
	}
	// Names the serving device could not put in JSON arrive in NameB64.
	// Restore them, or a listing hands back a name the asking device cannot
	// ask for again. A companion that does not decode is an error rather than
	// a silent fall back to the plain name: the sender set it precisely
	// because the plain one was not faithful, so trusting it would resolve
	// against a path the sender never meant.
	for i := range resp.Entries {
		if err := resp.Entries[i].restoreName(); err != nil {
			return FSResult{}, fmt.Errorf("remote entry %d: %w", i, err)
		}
	}
	if resp.Entry != nil {
		if err := resp.Entry.restoreName(); err != nil {
			return FSResult{}, fmt.Errorf("remote entry: %w", err)
		}
	}
	out := FSResult{
		Entries:    resp.Entries,
		Entry:      resp.Entry,
		EOF:        resp.EOF,
		SHA256:     resp.SHA256,
		FileSHA256: resp.FileSHA256,
	}
	if resp.Bytes == 0 {
		return out, nil
	}
	// The serving side clamps its own response, but that is its promise, not
	// an invariant of this stream. A peer is free to answer with any int64 it
	// likes, and a negative value would panic inside make while a huge one
	// would be allocated on the peer's say-so. Validate before allocating.
	if resp.Bytes < 0 || resp.Bytes > MaxReadLength {
		return FSResult{}, fmt.Errorf("remote: implausible content length %d (max %d)", resp.Bytes, MaxReadLength)
	}
	data := make([]byte, resp.Bytes)
	if _, err := io.ReadFull(s, data); err != nil {
		return FSResult{}, fmt.Errorf("read content: %w", err)
	}
	out.Data = data
	return out, nil
}
