package bench

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDeterministicFileGeneration(t *testing.T) {
	dir := t.TempDir()
	pathA := filepath.Join(dir, "a.bin")
	pathB := filepath.Join(dir, "b.bin")
	pathC := filepath.Join(dir, "c.bin")

	digestA, err := createDeterministicFile(pathA, 4096, 123)
	if err != nil {
		t.Fatalf("create A: %v", err)
	}
	digestB, err := createDeterministicFile(pathB, 4096, 123)
	if err != nil {
		t.Fatalf("create B: %v", err)
	}
	digestC, err := createDeterministicFile(pathC, 4096, 124)
	if err != nil {
		t.Fatalf("create C: %v", err)
	}
	dataA, _ := os.ReadFile(pathA)
	dataB, _ := os.ReadFile(pathB)
	if !bytes.Equal(dataA, dataB) {
		t.Fatal("same seed/size produced different file bytes")
	}
	if digestA != digestB {
		t.Fatalf("same seed digests differ: %s vs %s", digestA, digestB)
	}
	if digestA == digestC {
		t.Fatalf("different seeds produced the same digest %s", digestA)
	}
	if err := verifyFile(pathA, digestA, 4096); err != nil {
		t.Fatalf("verifyFile: %v", err)
	}
	if err := verifyFile(pathA, digestA, 4095); err == nil || !strings.Contains(err.Error(), "size mismatch") {
		t.Fatalf("verifyFile wrong size error = %v", err)
	}
	if err := verifyFile(pathA, strings.Repeat("0", 64), 4096); err == nil || !strings.Contains(err.Error(), "digest mismatch") {
		t.Fatalf("verifyFile wrong digest error = %v", err)
	}
	if err := verifyFile(dir, digestA, -1); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Fatalf("verifyFile directory error = %v", err)
	}

	// Odd sizes exercise partial-word generation without overrun.
	for _, size := range []int64{1, 7, 17, 65537} {
		path := filepath.Join(dir, "odd.bin")
		digest, err := createDeterministicFile(path, size, 99)
		if err != nil {
			t.Fatalf("create odd size %d: %v", size, err)
		}
		info, err := os.Stat(path)
		if err != nil || info.Size() != size {
			t.Fatalf("odd fixture size %d: info=%v err=%v", size, info, err)
		}
		if err := verifyFile(path, digest, size); err != nil {
			t.Fatalf("verify odd fixture %d: %v", size, err)
		}
	}

	var buf bytes.Buffer
	if _, err := fillDeterministic(&buf, 7, -1); err == nil {
		t.Fatal("fillDeterministic negative size should fail")
	}
}

func TestDeterministicTreeAndVerify(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "tree")
	want, err := createDeterministicTree(root, 1000, 5, 77)
	if err != nil {
		t.Fatalf("create tree: %v", err)
	}
	if len(want) != 5 {
		t.Fatalf("tree file count = %d, want 5", len(want))
	}
	var total int64
	for _, digest := range want {
		if len(digest) != 64 {
			t.Fatalf("digest %q is not sha256 hex", digest)
		}
	}
	if err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		total += info.Size()
		return nil
	}); err != nil {
		t.Fatalf("walk tree: %v", err)
	}
	if total != 1000 {
		t.Fatalf("tree total bytes = %d, want 1000", total)
	}
	if err := verifyTree(root, want); err != nil {
		t.Fatalf("verifyTree healthy tree: %v", err)
	}

	// Extra file, changed file, and missing file all fail verification.
	extra := filepath.Join(root, "extra.txt")
	if err := os.WriteFile(extra, []byte("extra"), 0o644); err != nil {
		t.Fatalf("write extra: %v", err)
	}
	if err := verifyTree(root, want); err == nil || !strings.Contains(err.Error(), "unexpected file extra.txt") {
		t.Fatalf("verifyTree extra file error = %v", err)
	}
	if err := os.Remove(extra); err != nil {
		t.Fatalf("remove extra: %v", err)
	}

	var victimRel string
	for rel := range want {
		victimRel = rel
		break
	}
	victim := filepath.Join(root, filepath.FromSlash(victimRel))
	original, err := os.ReadFile(victim)
	if err != nil {
		t.Fatalf("read victim: %v", err)
	}
	tampered := append([]byte(nil), original...)
	tampered[0] ^= 0xff
	if err := os.WriteFile(victim, tampered, 0o644); err != nil {
		t.Fatalf("tamper victim: %v", err)
	}
	if err := verifyTree(root, want); err == nil || !strings.Contains(err.Error(), "digest mismatch") {
		t.Fatalf("verifyTree tampered file error = %v", err)
	}
	if err := os.Remove(victim); err != nil {
		t.Fatalf("remove victim: %v", err)
	}
	if err := verifyTree(root, want); err == nil || !strings.Contains(err.Error(), "missing files") {
		t.Fatalf("verifyTree missing file error = %v", err)
	}
	if err := os.WriteFile(victim, original, 0o644); err != nil {
		t.Fatalf("restore victim: %v", err)
	}
	if err := verifyTree(root, want); err != nil {
		t.Fatalf("verifyTree restored tree: %v", err)
	}

	if _, err := createDeterministicTree(filepath.Join(dir, "bad1"), 10, 0, 1); err == nil {
		t.Fatal("zero file count should fail")
	}
	if _, err := createDeterministicTree(filepath.Join(dir, "bad2"), 3, 4, 1); err == nil {
		t.Fatal("bytes smaller than file count should fail")
	}
}

func TestResidualDetectionAndPaths(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{
		"normal.bin",
		".lantern-get-123",
		".lantern-push-456",
		".lantern-unpack-789",
		".lantern-replaced-abc",
		".share-1.lantern-state",
		".lantern-share-1-file.part",
		".notes.part",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "subdir"), 0o755); err != nil {
		t.Fatalf("mkdir subdir: %v", err)
	}
	got, err := lanternResiduals(dir)
	if err != nil {
		t.Fatalf("lanternResiduals: %v", err)
	}
	want := []string{
		".lantern-get-123",
		".lantern-push-456",
		".lantern-replaced-abc",
		".lantern-share-1-file.part",
		".lantern-unpack-789",
		".share-1.lantern-state",
	}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("residuals = %v, want %v", got, want)
	}
	if _, err := lanternResiduals(filepath.Join(dir, "missing")); err == nil {
		t.Fatal("lanternResiduals missing dir should error")
	}

	if deriveSeed(1, "a", "b") != deriveSeed(1, "a", "b") {
		t.Fatal("deriveSeed is not deterministic")
	}
	if deriveSeed(1, "a", "b") == deriveSeed(2, "a", "b") {
		t.Fatal("deriveSeed ignored base seed")
	}
	if deriveSeed(1, "a", "b") == deriveSeed(1, "ab") {
		t.Fatal("deriveSeed did not separate arguments")
	}

	root := filepath.Join(t.TempDir(), "root")
	inside := filepath.Join(root, "a", "b")
	if !pathWithinRoot(inside, root) || !pathWithinRoot(root, root) {
		t.Fatal("pathWithinRoot rejected inside path")
	}
	sibling := filepath.Join(filepath.Dir(root), filepath.Base(root)+"-other")
	if pathWithinRoot(filepath.Join(root, "..", "escape"), root) || pathWithinRoot(sibling, root) {
		t.Fatal("pathWithinRoot accepted escaping path")
	}
	if !samePath(inside, filepath.Join(root, "a", ".", "b")) {
		t.Fatal("samePath rejected cleaned equivalent path")
	}
	if samePath(inside, filepath.Join(root, "a", "c")) {
		t.Fatal("samePath accepted different paths")
	}
}
