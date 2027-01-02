package p2p

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/shx-dow/lantern-go/internal/paths"
	"github.com/shx-dow/lantern-go/internal/protocol"
)

// ListProtocolID is the libp2p stream protocol for remote file listings.
// It is separate from the transfer protocol so listings stay small,
// read-only, and gated by pairing without touching share codes.
//
// Released alpha clients use this stream for remote-files. Keep the listener
// while those clients can connect. A replacement also needs to preserve full
// shared-root paths, since filesystem listings return only the final component.
const ListProtocolID = "/lantern/list/1.0.0"

// ListEntry describes one file or directory in a listing. Both protocols
// use the same fields, but ListEntry keeps its own Go type for callers.
type ListEntry FSEntry

// ListRequest asks for one level of dir ("": list the shared roots).
type ListRequest struct {
	Dir string `json:"dir,omitempty"`
	// DirB64 carries Dir when it is not valid UTF-8. Empty otherwise, so the
	// ordinary case costs nothing on the wire.
	DirB64 string `json:"dir_b64,omitempty"`
}

// ListResponse carries the listing or an error string.
type ListResponse struct {
	Files []ListEntry `json:"files,omitempty"`
	Error string      `json:"error,omitempty"`
}

const (
	maxListEntries = 1000
	listIOTimeout  = 15 * time.Second
)

// ReadRoots resolves the shared roots one peer may read. It is consulted on
// every read and every listing, so what a peer can reach may differ per peer
// and change without a restart.
//
// Returning an empty list refuses the peer. That is how a device paired but
// granted no read access is expressed, and it is why this returns roots rather
// than a bool: "may read" and "may read these" are not the same question.
//
// A nil resolver denies everyone.
func (n *Node) SetReadAccess(resolve ReadRoots) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.readRoots = resolve
}

// ReadRoots resolves the shared roots one peer may read.
type ReadRoots func(peerID string) []string

// trustConfigured reports whether a pairing resolver has been installed at all.
//
// It separates two states that rootsFor deliberately conflates: a node that has
// no trust store, and a node that has one and has decided this peer may read
// nothing. Both return an empty result from rootsFor, but only the first means
// the node cannot authorise anything. Writes gate on this rather than on the
// length of the read roots, so a device configured with writable roots and no
// shared roots can still accept a push.
func (n *Node) trustConfigured() bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.readRoots != nil
}

// rootsFor is the single read gate for both the fs and the list handlers.
func (n *Node) rootsFor(peerID string) []string {
	n.mu.Lock()
	resolve := n.readRoots
	n.mu.Unlock()
	if resolve == nil {
		return nil
	}
	return resolve(peerID)
}

// WritePolicy decides whether a paired peer may write, and where.
//
// Mode is one of the Write* constants. Roots bounds the destinations: a
// write must land inside one of them, exactly as reads are bounded. A nil
// policy denies every write, which is the default for a node that never
// calls SetWritePolicy.
type WritePolicy struct {
	// Mode is WriteDenied or WriteSharedRoots. There is deliberately no mode
	// that widens a destination beyond Roots: a paired device's write standing
	// is always the operator's Roots, narrowed per peer, never something more.
	Mode string
	// Roots bounds destination paths.
	Roots []string
	// MaxBytes caps one write. Zero means DefaultMaxWriteBytes.
	MaxBytes int64
	// Publish coordinates final placement with permission changes.
	// Static policies can leave it nil.
	Publish func(place func() error) error
	// Journal records directory replacements before the old tree is moved.
	// When nil, a node's journal is used; directory replacement requires one.
	Journal *RecoveryJournal
}

func (p *WritePolicy) publish(place func() error) error {
	if p.Publish == nil {
		return place()
	}
	return p.Publish(place)
}

// Write modes for SetWriteAccess.
const (
	// WriteDenied refuses every write. The default.
	WriteDenied = "denied"
	// WriteSharedRoots allows writes confined to Roots.
	WriteSharedRoots = "shared-roots"
)

// DefaultMaxWriteBytes caps one push when a policy does not set its own.
const DefaultMaxWriteBytes = 512 * 1024 * 1024

// WriteGrant resolves what one peer may write on this device. It is consulted
// on every OpWrite, so the answer may differ per peer and may change without a
// restart.
//
// Returning an error refuses the write and reports that message to the sender.
// Returning a nil policy also refuses, so a grant that only handles the peers
// it knows about denies everyone else.
type WriteGrant func(peerID string) (*WritePolicy, error)

