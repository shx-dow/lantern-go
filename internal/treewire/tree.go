// Package treewire transfers a directory in bounded batches, without an archive.
// Callers must use a private staging directory and publish only after Receive
// succeeds. Both sides derive frame boundaries from the same checked manifest.
package treewire

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/shx-dow/lantern-go/internal/delta"
	"github.com/shx-dow/lantern-go/internal/protocol"
	"github.com/shx-dow/lantern-go/internal/storage"
)

const (
	MaxManifest = 4 << 20
	maxEntries  = 100000
	batchBytes  = 4 << 20
	batchFiles  = 256
	directory   = -1
)

// ErrLegacy requests the ZIP path before any write is attempted, for trees
// exceeding the streaming manifest or uncompressed push budget.
var ErrLegacy = errors.New("tree needs archive transport")

type entry struct {
	name     string
	size     int64
	modified int64 // sender only, detects edits between segments
}

type Plan struct {
	manifest []byte
	entries  []entry
	size     int64
}

func (p *Plan) Size() int64         { return p.size }
func (p *Plan) ManifestSize() int64 { return int64(len(p.manifest)) }
func (p *Plan) Digest() string      { return fmt.Sprintf("%x", sha256.Sum256(p.manifest)) }

// Build records byte-preserving slash paths, signed sizes and empty directories.
// The version byte makes even an empty directory a nonempty message.
func Build(ctx context.Context, root *os.Root, limit int64) (*Plan, error) {
	if limit < 1 {
		return nil, ErrLegacy
	}
	p := &Plan{manifest: []byte{1}, size: 1}
	err := fs.WalkDir(root.FS(), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if name == "." || d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		size := int64(directory)
		var modified int64
		if !d.IsDir() {
			info, err := d.Info()
			if err != nil {
				return err
			}
			if !info.Mode().IsRegular() {
				return nil
			}
			size = info.Size()
			modified = info.ModTime().UnixNano()
		}
		if len(name) > 65535 || len(p.manifest)+10+len(name) > MaxManifest || len(p.entries) >= maxEntries {
			return ErrLegacy
		}
		if err := validName(name); err != nil {
			return ErrLegacy
		}
		if limit < p.size || limit-p.size < int64(10+len(name)) || max(size, 0) > limit-p.size-int64(10+len(name)) {
			return ErrLegacy
		}
		p.manifest = binary.BigEndian.AppendUint16(p.manifest, uint16(len(name)))
		p.manifest = binary.BigEndian.AppendUint64(p.manifest, uint64(size))
		p.manifest = append(p.manifest, name...)
		p.size += int64(10+len(name)) + max(size, 0)
		p.entries = append(p.entries, entry{name, size, modified})
		return nil
	})
	return p, err
}

func validName(name string) error {
	if !fs.ValidPath(name) || name == "." || strings.ContainsAny(name, "\\\x00") || (len(name) > 1 && name[1] == ':') || !filepath.IsLocal(filepath.FromSlash(name)) {
		return fmt.Errorf("invalid tree path %q", name)
	}
	if runtime.GOOS == "windows" {
		return storage.CheckWindowsName(name)
	}
	return nil
}

func parse(manifest []byte, size int64) (*Plan, error) {
	if len(manifest) == 0 || len(manifest) > MaxManifest || manifest[0] != 1 || size < int64(len(manifest)) {
		return nil, errors.New("invalid manifest header")
	}
	p := &Plan{manifest: manifest, size: size}
	remaining := size - int64(len(manifest))
	seen := map[string]bool{}
	for b := manifest[1:]; len(b) > 0; {
		if len(b) < 10 || len(p.entries) >= maxEntries {
			return nil, errors.New("invalid manifest record")
		}
		n := int(binary.BigEndian.Uint16(b))
		sz := int64(binary.BigEndian.Uint64(b[2:]))
		b = b[10:]
		if n > len(b) || sz < directory || sz > remaining {
			return nil, errors.New("invalid tree length")
		}
		name := string(b[:n])
		b = b[n:]
		if err := validName(name); err != nil {
			return nil, err
		}
		if _, exists := seen[name]; exists {
			return nil, errors.New("duplicate tree entry")
		}
		if i := strings.LastIndexByte(name, '/'); i >= 0 && !seen[name[:i]] {
			return nil, errors.New("missing parent directory")
		}
		seen[name] = sz == directory
		p.entries = append(p.entries, entry{name: name, size: sz})
		remaining -= max(sz, 0)
	}
	if remaining != 0 {
		return nil, errors.New("tree length mismatch")
	}
	return p, nil
}

