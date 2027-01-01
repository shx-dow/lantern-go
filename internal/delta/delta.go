// Package delta negotiates reusable content for a single authorized upload.
// Payloads still go through the normal whole-file or tree verification.
package delta

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/shx-dow/lantern-go/internal/protocol"
)

const (
	MinSize  = 64 << 10
	window   = 4 << 20
	minChunk = 32 << 10
	maxChunk = 256 << 10
	maxParts = 512
	record   = 4 + sha256.Size
)

// Gear rolling hash. Only chunk boundaries depend on this table. The
// identity used for cache lookup and verification is always SHA-256.
var gear = func() (g [256]uint64) {
	x := uint64(0x9e3779b97f4a7c15)
	for i := range g {
		x ^= x << 13
		x ^= x >> 7
		x ^= x << 17
		g[i] = x
	}
	return
}()

func cut(b []byte) int {
	end := min(maxChunk, len(b))
	var h uint64
	for i := minChunk; i < end; i++ {
		h = h<<1 + gear[b[i]]
		// Shorter average gaps reduce the unchanged tail sent after an edit.
		// Keep the minimum and the protocol maximum unchanged.
		if h>>49 == 0 {
			return i + 1
		}
	}
	return end
}

type Stats struct{ Total, Sent int64 }

func (st Stats) Trace() {
	if os.Getenv("LANTERN_DELTA_TRACE") == "1" {
		fmt.Fprintf(os.Stderr, "lantern delta total=%d sent=%d reused=%d\n", st.Total, st.Sent, st.Total-st.Sent)
	}
}

// Send describes one bounded window. For trees each frame starts a new
// chunk sequence, so a change to one file cannot disturb its neighbours.
func (st *Stats) Send(s io.ReadWriter, frames [][]byte) error {
	var parts [][]byte
	table := make([]byte, 0, 64*record)
	for _, b := range frames {
		for len(b) > 0 {
			if len(parts) >= maxParts {
				return errors.New("too many delta parts")
			}
			n := cut(b)
			sum := sha256.Sum256(b[:n])
			table = binary.BigEndian.AppendUint32(table, uint32(n))
			table = append(table, sum[:]...)
			parts = append(parts, b[:n])
			b = b[n:]
			st.Total += int64(n)
		}
	}
	// Compressed peers expect separate frames for the count and table.
	if err := protocol.WriteFull(s, binary.BigEndian.AppendUint16(nil, uint16(len(parts)))); err != nil {
		return err
	}
	if err := protocol.WriteFull(s, table); err != nil {
		return err
	}
	need := make([]byte, len(parts))
	if _, err := io.ReadFull(s, need); err != nil {
		return err
	}
	for i, v := range need {
		if v > 1 {
			return errors.New("invalid delta request")
		}
		if v == 1 {
			if err := protocol.WriteFull(s, parts[i]); err != nil {
				return err
			}
			st.Sent += int64(len(parts[i]))
		}
	}
	return nil
}

func (c *Cache) Receive(s io.ReadWriter, b []byte) error {
	var head [2]byte
	if _, err := io.ReadFull(s, head[:]); err != nil {
		return err
	}
	n := int(binary.BigEndian.Uint16(head[:]))
	if n == 0 || n > maxParts {
		return errors.New("invalid delta part count")
	}
	table := make([]byte, n*record)
	if _, err := io.ReadFull(s, table); err != nil {
		return err
	}
	need := make([]byte, n)
	parts := make([][]byte, n)
	seen := make(map[[32]byte]int, n)
	for i := range n {
		size := int(binary.BigEndian.Uint32(table[i*record:]))
		if size <= 0 || size > maxChunk || size > len(b) {
			return errors.New("invalid delta part length")
		}
		parts[i], b = b[:size], b[size:]
		key := [32]byte(table[i*record+4:][:32])
		if j, ok := seen[key]; ok {
			if len(parts[j]) != size {
				return errors.New("inconsistent duplicate length")
			}
			continue
		}
		seen[key] = i
		if !c.load(key, parts[i]) {
			need[i] = 1
		}
	}
	if len(b) != 0 {
		return errors.New("incomplete delta window")
	}
	if err := protocol.WriteFull(s, need); err != nil {
		return err
	}
	for i, part := range parts {
		key := [32]byte(table[i*record+4:][:32])
		if j := seen[key]; j != i {
			copy(part, parts[j])
			continue
		}
		if need[i] == 0 {
			continue
		}
		if _, err := io.ReadFull(s, part); err != nil {
			return err
		}
		if sha256.Sum256(part) != key {
			return errors.New("delta digest mismatch")
		}
		c.save(key, part)
	}
	return nil
}

func (st *Stats) SendFile(s io.ReadWriter, src io.Reader, size int64) (int64, error) {
	buf := make([]byte, min(size, window))
	for st.Total < size {
		part := buf[:min(size-st.Total, window)]
		if _, err := io.ReadFull(src, part); err != nil {
			return st.Total, err
		}
		if err := st.Send(s, [][]byte{part}); err != nil {
			return st.Total, err
		}
	}
	return st.Total, nil
}

func (c *Cache) ReceiveFile(s io.ReadWriter, dst io.Writer, size int64) (int64, error) {
	buf := make([]byte, min(size, window))
	var done int64
	for done < size {
		part := buf[:min(size-done, window)]
		if err := c.Receive(s, part); err != nil {
			return done, err
		}
		if err := protocol.WriteFull(dst, part); err != nil {
			return done, err
		}
		done += int64(len(part))
	}
	return done, nil
}

// Empty reports whether there is anything to request selectively.
func (c *Cache) Empty() bool { return c != nil && len(c.index) == 0 }

// Seed indexes a normal first transfer locally, without a chunk offer and
// round trip per window. Hits are still verified on every subsequent read.
func (c *Cache) Seed(b []byte) {
	for len(b) > 0 && !c.disabled && len(c.index) < maxRecords && c.end < fileLimit {
		n := cut(b)
		key := sha256.Sum256(b[:n])
		if _, ok := c.index[key]; !ok {
			c.save(key, b[:n])
		}
		b = b[n:]
	}
}

// SeedFile keeps complete windows reusable even when the stream ends early.
func (c *Cache) SeedFile(src io.Reader, dst io.Writer, size int64) (int64, error) {
	// Overlap local cache construction with the next network read and
	// staging write. Join the sole worker on every exit, including EOF.
	buf := make([]byte, min(window, size))
	var spare []byte
	var work chan []byte
	if size > window {
		spare = make([]byte, min(window, size-window))
		work = make(chan []byte)
		joined := make(chan struct{})
		go func() {
			defer close(joined)
			for part := range work {
				c.Seed(part)
			}
		}()
		defer func() { close(work); <-joined }()
	}
	var done int64
	for done < size {
		part := buf[:min(window, size-done)]
		if _, err := io.ReadFull(src, part); err != nil {
			return done, err
		}
		if err := protocol.WriteFull(dst, part); err != nil {
			return done, err
		}
		if work == nil {
			c.Seed(part)
		} else {
			work <- part
			buf, spare = spare, buf
		}
		done += int64(len(part))
	}
	return done, nil
}
