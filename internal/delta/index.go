package delta

import (
	"crypto/sha256"
	"encoding/binary"
	"io"
	"os"
	"path/filepath"
)

// A compact checkpoint avoids a random read per chunk on daemon restart.
// It is disposable. A torn index falls back to scanning the block log;
// even a stale but well-formed offset has to pass load's content check.
const indexEntry = sha256.Size + 8 + 4
const indexHeader = 8 + sha256.Size

func (c *Cache) restoreIndex(info os.FileInfo) bool {
	if info == nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > fileLimit {
		return false
	}
	name := filepath.Base(c.id) + ".idx"
	fi, err := c.dir.Lstat(name)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() < indexHeader+indexEntry || fi.Size() > indexHeader+indexEntry*maxRecords || (fi.Size()-indexHeader)%indexEntry != 0 {
		return false
	}
	f, err := c.dir.Open(name)
	if err != nil {
		return false
	}
	defer f.Close()
	b := make([]byte, fi.Size())
	if _, err := io.ReadFull(f, b); err != nil || binary.BigEndian.Uint64(b) != uint64(info.Size()) || sha256.Sum256(b[indexHeader:]) != [32]byte(b[8:indexHeader]) {
		return false
	}
	entries := make(map[[32]byte]location, (len(b)-indexHeader)/indexEntry)
	for b = b[indexHeader:]; len(b) > 0; b = b[indexEntry:] {
		off := int64(binary.BigEndian.Uint64(b[32:]))
		n := int(binary.BigEndian.Uint32(b[40:]))
		if n <= 0 || n > maxChunk || off < record || off > info.Size()-int64(n) {
			return false
		}
		entries[[32]byte(b[:32])] = location{off, n}
	}
	c.end, c.index = info.Size(), entries
	return true
}

func (c *Cache) saveIndex() {
	name := filepath.Base(c.id) + ".idx"
	b := make([]byte, indexHeader, indexHeader+indexEntry*len(c.index))
	binary.BigEndian.PutUint64(b, uint64(c.end))
	for key, loc := range c.index {
		b = append(b, key[:]...)
		b = binary.BigEndian.AppendUint64(b, uint64(loc.offset))
		b = binary.BigEndian.AppendUint32(b, uint32(loc.length))
	}
	sum := sha256.Sum256(b[indexHeader:])
	copy(b[8:], sum[:])
	_ = c.dir.Remove(name)
	f, err := c.dir.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err == nil {
		_, _ = f.Write(b)
		_ = f.Close()
	}
}
