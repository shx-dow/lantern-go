package p2p

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	lp "github.com/libp2p/go-libp2p/core/protocol"
	ms "github.com/multiformats/go-multistream"
	"github.com/shx-dow/lantern-go/internal/blockwire"
	"github.com/shx-dow/lantern-go/internal/delta"
	"github.com/shx-dow/lantern-go/internal/protocol"
	"github.com/shx-dow/lantern-go/internal/storage"
	"github.com/shx-dow/lantern-go/internal/treewire"
)

const treeProtocolID = "/lantern/tree/1.0.0"

func validTreeLength(req FSRequest) bool {
	return req.Length >= 1 && req.Length <= treewire.MaxManifest && req.Length <= req.ContentLen && req.ContentLen <= storage.MaxExtractBytes
}

func receiveTree(s network.Stream, req FSRequest, dest string, perm writePerm, pol *WritePolicy, cache *delta.Cache, check bool) {
	if !validTreeLength(req) {
		_ = protocol.WriteMetadata(s, fail("invalid tree length"))
		return
	}
	var sum string
	var matched []FSEntry
	var commitErr error
	same := errors.New("verified existing tree")
	seed := cache.Empty()
	entries, err := stageTree(dest, perm, req.Overwrite, cache != nil, pol, func([]FSEntry) error { return nil }, func(stage string, before os.FileInfo) error {
		compressed := req.Snappy && useCompression(req.ContentLen)
		if err := protocol.WriteMetadata(s, stamped(FSResponse{Ready: true, Snappy: compressed, Delta: cache != nil && !seed})); err != nil {
			return err
		}
		var err error
		var body io.ReadWriter = s
		if compressed {
			body = struct {
				io.Reader
				io.Writer
			}{&blockwire.Reader{R: s, Tree: true}, s}
		}
		var verify func(*treewire.Snapshot) bool
		checked := false
		if check && before != nil && before.Mode().Perm() == perm.dir {
			verify = func(snapshot *treewire.Snapshot) bool {
				checked = true
				beforePlace(dest)
				matched, commitErr = verifiedTreeReceipt(snapshot, dest, stage, before, perm, pol)
				return matched != nil || commitErr != nil
			}
		}
		sum, err = treewire.ReceiveDelta(body, stage, storage.ExtractPerm{Dir: perm.dir, File: perm.file}, req.ContentLen, req.Length, req.SHA256, cache, verify)
		if commitErr != nil {
			return commitErr
		}
		if matched != nil {
			return same
		}
		if err == nil && !checked {
			beforePlace(dest)
		}
		return err
	})
	if err == same {
		entries, err = matched, nil
	}
	if err != nil {
		_ = protocol.WriteMetadata(s, fail(err.Error()))
		return
	}
	_ = writeReceipt(s, stamped(FSResponse{Bytes: req.ContentLen, EOF: true, SHA256: sum}), entries)
}

