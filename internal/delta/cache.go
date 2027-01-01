package delta

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// A private, bounded receiver-side index. Each record contains a SHA-256
// digest, length and the bytes needed to resume even before publication.
// Files are scoped to one sender and destination. Only verified, locally
// rehashed data can satisfy a hit. No cache bytes are sent back to a peer.
const (
	cacheDir   = "delta-v1"
	slots      = 4
	fileLimit  = 132 << 20
	maxRecords = 16384
	expiry     = 24 * time.Hour
)

var mu sync.Mutex
var active = map[string]bool{}

// Keep at most one hot index per cache slot across requests. The logs
// remain the persistent index. Reuse offsets only for the same log version,
// and still verify every hit against the sender's SHA-256.
type hotIndex struct {
	info  os.FileInfo
	index map[[32]byte]location
}

var hot = map[string]hotIndex{}

type location struct {
	offset int64
	length int
}
type Cache struct {
	f        *os.File
	id       string
	index    map[[32]byte]location
	end      int64
	disabled bool
	dir      *os.Root
	dirty    bool
}

// Open falls back to a full transfer on contention or unavailable storage.
func Open(state, peer, dest string) *Cache {
	mu.Lock()
	defer mu.Unlock()
	if state == "" || peer == "" {
		return nil
	}
	name := fmt.Sprintf("%x.blocks", sha256.Sum256([]byte(peer+"\x00"+dest)))
	id := filepath.Join(state, cacheDir, name)
	if active[id] {
		return nil
	}
	root, err := os.OpenRoot(state)
	if err != nil {
		return nil
	}
	defer root.Close()
	if err := root.Mkdir(cacheDir, 0700); err != nil && !os.IsExist(err) {
		return nil
	}
	info, err := root.Lstat(cacheDir)
	if err != nil || !info.IsDir() {
		return nil
	}
	dir, err := root.OpenRoot(cacheDir)
	if err != nil {
		return nil
	}
	keepDir := false
	defer func() {
		if !keepDir {
			dir.Close()
		}
	}()
	d, err := dir.Open(".")
	if err != nil {
		return nil
	}
	entries, err := d.Readdir(-1)
	d.Close()
	if err != nil {
		return nil
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].ModTime().Before(entries[j].ModTime()) })
	count := 0
	exists := false
	var victims []string
	for _, entry := range entries {
		k := entry.Name()
		if len(k) != len(name) || !strings.HasSuffix(k, ".blocks") {
			continue
		}
		if !entry.Mode().IsRegular() {
			return nil
		}
		busy := active[filepath.Join(state, cacheDir, k)]
		if !busy && (time.Since(entry.ModTime()) > expiry || entry.Size() > fileLimit) {
			_ = dir.Remove(k + ".idx")
			delete(hot, filepath.Join(state, cacheDir, k))
			if dir.Remove(k) != nil {
				return nil
			}
			continue
		}
		count++
		if k == name {
			exists = true
		} else if !busy {
			victims = append(victims, k)
		}
	}
	if !exists && count >= slots {
		if len(victims) == 0 {
			return nil
		}
		_ = dir.Remove(victims[0] + ".idx")
		delete(hot, filepath.Join(state, cacheDir, victims[0]))
		if dir.Remove(victims[0]) != nil {
			return nil
		}
	}
	f, err := dir.OpenFile(name, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil
	}
	c := &Cache{dir: dir, f: f, id: id, index: make(map[[32]byte]location)}
	last, ok := hot[id]
	delete(hot, id)
	if info, err := f.Stat(); ok && err == nil && os.SameFile(last.info, info) && info.Size() == last.info.Size() && info.ModTime().Equal(last.info.ModTime()) {
		c.end = info.Size()
		c.index = last.index
	} else if !c.restoreIndex(info) && !c.scan() {
		f.Close()
		return nil
	}
	keepDir = true
	active[id] = true
	return c
}

// Ignore an incomplete tail left by an interrupted write. The index is
// advisory, so a corrupt record can only cause a miss.
func (c *Cache) scan() bool {
	info, err := c.f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > fileLimit {
		return false
	}
	c.dirty = true
	var h [record]byte
	for i := 0; c.end+record <= info.Size() && i < maxRecords; i++ {
		if _, err := c.f.ReadAt(h[:], c.end); err != nil {
			return false
		}
		n := int64(binary.BigEndian.Uint32(h[:]))
		if n <= 0 || n > maxChunk || c.end+record+n > info.Size() {
			break
		}
		c.index[[32]byte(h[4:])] = location{c.end + record, int(n)}
		c.end += record + n
	}
	return c.end == info.Size() || c.f.Truncate(c.end) == nil
}

func (c *Cache) Close() {
	if c == nil {
		return
	}
	mu.Lock()
	defer mu.Unlock()
	if c.f == nil {
		return
	}
	if info, err := c.f.Stat(); err == nil && !c.disabled && info.Size() == c.end && len(c.index) > 0 {
		if len(hot) >= slots {
			for key := range hot {
				delete(hot, key)
				break
			}
		}
		if c.dirty {
			c.saveIndex()
		}
		hot[c.id] = hotIndex{info, c.index}
	}
	c.dir.Close()
	c.f.Close()
	c.f = nil
	delete(active, c.id)
}

func (c *Cache) load(key [32]byte, part []byte) bool {
	loc, ok := c.index[key]
	if !ok || loc.length != len(part) {
		return false
	}
	if _, err := c.f.ReadAt(part, loc.offset); err != nil {
		return false
	}
	return sha256.Sum256(part) == key
}

func (c *Cache) save(key [32]byte, part []byte) {
	if c.disabled || len(c.index) >= maxRecords || c.end+int64(record+len(part)) > fileLimit {
		return
	}
	var h [record]byte
	binary.BigEndian.PutUint32(h[:], uint32(len(part)))
	copy(h[4:], key[:])
	if _, err := c.f.WriteAt(h[:], c.end); err != nil {
		c.disabled = true
		return
	}
	if _, err := c.f.WriteAt(part, c.end+record); err != nil {
		c.disabled = true
		return
	}
	c.dirty = true
	c.index[key] = location{c.end + record, len(part)}
	c.end += int64(record + len(part))
}