type piece struct {
	entry
	offset int64
	frame  []byte
}

func (p piece) data() []byte { return p.frame[sha256.Size:] }
func (p piece) last() bool   { return p.offset+int64(len(p.data())) == p.size }

// A frame has a 32-byte digest followed by the file or file segment.
// At most one segment of a given file occurs in any batch.
// pipeline prepares the next batch while the previous one commits. Each
// owns its backing arrays until the commit finishes. Only one commit runs
// at a time, preserving file offsets, acknowledgements and digest order.
func (p *Plan) pipeline(prepare, commit func([]piece, []byte) error) error {
	capacity := min(p.size, batchBytes) + batchFiles*sha256.Size
	buf := make([]byte, capacity)
	var spare []byte
	var group, previous []piece
	var done chan error
	used := 0
	flush := func(last bool) error {
		wire := buf[:used]
		err := prepare(group, wire)
		if done != nil {
			if prevErr := <-done; prevErr != nil {
				return prevErr
			}
		}
		if err != nil {
			return err
		}
		if last {
			return commit(group, wire)
		}
		if done == nil {
			done = make(chan error, 1)
			spare = make([]byte, capacity)
		}
		go func(parts []piece) { done <- commit(parts, wire) }(group)
		buf, spare = spare, buf
		group, previous = previous[:0], group
		used = 0
		return nil
	}
	for _, e := range p.entries {
		if e.size == directory {
			continue
		}
		for offset := int64(0); ; {
			length := int(min(e.size-offset, batchBytes))
			if offset > 0 || len(group) == batchFiles || used-len(group)*sha256.Size+length > batchBytes {
				if err := flush(false); err != nil {
					return err
				}
			}
			end := used + length + sha256.Size
			group = append(group, piece{e, offset, buf[used:end]})
			used = end
			offset += int64(length)
			if offset == e.size {
				break
			}
		}
	}
	if len(group) > 0 {
		return flush(true)
	}
	return nil
}

// Run a bounded number of independent file operations and join all of them
// before releasing the batch buffer or removing a failed stage.
func parallel(group []piece, fn func(piece) error) error {
	var wg sync.WaitGroup
	if len(group) == 1 {
		return fn(group[0])
	}
	workers := min(8, runtime.GOMAXPROCS(0), len(group))
	errs := make([]error, workers)
	for i := range workers {
		wg.Go(func() {
			for j := i; j < len(group); j += workers {
				if err := fn(group[j]); err != nil {
					errs[i] = err
					return
				}
			}
		})
	}
	wg.Wait()
	return errors.Join(errs...)
}

// A multi-piece file spans consecutive batches. A batch can contain only
// one such file, since its first piece fills an entire batch. Small files
// never access this slot, so their workers need no shared lock.
type segmentFile struct{ active *os.File }

func (slot *segmentFile) close() error {
	if slot.active == nil {
		return nil
	}
	f := slot.active
	slot.active = nil
	return f.Close()
}
func (slot *segmentFile) open(root *os.Root, p piece, flags int, perm os.FileMode) (*os.File, error) {
	if p.offset != 0 {
		if slot.active == nil {
			return nil, errors.New("missing segment file")
		}
		return slot.active, nil
	}
	f, err := root.OpenFile(filepath.FromSlash(p.name), flags, perm)
	if err == nil && !p.last() {
		slot.active = f
	}
	return f, err
}
func (slot *segmentFile) finish(f *os.File, p piece) error {
	if !p.last() {
		return nil
	}
	if p.offset != 0 {
		return slot.close()
	}
	return f.Close()
}