// PushTreeFS negotiates a directory upload. Only a preflight budget failure
// or an unsupported stream protocol allows the caller to retry with ZIP.
func (n *Node) PushTreeFS(ctx context.Context, pi peer.AddrInfo, src, dest string, overwrite bool) (FSResponse, string, error) {
	root, err := os.OpenRoot(src)
	if err != nil {
		return FSResponse{}, "", err
	}
	defer root.Close()
	plan, err := treewire.Build(ctx, root, DefaultMaxWriteBytes)
	if err != nil {
		return FSResponse{}, "", err
	}
	setup, cancel := context.WithTimeout(ctx, fsiOTimeout)
	defer cancel()
	raw, err := n.openPeerPayload(setup, pi, treeProtocolID)
	if errors.Is(err, ms.ErrNotSupported[lp.ID]{}) {
		return FSResponse{}, "", treewire.ErrLegacy
	}
	if err != nil {
		return FSResponse{}, "", err
	}
	defer raw.Close()
	stop := context.AfterFunc(ctx, func() { _ = raw.Reset() })
	defer stop()
	s := idleStream{Stream: raw, timeout: fsiOTimeout}
	req := FSRequest{Op: OpWrite, Delta: useDelta(plan.Size()), Snappy: useCompression(plan.Size()), Unpack: true, Overwrite: overwrite, Length: plan.ManifestSize(), ContentLen: plan.Size(), SHA256: plan.Digest()}
	// No extra reads on a first send. Only ask for a shortcut when the
	// local tree still matches this peer's last verified receipt.
	key := sha256.Sum256([]byte(string(pi.ID) + "\x00" + dest + "\x00" + req.SHA256))
	slot := &n.lastTrees[int(key[0])%len(n.lastTrees)]
	n.mu.Lock()
	last := *slot
	n.mu.Unlock()
	if overwrite && req.Delta && last.key == key && last.sum != "" && plan.QuickDigest(root, 0, nil) == last.sum {
		req.TreeSum = last.sum
	}
	req.setPath(dest)
	if err := protocol.WriteMetadata(s, req); err != nil {
		return FSResponse{}, "", err
	}
	var ready FSResponse
	if err := protocol.ReadMetadata(s, &ready); err != nil {
		return FSResponse{}, "", err
	}
	if !ready.Ready || ready.Error != "" {
		return FSResponse{}, "", fmt.Errorf("remote refused tree: %s", ready.Error)
	}
	if ready.Same {
		if req.TreeSum == "" || !ready.Delta {
			return FSResponse{}, "", errors.New("unexpected tree skip")
		}
		resp, err := readReceipt(s)
		if err == nil && (resp.Bytes != plan.Size() || resp.SHA256 != req.TreeSum) {
			err = errors.New("tree receipt mismatch")
		}
		delta.Stats{Total: plan.PayloadSize()}.Trace()
		return resp, req.TreeSum, err
	}
	var body io.ReadWriter = s
	if ready.Snappy {
		if !req.Snappy {
			return FSResponse{}, "", errors.New("unexpected compressed tree upload")
		}
		body = struct {
			io.Reader
			io.Writer
		}{s, &blockwire.Writer{W: s}}
	}
	var stats *delta.Stats
	if ready.Delta {
		if !req.Delta {
			return FSResponse{}, "", errors.New("unexpected delta upload")
		}
		stats = new(delta.Stats)
		defer func() { stats.Trace() }()
	}
	sum, err := plan.SendDelta(ctx, body, root, stats)
	if req.Delta && !ready.Delta && err == nil {
		n := plan.PayloadSize()
		delta.Stats{Total: n, Sent: n}.Trace()
	}
	if err != nil {
		return FSResponse{}, "", err
	}
	resp, err := readReceipt(s)
	if err == nil && (resp.SHA256 != sum || resp.Bytes != plan.Size()) {
		err = errors.New("directory receipt mismatch")
	}
	if err == nil && req.Delta {
		n.mu.Lock()
		slot.key, slot.sum = key, sum
		n.mu.Unlock()
	}
	return resp, sum, err
}

