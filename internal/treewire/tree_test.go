package treewire

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/shx-dow/lantern-go/internal/storage"
)

type corrupt struct {
	net.Conn
	calls   int
	lengths []int
}

func (s *corrupt) Write(b []byte) (int, error) {
	s.calls++
	s.lengths = append(s.lengths, len(b))
	if s.calls == 2 {
		b = bytes.Clone(b)
		b[sha256.Size] ^= 1
	}
	return s.Conn.Write(b)
}

func TestSelectiveRetry(t *testing.T) {
	dir, stage := t.TempDir(), t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "empty"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a", "b", "c"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if _, err := Build(t.Context(), root, 1); !errors.Is(err, ErrLegacy) {
		t.Fatal(err)
	}
	p, err := Build(t.Context(), root, 1000)
	if err != nil {
		t.Fatal(err)
	}
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	a.SetDeadline(time.Now().Add(5 * time.Second))
	b.SetDeadline(time.Now().Add(5 * time.Second))
	sender := &corrupt{Conn: a}
	type result struct {
		sum string
		err error
	}
	done := make(chan result, 1)
	go func() { sum, err := p.Send(t.Context(), sender, root); done <- result{sum, err} }()
	got, err := Receive(b, stage, storage.ExtractPerm{Dir: 0700, File: 0600}, p.Size(), p.ManifestSize(), p.Digest())
	if err != nil {
		t.Fatal(err)
	}
	sent := <-done
	if sent.err != nil || sent.sum != got || got == "" {
		t.Fatal(sent, got)
	}
	if sender.calls != 4 || sender.lengths[2] != 33 {
		t.Fatal(sender.lengths)
	}
	if info, err := os.Stat(filepath.Join(stage, "empty")); err != nil || !info.IsDir() {
		t.Fatal(err)
	}
	for _, name := range []string{"a", "b", "c"} {
		data, err := os.ReadFile(filepath.Join(stage, name))
		if err != nil || string(data) != name {
			t.Fatal(name, err)
		}
	}
}

func TestRejectManifest(t *testing.T) {
	for _, names := range [][]string{{"../escape"}, {"/root"}, {"a", "a"}, {"a", "a/b"}, {"."}, {"x/y"}, {"a\\b"}, {""}} {
		b := []byte{1}
		for _, name := range names {
			b = binary.BigEndian.AppendUint16(b, uint16(len(name)))
			b = binary.BigEndian.AppendUint64(b, 0)
			b = append(b, name...)
		}
		if _, err := parse(b, int64(len(b))); err == nil {
			t.Fatalf("accepted %q", names)
		}
	}
	for _, b := range [][]byte{nil, {0}, {1, 0}, {1, 0, 255, 0, 0, 0, 0, 0, 0, 0, 1}} {
		if _, err := parse(b, int64(len(b))); err == nil {
			t.Fatal(b)
		}
	}
	if _, err := parse([]byte{1}, 2); err == nil {
		t.Fatal("accepted inconsistent total")
	}
}

func TestRejectDigest(t *testing.T) {
	for _, digest := range []string{"wrong", (&Plan{manifest: []byte{1}}).Digest()} {
		a, b := net.Pipe()
		a.SetDeadline(time.Now().Add(3 * time.Second))
		b.SetDeadline(time.Now().Add(3 * time.Second))
		go func() {
			defer a.Close()
			a.Write([]byte{1})
			if _, err := readAck(a); err == nil {
				a.Write(make([]byte, 32))
			}
		}()
		_, err := Receive(b, t.TempDir(), storage.ExtractPerm{}, 1, 1, digest)
		b.Close()
		if err == nil {
			t.Fatal("accepted invalid digest")
		}
	}
}

func TestBatchLimits(t *testing.T) {
	plan := Plan{size: batchBytes + 1}
	for i := 0; i < batchFiles+1; i++ {
		plan.entries = append(plan.entries, entry{})
	}
	plan.entries = append(plan.entries, entry{size: batchBytes + 1})
	var counts []int
	err := plan.pipeline(func([]piece, []byte) error { return nil }, func(group []piece, wire []byte) error {
		counts = append(counts, len(group))
		if len(wire) > batchBytes+batchFiles*sha256.Size {
			t.Fatal(len(wire))
		}
		return nil
	})
	if err != nil || len(counts) != 3 || counts[0] != batchFiles || counts[1] != 2 || counts[2] != 1 {
		t.Fatal(counts, err)
	}
}