func (slot *segmentFile) readPiece(root *os.Root, p piece) error {
	f, err := slot.open(root, p, os.O_RDONLY, 0)
	if err != nil {
		return err
	}
	defer slot.finish(f, p)
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() != p.size || info.ModTime().UnixNano() != p.modified {
		return fmt.Errorf("source changed: %s", p.name)
	}
	if _, err := f.ReadAt(p.data(), p.offset); err != nil {
		return err
	}
	sum := sha256.Sum256(p.data())
	copy(p.frame, sum[:])
	return nil
}

func (slot *segmentFile) storePiece(root *os.Root, p piece, perm os.FileMode) error {
	flags := os.O_WRONLY
	if p.offset == 0 {
		flags |= os.O_CREATE | os.O_EXCL
	}
	f, err := slot.open(root, p, flags, perm)
	if err != nil {
		return err
	}
	_, err = f.WriteAt(p.data(), p.offset)
	if err == nil && p.last() {
		err = f.Sync()
	}
	return errors.Join(err, slot.finish(f, p))
}

// ack is sent once per batch. Bad indexes identify only the pieces that
// need retransmission. A second mismatch aborts the staged tree.
type ack struct {
	Ready bool   `json:"ready"`
	Bad   []int  `json:"bad,omitempty"`
	Error string `json:"error,omitempty"`
}

func readAck(s io.Reader) ([]int, error) {
	var a ack
	if err := protocol.ReadMetadata(s, &a); err != nil {
		return nil, err
	}
	if a.Error != "" {
		return nil, fmt.Errorf("remote: %s", a.Error)
	}
	if !a.Ready {
		return nil, errors.New("tree batch not acknowledged")
	}
	return a.Bad, nil
}

// Limit individual writes so the transport can refresh its idle deadline.
func writePayload(w io.Writer, b []byte) error {
	for len(b) > 0 {
		n := min(128<<10, len(b))
		if err := protocol.WriteFull(w, b[:n]); err != nil {
			return err
		}
		b = b[n:]
	}
	return nil
}

func (p *Plan) Send(ctx context.Context, s io.ReadWriter, root *os.Root) (string, error) {
	return p.SendDelta(ctx, s, root, nil)
}

