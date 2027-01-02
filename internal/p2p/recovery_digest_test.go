package p2p

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// Compare the parallel walk to an independently constructed v1 byte stream.
// Include two batch boundaries and content whose lengths vary by file.
func TestRecoveryDigestOrder(t *testing.T) {
	root := t.TempDir()
	h := sha256.New()
	header := func(name, kind string) {
		fi, err := os.Stat(filepath.Join(root, name))
		if err != nil {
			t.Fatal(err)
		}
		writeDigestString(h, kind)
		writeDigestString(h, name)
		var perm [4]byte
		binary.BigEndian.PutUint32(perm[:], uint32(fi.Mode().Perm()))
		h.Write(perm[:])
	}
	header(".", "d")
	var total int64
	for i := 0; i < 131; i++ {
		name := fmt.Sprintf("%03d", i)
		data := []byte(fmt.Sprintf("%0*d", 1+i%17, i))
		if err := os.WriteFile(filepath.Join(root, name), data, 0600); err != nil {
			t.Fatal(err)
		}
		header(name, "f")
		sum := sha256.Sum256(data)
		writeDigestBytes(h, sum[:])
		var n [8]byte
		binary.BigEndian.PutUint64(n[:], uint64(len(data)))
		h.Write(n[:])
		total += int64(len(data))
	}
	digest, count, size, err := treeDigest(root)
	if err != nil || count != 131 || size != total || digest != fmt.Sprintf("%x", h.Sum(nil)) {
		t.Fatalf("incompatible recovery digest %s %d %d %v", digest, count, size, err)
	}
}

func TestRecoveryMemberReplacement(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "file")
	writeFile(t, path, "old")
	before, err := os.Lstat(path)
	if err != nil || !os.SameFile(before, before) {
		t.Fatal("missing original identity", err)
	}
	if err = os.Rename(path, path+".old"); err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, "new")
	// Match all metadata checked by checkRecoveryMember except file identity.
	if err := os.Chtimes(path, before.ModTime(), before.ModTime()); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if checkRecoveryMember(f, before) == nil {
		t.Fatal("accepted replacement")
	}
}