// SetWriteAccess installs the per-peer write decision.
//
// A node that never calls this serves no writes at all, which is the default
// and the only safe one. There is deliberately no setter for a single
// node-wide policy that grants everyone: that shape is what made one careless
// pairing as good as a deliberate one.
func (n *Node) SetWriteAccess(grant WriteGrant) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.writeGrant = grant
}

// grantWrite resolves the write policy for peerID. The default refuses every
// write, so a node without an explicit grant is read-only.
func (n *Node) grantWrite(peerID string) (*WritePolicy, error) {
	n.mu.Lock()
	grant := n.writeGrant
	n.mu.Unlock()
	if grant == nil {
		return nil, ErrWritesNotPermitted
	}
	pol, err := grant(peerID)
	if err != nil {
		return nil, err
	}
	if pol == nil {
		return nil, ErrWritesNotPermitted
	}
	return pol, nil
}

// ErrWritesNotPermitted is the refusal for a device that has not enabled
// writes at all. Agents and tests match on this wording, so it is stable.
var ErrWritesNotPermitted = errors.New("writes are not permitted on this device; it must be started with write access enabled")

// RegisterListHandler installs the list stream handler (idempotent).
func (n *Node) RegisterListHandler() {
	n.listOnce.Do(func() {
		n.Host.SetStreamHandler(ListProtocolID, n.serveList)
	})
}

func (n *Node) serveList(s network.Stream) {
	if rejectLimitedPayload(s) {
		return
	}
	defer s.Close()
	remote := s.Conn().RemotePeer().String()

	roots := n.rootsFor(remote)
	if len(roots) == 0 {
		_ = protocol.WriteMetadata(s, ListResponse{Error: "not paired for read access"})
		return
	}

	if err := s.SetDeadline(time.Now().Add(listIOTimeout)); err != nil {
		return
	}
	var req ListRequest
	if err := protocol.ReadMetadata(s, &req); err != nil {
		_ = protocol.WriteMetadata(s, ListResponse{Error: "bad request"})
		return
	}
	// A directory name JSON could not carry arrives in DirB64. A companion that
	// does not decode is reported rather than ignored: ignoring it would list
	// the shared roots, answering a different question than the one asked.
	restored, err := protocol.FromBase64(req.Dir, req.DirB64, "dir_b64")
	if err != nil {
		_ = protocol.WriteMetadata(s, ListResponse{Error: fmt.Sprintf("bad request: %v", err)})
		return
	}
	req.Dir = restored
	files, err := listRootsLocal(roots, req.Dir)
	if err != nil {
		_ = protocol.WriteMetadata(s, ListResponse{Error: err.Error()})
		return
	}
	_ = protocol.WriteMetadata(s, ListResponse{Files: files})
}

// ListRemote dials pi and returns one level of dir ("": remote roots).
func (n *Node) ListRemote(ctx context.Context, pi peer.AddrInfo, dir string) ([]ListEntry, error) {
	ctx, cancel := context.WithTimeout(ctx, listIOTimeout)
	defer cancel()
	if err := n.Host.Connect(ctx, pi); err != nil {
		return nil, fmt.Errorf("connect: %w", err)
	}
	s, err := n.openPayloadStream(ctx, pi.ID, ListProtocolID)
	if err != nil {
		return nil, fmt.Errorf("open stream: %w", err)
	}
	defer s.Close()
	if err := s.SetDeadline(time.Now().Add(listIOTimeout)); err != nil {
		return nil, err
	}
	if err := protocol.WriteMetadata(s, ListRequest{Dir: dir, DirB64: protocol.Base64Of(dir)}); err != nil {
		return nil, fmt.Errorf("send request: %w", err)
	}
	var resp ListResponse
	if err := protocol.ReadMetadata(s, &resp); err != nil {
		return nil, fmt.Errorf("read response: %w", err)
	}
	if resp.Error != "" {
		return nil, fmt.Errorf("remote: %s", resp.Error)
	}
	for i := range resp.Files {
		if err := (*FSEntry)(&resp.Files[i]).restoreName(); err != nil {
			return nil, fmt.Errorf("remote file %d: %w", i, err)
		}
	}
	return resp.Files, nil
}