// verifiedTreeReceipt runs only after the sender's final digest has been
// verified. Any uncertainty falls back to normal staged publication.
func verifiedTreeReceipt(snapshot *treewire.Snapshot, dest, stage string, before os.FileInfo, perm writePerm, pol *WritePolicy) ([]FSEntry, error) {
	committed := false
	stale := errors.New("destination changed during incremental publication")
	var matched []FSEntry
	err := pol.publish(func() error {
		replacementMu.Lock()
		defer replacementMu.Unlock()
		current, e := os.Lstat(dest)
		if e != nil || !current.IsDir() || !os.SameFile(before, current) {
			return errors.New("destination changed")
		}
		root, e := os.OpenRoot(dest)
		if e != nil {
			return e
		}
		defer root.Close()
		edits, ok := snapshot.Edits(root, perm.file)
		if !ok {
			return errors.New("destination differs")
		}
		entries, e := listTree(dest)
		if e != nil {
			return e
		}
		if len(entries) == 0 {
			return errors.New("empty receipt")
		}
		after, e := os.Lstat(dest)
		if e != nil || !after.IsDir() || !os.SameFile(before, after) || !current.ModTime().Equal(after.ModTime()) || after.Mode().Perm() != perm.dir {
			return errors.New("destination changed")
		}
		validate := func() error {
			if !snapshot.Unchanged(root, perm.file) {
				return stale
			}
			now, e := os.Lstat(dest)
			if e != nil || !os.SameFile(before, now) || now.Mode().Perm() != perm.dir || !current.ModTime().Equal(now.ModTime()) {
				return stale
			}
			return nil
		}
		if len(edits) == 0 {
			if e := validate(); e != nil {
				return e
			}
		}
		if len(edits) > 1 {
			if len(edits) > 16 || len(edits) >= len(entries) {
				return errors.New("use complete replacement")
			}
			var err error
			committed, err = publishEdits(dest, stage, before, edits, perm.file, validate)
			if err != nil {
				return err
			}
			if !committed {
				return errors.New("transaction unavailable")
			}
			if err = storage.SyncDirectory(dest); err != nil {
				return err
			}
			entries, err = listTree(dest)
			if err != nil {
				return err
			}
		} else if len(edits) == 1 {
			name, data := edits[0].Name, edits[0].Data
			// Build one independent file in the already private stage. Once
			// renamed we must never retry as a full-tree replacement.
			f, e := os.CreateTemp(stage, ".edit-*")
			if e != nil {
				return e
			}
			tmp := f.Name()
			defer os.Remove(tmp)
			if e = protocol.WriteFull(f, data); e == nil {
				e = f.Chmod(perm.file)
			}
			if e == nil {
				e = f.Sync()
			}
			if e = errors.Join(e, f.Close()); e != nil {
				return e
			}
			now, e := os.Lstat(dest)
			if e != nil || !now.IsDir() || !os.SameFile(before, now) || !current.ModTime().Equal(now.ModTime()) {
				return errors.New("destination changed")
			}
			parent, e := os.OpenRoot(filepath.Dir(dest))
			if e != nil {
				return e
			}
			defer parent.Close()
			if e = validate(); e != nil {
				return e
			}
			if e = parent.Rename(filepath.Join(filepath.Base(stage), filepath.Base(tmp)), filepath.Join(filepath.Base(dest), name)); e != nil {
				return e
			}
			committed = true
			if e = storage.SyncDirectory(dest); e != nil {
				return e
			}
			entries, e = listTree(dest)
			if e != nil {
				return e
			}
		}
		if committed {
			remaining, ok := snapshot.Edits(root, perm.file)
			now, e := os.Lstat(dest)
			if !ok || len(remaining) != 0 || e != nil || !os.SameFile(before, now) {
				return stale
			}
		}
		matched = entries
		return nil
	})
	if committed || errors.Is(err, stale) {
		return matched, err
	}
	if err != nil {
		return nil, nil
	}
	return matched, nil
}

// Rebuild the destination manifest under its own rooted handle. Only an
// authorized reader may learn that the complete tree already matches.
func confirmTree(s io.Writer, req FSRequest, dest string, perm writePerm, pol *WritePolicy, reads []string) bool {
	base, rel, err := openContainingRoot(reads, dest)
	if err != nil {
		return false
	}
	defer base.Close()
	before, err := base.Lstat(rel)
	if err != nil || !before.IsDir() || before.Mode().Perm() != perm.dir {
		return false
	}
	root, err := base.OpenRoot(rel)
	if err != nil {
		return false
	}
	opened, err := root.Stat(".")
	writable, e := statRooted(pol.Roots, dest)
	if err != nil || e != nil || !os.SameFile(before, opened) || !os.SameFile(opened, writable) {
		root.Close()
		return false
	}
	defer root.Close()
	plan, err := treewire.Build(context.Background(), root, req.ContentLen)
	if err != nil || plan.Size() != req.ContentLen || plan.ManifestSize() != req.Length || plan.Digest() != req.SHA256 {
		return false
	}
	var entries []FSEntry
	err = pol.publish(func() error {
		replacementMu.Lock()
		defer replacementMu.Unlock()
		// Use the already validated rooted metadata in manifest order
		// instead of opening the whole tree again by absolute path.
		if plan.QuickDigest(root, perm.file, func(fi os.FileInfo) {
			entries = append(entries, *entryFor(fi))
		}) != req.TreeSum {
			return errors.New("different tree")
		}
		after, e := base.Lstat(rel)
		writable, e2 := statRooted(pol.Roots, dest)
		if e2 != nil || !os.SameFile(opened, writable) || e != nil || !after.IsDir() || !os.SameFile(before, after) || !before.ModTime().Equal(after.ModTime()) || after.Mode().Perm() != perm.dir {
			return errors.New("tree changed")
		}
		return nil
	})
	if err != nil {
		return false
	}
	if protocol.WriteMetadata(s, stamped(FSResponse{Ready: true, Delta: true, Same: true})) == nil {
		_ = writeReceipt(s, stamped(FSResponse{Bytes: req.ContentLen, EOF: true, SHA256: req.TreeSum}), entries)
	}
	return true
}
