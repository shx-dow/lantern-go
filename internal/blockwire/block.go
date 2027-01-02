// Package blockwire adds optional independent Snappy blocks to a payload.
// Control messages and acknowledgements stay on the original stream.
package blockwire

import (
	"encoding/binary"
	"errors"
	"io"

	"github.com/golang/snappy"
	"github.com/shx-dow/lantern-go/internal/protocol"
)

const (
	MinSize    = 64 << 10
	maxBlock   = (256 << 10) + 32 // one file frame including its SHA-256 prefix
	sampleSize = 4096
	raw        = uint32(1 << 31)
)

// Sample the beginning and middle before giving up adaptive striping on a
// download. An unsuccessful probe always leaves the original stream usable.
func Useful(r io.ReaderAt, size int64) bool {
	if size < MinSize {
		return false
	}
	var sample [sampleSize]byte
	scratch := make([]byte, snappy.MaxEncodedLen(sampleSize))
	for _, off := range []int64{0, size / 2} {
		if _, err := r.ReadAt(sample[:], off); err == nil && worth(sample[:], scratch) {
			return true
		}
	}
	return false
}

func worth(p, scratch []byte) bool {
	return len(snappy.Encode(scratch, p))*8 <= len(p)*7
}

type Writer struct {
	W         io.Writer
	scratch   []byte
	WireBytes int64
}

// Each block carries a big-endian encoded length. Bit 31 marks raw bytes.
// Sampling avoids encoding whole incompressible blocks. The second check
// prevents a repetitive prefix from forcing expansion of a mixed block.
func (w *Writer) Write(p []byte) (int, error) {
	n := 0
	for len(p) > 0 {
		b := p[:min(maxBlock, len(p))]
		data := b
		tag := raw
		if len(b) >= sampleSize {
			need := snappy.MaxEncodedLen(sampleSize)
			if cap(w.scratch) < need {
				w.scratch = make([]byte, need)
			}
			if worth(b[:sampleSize], w.scratch) {
				if need := snappy.MaxEncodedLen(len(b)); cap(w.scratch) < need {
					w.scratch = make([]byte, need)
				}
				encoded := snappy.Encode(w.scratch, b)
				if len(encoded)*8 <= len(b)*7 {
					data = encoded
					tag = 0
				}
			}
		}
		var head [4]byte
		binary.BigEndian.PutUint32(head[:], tag|uint32(len(data)))
		if err := protocol.WriteFull(w.W, head[:]); err != nil {
			return n, err
		}
		if err := protocol.WriteFull(w.W, data); err != nil {
			return n, err
		}
		w.WireBytes += int64(len(data) + 4)
		n += len(b)
		p = p[len(b):]
	}
	return n, nil
}

type Reader struct {
	R io.Reader
	// Remaining is the exact decoded byte budget. For interactive tree
	// transfers each Read is bounded instead by the current protocol field.
	Remaining                 int64
	Tree                      bool
	WireBytes                 int64
	encoded, decoded, pending []byte
}

var errBlock = errors.New("invalid compressed payload block")

func resize(b []byte, n int) []byte {
	if cap(b) < n {
		return make([]byte, n)
	}
	return b[:n]
}

func (r *Reader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if len(r.pending) == 0 {
		limit := min(int64(maxBlock), r.Remaining)
		if r.Tree {
			limit = min(int64(maxBlock), int64(len(p)))
		}
		if limit == 0 {
			return 0, io.EOF
		}
		var head [4]byte
		if _, err := io.ReadFull(r.R, head[:]); err != nil {
			return 0, err
		}
		tag := binary.BigEndian.Uint32(head[:])
		n := int(tag &^ raw)
		if n == 0 || int64(n) > limit {
			return 0, errBlock
		}
		// When a whole block fits, fill the caller's final frame directly.
		// Smaller reads retain the buffered path for leftover bytes.
		if tag&raw != 0 && len(p) >= n {
			if _, err := io.ReadFull(r.R, p[:n]); err != nil {
				return 0, err
			}
			r.WireBytes += int64(n + 4)
			if !r.Tree {
				r.Remaining -= int64(n)
			}
			return n, nil
		}
		r.encoded = resize(r.encoded, n)
		if _, err := io.ReadFull(r.R, r.encoded); err != nil {
			return 0, err
		}
		r.WireBytes += int64(n + 4)
		if tag&raw != 0 {
			r.pending = r.encoded
		} else {
			size, err := snappy.DecodedLen(r.encoded)
			if err != nil || size <= n || int64(size) > limit {
				return 0, errBlock
			}
			if len(p) >= size {
				if _, err := snappy.Decode(p[:size], r.encoded); err != nil {
					return 0, err
				}
				if !r.Tree {
					r.Remaining -= int64(size)
				}
				return size, nil
			}
			r.decoded = resize(r.decoded, size)
			if _, err := snappy.Decode(r.decoded, r.encoded); err != nil {
				return 0, err
			}
			r.pending = r.decoded
		}
	}
	n := copy(p, r.pending)
	r.pending = r.pending[n:]
	if !r.Tree {
		r.Remaining -= int64(n)
	}
	return n, nil
}