func listRootsLocal(roots []string, dir string) ([]ListEntry, error) {
	clean := filepath.Clean(strings.TrimSpace(dir))
	if clean == "." {
		out := make([]ListEntry, 0, len(roots))
		for _, r := range roots {
			abs, err := filepath.Abs(r)
			if err != nil {
				continue
			}
			fi, err := os.Stat(abs)
			if err != nil {
				continue
			}
			var le FSEntry
			le.setName(abs)
			le.ModTime, le.IsDir = fi.ModTime().UTC().Format(time.RFC3339), fi.IsDir()
			out = append(out, ListEntry(le))
		}
		sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
		return out, nil
	}
	resolved, err := resolveRequestedPath(roots, clean)
	if err != nil {
		return nil, err
	}
	// Listing through the shared root keeps both the names and their metadata
	// from being redirected by a component swapped for a symlink.
	ents, err := readDirRooted(roots, resolved)
	if err != nil {
		return nil, fmt.Errorf("read dir: %w", err)
	}
	out := make([]ListEntry, 0, len(ents))
	for _, fi := range ents {
		if len(out) >= maxListEntries {
			break
		}
		var le FSEntry
		le.setName(fi.Name())
		le.Size, le.ModTime, le.IsDir = fi.Size(), fi.ModTime().UTC().Format(time.RFC3339), fi.IsDir()
		out = append(out, ListEntry(le))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// resolveRequestedPath resolves one path a peer asked for over the wire.
//
// An absolute path must sit inside a shared root. A relative path is resolved
// inside the shared roots, never against this process's working directory: a
// peer asking for "notes.md" means a file the device shares, not a file beside
// the daemon. Resolving against the cwd made browsing depend on where the
// operator happened to start the daemon, and it made the names a listing
// showed unusable unless copied as absolute paths.
//
// A bare name that matches a shared root's own name addresses that root, so
// the name in a root listing works as typed. When more than one root holds the
// requested name, the path is ambiguous and refused rather than guessed.
//
// Containment is still decided by resolveWithinRoots, so this adds a name
// resolution step and no new way out of the roots.
func resolveRequestedPath(roots []string, path string) (string, error) {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return "", fmt.Errorf("path is required")
	}
	if filepath.IsAbs(trimmed) {
		return resolveWithinRoots(roots, trimmed)
	}
	rel := filepath.Clean(trimmed)
	if rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return "", fmt.Errorf("path %q must name a file or directory inside a shared dir", path)
	}

	var candidates []string
	seen := make(map[string]bool)
	add := func(candidate string) {
		resolved, err := resolveWithinRoots(roots, candidate)
		if err != nil || seen[resolved] {
			return
		}
		seen[resolved] = true
		candidates = append(candidates, resolved)
	}
	for _, root := range roots {
		if filepath.Base(filepath.Clean(root)) == rel {
			add(root)
		}
	}
	for _, root := range roots {
		add(filepath.Join(root, rel))
	}

	switch len(candidates) {
	case 0:
		return "", fmt.Errorf("path %q is not in any shared dir on this device", path)
	case 1:
		return candidates[0], nil
	default:
		return "", fmt.Errorf("path %q is ambiguous: it exists at %s; use the full path",
			path, strings.Join(candidates, " and "))
	}
}

// resolveWithinRoots canonicalizes path (absolute + symlinks evaluated)
// and confirms it sits inside one of roots. Every filesystem operation the
// node serves goes through here, so a shared root is a hard boundary that
// neither a listing nor a read can step outside of.
func resolveWithinRoots(roots []string, path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("resolve path: %w", err)
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", fmt.Errorf("resolve path: %w", err)
	}
	for _, r := range roots {
		rabs, err := filepath.Abs(r)
		if err != nil {
			continue
		}
		// A direct child write resolves its parent, often the root itself.
		if rabs == abs {
			return resolved, nil
		}
		rres, err := filepath.EvalSymlinks(rabs)
		if err != nil {
			// Unresolvable root (missing dir): compare against abs path.
			rres = rabs
		}
		if pathWithin(resolved, rres) {
			return resolved, nil
		}
	}
	return "", fmt.Errorf("path %q is outside shared dirs", path)
}

// pathWithin reports whether path is root itself or sits beneath it. Case is
// decided per component by the filesystem that holds that component, so a
// mount boundary inside the path cannot make a sibling look like a descendant.
// This is a security boundary, so it asks the filesystem rather than the
// operating system.
func pathWithin(path, root string) bool {
	return paths.Within(path, root)
}
