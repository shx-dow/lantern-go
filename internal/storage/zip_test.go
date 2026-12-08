package storage

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

func TestZipDirRoundTrip(t *testing.T) {
	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "a.txt"), []byte("hello"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(src, "sub"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "sub", "b.txt"), []byte("world"), 0600); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "out.zip")
	if err := ZipDir(src, dst); err != nil {
		t.Fatal(err)
	}
	r, err := zip.OpenReader(dst)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	names := map[string]bool{}
	for _, f := range r.File {
		names[f.Name] = true
	}
	for _, want := range []string{"a.txt", "sub/", "sub/b.txt"} {
		if !names[want] {
			t.Fatalf("missing %q in %v", want, names)
		}
	}
}

func TestZipDirToTempNamesZip(t *testing.T) {
	src := t.TempDir()
	// ZipDirToTemp uses the source base name; point it at a named subdir.
	named := filepath.Join(src, "project")
	if err := os.Mkdir(named, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(named, "f.txt"), []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	arch, err := ZipDirToTemp(named)
	if err != nil {
		t.Fatal(err)
	}
	defer arch.Close()
	if filepath.Base(arch.Path) != "project.zip" {
		t.Fatalf("zip name = %q, want project.zip", filepath.Base(arch.Path))
	}
	if _, err := os.Stat(arch.Path); err != nil {
		t.Fatal(err)
	}
}

// A push describes what it is about to send, and the receiver verifies that
// description, so the staged archive has to report the size and digest of the
// bytes actually on disk without reading them back.
func TestZipDirToTempReportsSizeAndDigest(t *testing.T) {
	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "a.txt"), []byte("hello"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(src, "sub"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "sub", "b.txt"), []byte("world"), 0600); err != nil {
		t.Fatal(err)
	}

	arch, err := ZipDirToTemp(src)
	if err != nil {
		t.Fatal(err)
	}
	defer arch.Close()

	data, err := os.ReadFile(arch.Path)
	if err != nil {
		t.Fatal(err)
	}
	if arch.Size != int64(len(data)) {
		t.Fatalf("size = %d, want %d", arch.Size, len(data))
	}
	want := sha256.Sum256(data)
	if arch.SHA256 != hex.EncodeToString(want[:]) {
		t.Fatalf("digest = %q, want %q", arch.SHA256, hex.EncodeToString(want[:]))
	}
}