func (p *Plan) SendDelta(ctx context.Context, s io.ReadWriter, root *os.Root, stats *delta.Stats) (string, error) {
	if err := writePayload(s, p.manifest); err != nil {
		return "", err
	}
	h := sha256.New()
	// Commit to the manifest and ordered piece digests without hashing payloads twice.
	header := sha256.Sum256(p.manifest)
	h.Write(header[:])
	if _, err := readAck(s); err != nil {
		return "", err
	}
	var slot segmentFile
	defer slot.close()
	err := p.pipeline(func(group []piece, _ []byte) error {
		return parallel(group, func(part piece) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return slot.readPiece(root, part)
		})
	}, func(group []piece, wire []byte) error {
		if stats != nil {
			frames := make([][]byte, len(group))
			for i, part := range group {
				frames[i] = part.frame
			}
			if err := stats.Send(s, frames); err != nil {
				return err
			}
		} else if err := writePayload(s, wire); err != nil {
			return err
		}
		for _, part := range group {
			h.Write(part.frame[:sha256.Size])
		}
		bad, err := readAck(s)
		if err != nil {
			return err
		}
		prev := -1
		for _, i := range bad {
			if i <= prev || i >= len(group) {
				return errors.New("invalid tree retry request")
			}
			if err := writePayload(s, group[i].frame); err != nil {
				return err
			}
			prev = i
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	sum := h.Sum(nil)
	return hex.EncodeToString(sum), protocol.WriteFull(s, sum)
}

func Receive(s io.ReadWriter, stage string, perm storage.ExtractPerm, size, manifestSize int64, digest string) (string, error) {
	return ReceiveDelta(s, stage, perm, size, manifestSize, digest, nil, nil)
}

func ReceiveDelta(s io.ReadWriter, stage string, perm storage.ExtractPerm, size, manifestSize int64, digest string, cache *delta.Cache, unchanged func(*Snapshot) bool) (string, error) {
	seed := cache.Empty()
	if manifestSize < 1 || manifestSize > MaxManifest || manifestSize > size || size > storage.MaxExtractBytes {
		return "", errors.New("invalid tree size")
	}
	data := make([]byte, manifestSize)
	if _, err := io.ReadFull(s, data); err != nil {
		return "", err
	}
	header := sha256.Sum256(data)
	if fmt.Sprintf("%x", header) != digest {
		return "", errors.New("manifest digest mismatch")
	}
	plan, err := parse(data, size)
	if err != nil {
		return "", err
	}
	root, err := os.OpenRoot(stage)
	if err != nil {
		return "", err
	}
	defer root.Close()
	for _, e := range plan.entries {
		if e.size == directory {
			if err := root.Mkdir(filepath.FromSlash(e.name), perm.Dir); err != nil {
				return "", err
			}
		}
	}
	h := sha256.New()
	// Commit to the manifest and ordered piece digests without hashing payloads twice.
	h.Write(header[:])
	if err := protocol.WriteMetadata(s, ack{Ready: true}); err != nil {
		return "", err
	}
	var slot segmentFile
	defer slot.close()
	// Only buffer small, flat overwrites. Large and nested trees keep the
	// bounded streaming path. Commit runs serially and owns its frame copies.
	var pending Snapshot
	deferWrites := unchanged != nil && size <= 20<<20 && len(plan.entries) <= batchFiles
	for _, e := range plan.entries {
		if e.size == directory || e.size > batchBytes || strings.Contains(e.name, "/") {
			deferWrites = false
			break
		}
	}
	store := func(part piece) error { return slot.storePiece(root, part, perm.File) }
	err = plan.pipeline(func(group []piece, wire []byte) error {
		if cache != nil && !seed {
			if err := cache.Receive(s, wire); err != nil {
				return err
			}
		} else if _, err := io.ReadFull(s, wire); err != nil {
			return err
		}
		var bad []int
		for i, part := range group {
			sum := sha256.Sum256(part.data())
			if !bytes.Equal(sum[:], part.frame[:sha256.Size]) {
				bad = append(bad, i)
			}
		}
		if err := protocol.WriteMetadata(s, ack{Ready: true, Bad: bad}); err != nil {
			return err
		}
		for _, i := range bad {
			part := group[i]
			if _, err := io.ReadFull(s, part.frame); err != nil {
				return err
			}
			sum := sha256.Sum256(part.data())
			if !bytes.Equal(sum[:], part.frame[:sha256.Size]) {
				return errors.New("tree retry digest mismatch")
			}
		}
		for _, part := range group {
			h.Write(part.frame[:sha256.Size])
		}
		return nil
	}, func(group []piece, _ []byte) error {
		if seed {
			for _, part := range group {
				cache.Seed(part.frame)
			}
		}
		if deferWrites {
			for _, part := range group {
				part.frame = bytes.Clone(part.frame)
				pending.parts = append(pending.parts, part)
			}
			return nil
		}
		return parallel(group, store)
	})
	if err != nil {
		return "", err
	}
	var expected [sha256.Size]byte
	if _, err := io.ReadFull(s, expected[:]); err != nil {
		return "", err
	}
	if !bytes.Equal(expected[:], h.Sum(nil)) {
		return "", errors.New("tree digest mismatch")
	}
	if deferWrites && !unchanged(&pending) {
		// A clone is an independent staged file. Never hard-link a live
		// destination into the journal, even for an unchanged piece.
		if pending.source != "" {
			if prior, e := os.OpenRoot(pending.source); e == nil {
				defer prior.Close()
				if supportsClone(prior) {
					store = func(part piece) error { return stageClone(prior, root, part, perm.File) }
				}
			}
		}
		if err := parallel(pending.parts, store); err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(expected[:]), nil
}

// Snapshot contains verified complete files for a bounded flat upload.
type Snapshot struct {
	parts  []piece
	source string
	prior  map[string]memberVersion
}

type memberVersion struct {
	info os.FileInfo
	sum  [sha256.Size]byte
}

// Unchanged checks every sibling, including files about to be replaced.
func (v *Snapshot) Unchanged(root *os.Root, perm os.FileMode) bool {
	check := Snapshot{parts: v.parts}
	if _, ok := check.Edits(root, perm); !ok || len(v.prior) != len(check.prior) {
		return false
	}
	for name, old := range v.prior {
		now, ok := check.prior[name]
		if !ok || !os.SameFile(old.info, now.info) || !old.info.ModTime().Equal(now.info.ModTime()) || old.sum != now.sum {
			return false
		}
	}
	return true
}

// Edit holds one changed file in a verified flat upload.
type Edit struct {
	Name string
	Data []byte
}

// Edits only accepts the exact same name set and modes. The caller must
// publish the entire returned set atomically or stage the complete tree.
func (v *Snapshot) Edits(root *os.Root, perm os.FileMode) ([]Edit, bool) {
	v.source = root.Name()
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil || len(entries) != len(v.parts) {
		return nil, false
	}
	for i, e := range entries {
		if !e.Type().IsRegular() || e.Name() != v.parts[i].name {
			return nil, false
		}
	}
	v.prior = make(map[string]memberVersion, len(v.parts))
	var edits []Edit
	var mu sync.Mutex
	err = parallel(v.parts, func(p piece) error {
		f, err := root.Open(p.name)
		if err != nil {
			return err
		}
		defer f.Close()
		fi, err := f.Stat()
		if err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm() != perm {
			return errors.New("file metadata changed")
		}
		if fi.Size() > batchBytes {
			return errors.New("use staged replacement")
		}
		h := sha256.New()
		if _, err = io.CopyN(h, f, fi.Size()); err != nil {
			return err
		}
		sum := [sha256.Size]byte(h.Sum(nil))
		equal := fi.Size() == p.size && bytes.Equal(sum[:], p.frame[:sha256.Size])
		after, err := root.Lstat(p.name)
		if err != nil || !after.Mode().IsRegular() || !os.SameFile(fi, after) || after.Size() != fi.Size() || !after.ModTime().Equal(fi.ModTime()) {
			return errors.New("file changed while checking")
		}
		mu.Lock()
		defer mu.Unlock()
		v.prior[p.name] = memberVersion{fi, sum}
		if !equal {
			edits = append(edits, Edit{p.name, p.data()})
		}
		return nil
	})
	return edits, err == nil
}

// PayloadSize excludes the manifest and includes each piece digest.
func (p *Plan) PayloadSize() int64 {
	var n int64
	for _, e := range p.entries {
		if e.size >= 0 {
			n += e.size + max(1, (e.size+batchBytes-1)/batchBytes)*sha256.Size
		}
	}
	return n
}

// stageClone verifies the private copy after cloning, so a stale or
// concurrently modified source cannot change the committed content.
func stageClone(prior, stage *os.Root, p piece, perm os.FileMode) error {
	dst, err := stage.OpenFile(p.name, os.O_CREATE|os.O_EXCL|os.O_RDWR, perm)
	if err != nil {
		return err
	}
	if !cloneMatches(prior, dst, p) {
		if err = dst.Truncate(0); err == nil {
			_, err = dst.WriteAt(p.data(), 0)
		}
	}
	if err == nil {
		err = dst.Sync()
	}
	return errors.Join(err, dst.Close())
}

func cloneMatches(prior *os.Root, dst *os.File, p piece) bool {
	fi, err := prior.Lstat(p.name)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() != p.size || p.size == 0 {
		return false
	}
	src, err := prior.Open(p.name)
	if err != nil {
		return false
	}
	defer src.Close()
	if !cloneFile(dst, src, p.size) {
		return false
	}
	info, err := dst.Stat()
	if err != nil || info.Size() != p.size {
		return false
	}
	h := sha256.New()
	_, err = io.CopyN(h, io.NewSectionReader(dst, 0, p.size), p.size)
	return err == nil && bytes.Equal(h.Sum(nil), p.frame[:sha256.Size])
}
