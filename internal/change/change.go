// Package change stores advisory SHA-256 results keyed by filesystem change
// records. If a stable version cannot be obtained, callers hash the bytes.
package change

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"github.com/shx-dow/lantern-go/internal/storage"
	"io"
	"os"
	"path/filepath"
	"sync"
)

var lock sync.Mutex

// Bound optional write-behind work. The in-memory key is immediately
// usable, and a dropped or interrupted checkpoint is a cold miss.
var writers = make(chan struct{}, 2)

func persist(path string, data []byte, async bool) {
	if !async {
		_ = storage.WritePrivateFile(path, data)
		return
	}
	if Saver() {
		return
	}
	select {
	case writers <- struct{}{}:
		go func() { defer func() { <-writers }(); _ = storage.WritePrivateFile(path, data) }()
	default:
	}
}

type result struct {
	path   string
	key    [32]byte
	digest string
}

var recent [256]result

// Use 256 direct-mapped slots. Collisions cause misses, never false hits.
func Digest(state string, f *os.File, hash func() (string, error)) (string, error) {
	return digestVersion(state, f, hash, false)
}

// UploadDigest keeps checkpoint synchronization off the transfer path.
func UploadDigest(state string, f *os.File, hash func() (string, error)) (string, error) {
	return digestVersion(state, f, hash, true)
}
func digestVersion(state string, f *os.File, hash func() (string, error), async bool) (string, error) {
	if state == "" || os.Getenv("LANTERN_DELTA") == "off" {
		return hash()
	}
	guard, version := pin(f)
	if guard == nil {
		if os.Getenv("LANTERN_DELTA_TRACE") == "1" {
			fmt.Fprintln(os.Stderr, "index bypass")
		}
		return hash()
	}
	defer guard.Close()
	key := sha256.Sum256([]byte(version))
	path := filepath.Join(state, fmt.Sprintf("change-v1-%02x", key[0]))
	lock.Lock()
	if hit := recent[key[0]]; hit.path == path && hit.key == key {
		lock.Unlock()
		return hit.digest, nil
	}
	lock.Unlock()
	b, err := os.ReadFile(path)
	if err == nil && len(b) == 96 && [32]byte(b[:32]) == key && sha256.Sum256(b[:64]) == [32]byte(b[64:]) {
		if os.Getenv("LANTERN_DELTA_TRACE") == "1" {
			fmt.Fprintln(os.Stderr, "index hit")
		}
		digest := hex.EncodeToString(b[32:64])
		lock.Lock()
		recent[key[0]] = result{path, key, digest}
		lock.Unlock()
		return digest, nil
	}
	digest, err := hash()
	if err != nil {
		return "", err
	}
	sum, e := hex.DecodeString(digest)
	if e == nil && len(sum) == 32 && stamp(guard) == version {
		record := append(key[:], sum...)
		check := sha256.Sum256(record)
		lock.Lock()
		recent[key[0]] = result{path, key, digest}
		lock.Unlock()
		persist(path, append(record, check[:]...), async)
	}
	return digest, nil
}

// TreeHash caches a bounded set of verified hashes without writing one
// checkpoint per directory member. Recheck the open file version on use.
var members [4096]struct{ key, sum [32]byte }

func TreeHash(f *os.File, size int64) ([32]byte, error) {
	guard, ver := pin(f)
	var key [32]byte
	if guard != nil {
		defer guard.Close()
		key = sha256.Sum256([]byte(ver))
		lock.Lock()
		hit := members[int(key[0])*16+int(key[1]&15)]
		lock.Unlock()
		if hit.key == key {
			return hit.sum, nil
		}
	}
	h := sha256.New()
	if _, err := io.CopyN(h, f, size); err != nil {
		return [32]byte{}, err
	}
	sum := [32]byte(h.Sum(nil))
	if guard != nil && stamp(guard) == ver {
		lock.Lock()
		members[int(key[0])*16+int(key[1]&15)] = struct{ key, sum [32]byte }{key, sum}
		lock.Unlock()
	}
	return sum, nil
}

// Keep whole-file download commitments in memory only. The receiver still
// hashes every block and the entire result. Never reuse a digest by path,
// modification time or size alone.
var downloads [256]result

func DownloadDigest(f *os.File, size int64, hash func() (string, error)) (string, error) {
	if os.Getenv("LANTERN_DELTA") == "off" {
		return hash()
	}
	guard, version := pin(f)
	if guard == nil {
		return hash()
	}
	defer guard.Close()
	// The caller may have observed a different size before the pin.
	info, err := guard.Stat()
	if err != nil {
		return "", err
	}
	if info.Size() != size {
		return "", fmt.Errorf("download source changed size")
	}
	key := sha256.Sum256([]byte(version))
	lock.Lock()
	hit := downloads[key[0]]
	lock.Unlock()
	if hit.key == key && hit.digest != "" {
		return hit.digest, nil
	}
	sum, err := hash()
	if err == nil && stamp(guard) == version {
		lock.Lock()
		downloads[key[0]] = result{key: key, digest: sum}
		lock.Unlock()
	}
	return sum, err
}
