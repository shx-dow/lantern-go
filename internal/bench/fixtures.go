package bench

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

const defaultSeed uint64 = 0x4c616e7465726e42

// splitMix64 is a tiny deterministic byte stream generator. Keeping the
// generator in this package makes fixture content independent of Go's math/rand
// implementation changes, so hashes are reproducible across toolchains.
type splitMix64 struct{ state uint64 }

func (g *splitMix64) next() uint64 {
	g.state += 0x9e3779b97f4a7c15
	z := g.state
	z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
	z = (z ^ (z >> 27)) * 0x94d049bb133111eb
	return z ^ (z >> 31)
}

func fillDeterministic(w io.Writer, seed uint64, size int64) (int64, error) {
	if size < 0 {
		return 0, fmt.Errorf("negative fixture size %d", size)
	}
	g := &splitMix64{state: seed}
	buf := make([]byte, 64*1024)
	var written int64
	for written < size {
		n := int64(len(buf))
		if remain := size - written; remain < n {
			n = remain
		}
		for i := int64(0); i < n; i += 8 {
			binary.LittleEndian.PutUint64(buf[i:], g.next())
		}
		if _, err := w.Write(buf[:n]); err != nil {
			return written, err
		}
		written += n
	}
	return written, nil
}

func hashFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("open %s: %w", path, err)
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", fmt.Errorf("hash %s: %w", path, err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func createDeterministicFile(path string, size int64, seed uint64) (string, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", fmt.Errorf("create parent for %s: %w", path, err)
	}
	f, err := os.Create(path)
	if err != nil {
		return "", fmt.Errorf("create %s: %w", path, err)
	}
	h := sha256.New()
	if _, err := fillDeterministic(io.MultiWriter(f, h), seed, size); err != nil {
		_ = f.Close()
		return "", fmt.Errorf("write %s: %w", path, err)
	}
	if err := f.Close(); err != nil {
		return "", fmt.Errorf("close %s: %w", path, err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// createDeterministicTree builds a nested directory tree with fileCount files
// whose payloads total totalBytes. It returns relative slash-separated paths
// mapped to their SHA-256 digests.
func createDeterministicTree(root string, totalBytes int64, fileCount int, seed uint64) (map[string]string, error) {
	if fileCount < 1 {
		return nil, fmt.Errorf("directory file count must be at least 1")
	}
	if totalBytes < int64(fileCount) {
		return nil, fmt.Errorf("directory bytes %d must be at least the file count %d", totalBytes, fileCount)
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return nil, fmt.Errorf("create tree root %s: %w", root, err)
	}
	subdirs := []string{"", "alpha", filepath.Join("beta", "nested")}
	want := make(map[string]string, fileCount)
	base := totalBytes / int64(fileCount)
	remainder := totalBytes % int64(fileCount)
	for i := 0; i < fileCount; i++ {
		size := base
		if i == fileCount-1 {
			size += remainder
		}
		rel := fmt.Sprintf("file-%02d.bin", i)
		if sub := subdirs[i%len(subdirs)]; sub != "" {
			rel = filepath.ToSlash(filepath.Join(sub, rel))
		}
		localRel := filepath.FromSlash(rel)
		full := filepath.Join(root, localRel)
		fileSeed := seed ^ (uint64(i+1) * 0x9e3779b97f4a7c15)
		digest, err := createDeterministicFile(full, size, fileSeed)
		if err != nil {
			return nil, err
		}
		want[rel] = digest
	}
	return want, nil
}

// verifyTree checks that root contains exactly the expected regular files
// with the expected digests. Missing, extra, or non-regular entries fail.
func verifyTree(root string, want map[string]string) error {
	info, err := os.Stat(root)
	if err != nil {
		return fmt.Errorf("verify tree root %s: %w", root, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("verify tree root %s is not a directory", root)
	}
	remaining := make(map[string]string, len(want))
	for rel, digest := range want {
		remaining[rel] = digest
	}
	var problems []string
	err = filepath.WalkDir(root, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		relPath, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if relPath == "." {
			return nil
		}
		rel := filepath.ToSlash(relPath)
		if d.IsDir() {
			return nil
		}
		if !d.Type().IsRegular() {
			problems = append(problems, fmt.Sprintf("non-regular entry %s", rel))
			return nil
		}
		expected, ok := remaining[rel]
		if !ok {
			problems = append(problems, fmt.Sprintf("unexpected file %s", rel))
			return nil
		}
		got, err := hashFile(path)
		if err != nil {
			return err
		}
		if !strings.EqualFold(got, expected) {
			problems = append(problems, fmt.Sprintf("digest mismatch for %s: got %s, want %s", rel, got, expected))
		}
		delete(remaining, rel)
		return nil
	})
	if err != nil {
		return err
	}
	if len(remaining) > 0 {
		missing := make([]string, 0, len(remaining))
		for rel := range remaining {
			missing = append(missing, rel)
		}
		sort.Strings(missing)
		problems = append(problems, "missing files: "+strings.Join(missing, ", "))
	}
	if len(problems) > 0 {
		sort.Strings(problems)
		return fmt.Errorf("tree verification failed: %s", strings.Join(problems, "; "))
	}
	return nil
}

func verifyFile(path, wantDigest string, wantSize int64) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("stat %s: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", path)
	}
	if wantSize >= 0 && info.Size() != wantSize {
		return fmt.Errorf("size mismatch for %s: got %d, want %d", path, info.Size(), wantSize)
	}
	got, err := hashFile(path)
	if err != nil {
		return err
	}
	if !strings.EqualFold(got, wantDigest) {
		return fmt.Errorf("digest mismatch for %s: got %s, want %s", path, got, wantDigest)
	}
	return nil
}

// lanternResiduals lists partial download files and resume checkpoints left
// in dir. A completed fetch should leave neither behind.
func lanternResiduals(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range entries {
		name := e.Name()
		if (strings.HasPrefix(name, ".lantern-") && strings.HasSuffix(name, ".part")) ||
			strings.HasSuffix(name, ".lantern-state") ||
			strings.HasPrefix(name, ".lantern-get-") ||
			strings.HasPrefix(name, ".lantern-push-") ||
			strings.HasPrefix(name, ".lantern-unpack-") ||
			strings.HasPrefix(name, ".lantern-replaced-") {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out, nil
}

func samePath(a, b string) bool {
	aa, errA := filepath.Abs(a)
	bb, errB := filepath.Abs(b)
	if errA == nil {
		a = aa
	}
	if errB == nil {
		b = bb
	}
	a = filepath.Clean(a)
	b = filepath.Clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}