func TestChangedSource(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a")
	if err := os.WriteFile(path, []byte("a"), 0600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	plan, err := Build(t.Context(), root, 256)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("longer"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := plan.pipeline(func(g []piece, _ []byte) error { return new(segmentFile).readPiece(root, g[0]) }, func([]piece, []byte) error { return nil }); err == nil {
		t.Fatal("accepted changed source")
	}
}

func TestPipelineOverlapAndFailure(t *testing.T) {
	// Two batches of empty files exercise the worker handoff without disk I/O.
	p := Plan{size: 1, entries: make([]entry, batchFiles+1)}
	started := make(chan struct{})
	release := make(chan struct{})
	finished := make(chan struct{})
	failed := errors.New("commit failed")
	prepares := 0
	err := p.pipeline(func(group []piece, wire []byte) error {
		prepares++
		if prepares == 1 {
			wire[0] = 42
			return nil
		}
		defer close(release)
		select {
		case <-started:
		case <-time.After(5 * time.Second):
			return errors.New("no overlap")
		}
		wire[0] = 99
		return errors.New("second prepare failed")
	}, func(group []piece, wire []byte) error {
		close(started)
		defer close(finished)
		select {
		case <-release:
		case <-time.After(5 * time.Second):
			return errors.New("stalled commit")
		}
		if wire[0] != 42 || group[0].frame[0] != 42 {
			return errors.New("reused in-flight frame")
		}
		return failed
	})
	if !errors.Is(err, failed) {
		t.Fatal(err)
	}
	select {
	case <-finished:
	default:
		t.Fatal("pipeline returned before worker completed")
	}
}

func TestSegmentHandleLifetime(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	var slot segmentFile
	defer slot.close()
	entry := entry{name: "segmented", size: 3}
	for i := 0; i < 3; i++ {
		part := piece{entry: entry, offset: int64(i), frame: make([]byte, sha256.Size+1)}
		part.data()[0] = byte(i)
		before := slot.active
		if err := slot.storePiece(root, part, 0600); err != nil {
			t.Fatal(err)
		}
		if i == 0 && slot.active == nil || i == 1 && slot.active != before || i == 2 && slot.active != nil {
			t.Fatalf("unexpected handle at %d", i)
		}
	}
	got, err := root.ReadFile(entry.name)
	if err != nil || !bytes.Equal(got, []byte{0, 1, 2}) {
		t.Fatal(got, err)
	}
}

func TestCloneStagingIsolation(t *testing.T) {
	src, dest := t.TempDir(), t.TempDir()
	prior, err := os.OpenRoot(src)
	if err != nil {
		t.Fatal(err)
	}
	defer prior.Close()
	stage, err := os.OpenRoot(dest)
	if err != nil {
		t.Fatal(err)
	}
	defer stage.Close()
	for _, name := range []string{"same", "changed", "added"} {
		data := bytes.Repeat([]byte{17}, 256<<10)
		if name != "added" {
			old := bytes.Clone(data)
			if name == "changed" {
				old[0]++
			}
			if err := os.WriteFile(filepath.Join(src, name), old, 0600); err != nil {
				t.Fatal(err)
			}
		}
		sum := sha256.Sum256(data)
		part := piece{entry: entry{name: name, size: int64(len(data))}, frame: append(sum[:], data...)}
		if err := stageClone(prior, stage, part, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(src, name), []byte("new"), 0600); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(filepath.Join(dest, name))
		if err != nil || !bytes.Equal(got, data) {
			t.Fatal(name, err)
		}
	}
}

func TestSnapshotRechecksEveryMember(t *testing.T) {
	for _, name := range []string{"edited", "sibling"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			root, err := os.OpenRoot(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			var v Snapshot
			for _, member := range []string{"edited", "sibling"} {
				data := []byte("new")
				sum := sha256.Sum256(data)
				v.parts = append(v.parts, piece{entry: entry{name: member, size: 3}, frame: append(sum[:], data...)})
				if member == "edited" {
					data = []byte("old")
				}
				if err := os.WriteFile(filepath.Join(dir, member), data, 0600); err != nil {
					t.Fatal(err)
				}
			}
			info, err := root.Stat(name)
			if err != nil {
				t.Fatal(err)
			}
			perm := info.Mode().Perm()
			if edits, ok := v.Edits(root, perm); !ok || len(edits) != 1 || !v.Unchanged(root, perm) {
				t.Fatal("invalid initial snapshot")
			}
			path := filepath.Join(dir, name)
			if err := os.WriteFile(path, []byte("zzz"), perm); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
				t.Fatal(err)
			}
			if v.Unchanged(root, perm) {
				t.Fatal("accepted changed content")
			}
		})
	}
}

func TestManifestAccountingRoundTrip(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "sub"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sub", "data"), []byte("abc"), 0600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	plan, err := Build(t.Context(), root, 1024)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Size() != plan.ManifestSize()+3 {
		t.Fatal("incorrect payload length")
	}
	for _, delta := range []int64{-1, 0, 1} {
		_, err := parse(plan.manifest, plan.Size()+delta)
		if (err == nil) != (delta == 0) {
			t.Fatalf("size adjustment %d: %v", delta, err)
		}
	}
}
