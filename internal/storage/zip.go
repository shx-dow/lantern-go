package storage

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// ZipDir archives src (a directory) into dstZip, storing paths relative to
// src with deflate compression. Symlinks are skipped so archives can never
// escape the source tree on extraction. Empty directories are preserved.
func ZipDir(src, dstZip string) error {
	_, _, err := zipDir(src, dstZip)
	return err
}

// zipDir is ZipDir with the size and digest of the finished archive, computed
// as it is written. A push needs both before it sends anything: the receiver
// verifies the digest it is given, so reading the archive back just to hash it
// would be a second full pass over the bytes.
func zipDir(src, dstZip string) (size int64, digest string, err error) {
	out, err := os.OpenFile(dstZip, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, PublicFilePerm)
	if err != nil {
		return 0, "", fmt.Errorf("create archive: %w", err)
	}
	hasher := sha256.New()
	counted := &countWriter{w: out}
	zw := zip.NewWriter(io.MultiWriter(hasher, counted))
	err = filepath.WalkDir(src, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			_, err := zw.CreateHeader(&zip.FileHeader{Name: rel + "/", Method: zip.Store})
			return err
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		if !fi.Mode().IsRegular() {
			return nil
		}
		w, err := zw.CreateHeader(&zip.FileHeader{Name: rel, Method: zip.Deflate})
		if err != nil {
			return err
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(w, f)
		closeErr := f.Close()
		if copyErr != nil {
			return copyErr
		}
		return closeErr
	})
	if closeErr := zw.Close(); err == nil {
		err = closeErr
	}
	if outErr := out.Close(); err == nil {
		err = outErr
	}
	if err != nil {
		return 0, "", fmt.Errorf("zip %s: %w", src, err)
	}
	return counted.n, hex.EncodeToString(hasher.Sum(nil)), nil
}

// countWriter counts the bytes written through it.
type countWriter struct {
	w io.Writer
	n int64
}

func (c *countWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}

// Archive is a staged zip of a directory. It carries the size and digest of the
// file on disk so a push can describe what it is sending without reading it
// back, and Close removes the staging directory.
type Archive struct {
	Path   string
	Size   int64
	SHA256 string

	cleanup func()
}

// Close removes the staging directory. It is safe to call more than once.
func (a *Archive) Close() error {
	if a.cleanup == nil {
		return nil
	}
	cleanup := a.cleanup
	a.cleanup = nil
	cleanup()
	return nil
}

// ZipDirToTemp archives src into <tmpdir>/<base>.zip. Callers serve the zip as
// a regular single-file share, or push it as one streamed write; receivers get
// "<base>.zip". Close the returned Archive to remove the staging directory.
func ZipDirToTemp(src string) (*Archive, error) {
	base := strings.TrimSuffix(filepath.Base(filepath.Clean(src)), "/")
	if base == "" || base == "." || base == "/" {
		return nil, fmt.Errorf("invalid directory %q", src)
	}
	stage, err := os.MkdirTemp("", "lantern-dir-*")
	if err != nil {
		return nil, fmt.Errorf("stage dir: %w", err)
	}
	archive := &Archive{Path: filepath.Join(stage, base+".zip"), cleanup: func() { _ = os.RemoveAll(stage) }}
	size, digest, err := zipDir(src, archive.Path)
	if err != nil {
		archive.Close()
		return nil, err
	}
	archive.Size = size
	archive.SHA256 = digest
	return archive, nil
}
