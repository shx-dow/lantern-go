// Package filewire defines the binary body shared by the FS and HTTP download paths.
package filewire

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
)

const (
	MediaType = "application/vnd.lantern.download.v1"
	Block     = 256 << 10
)

// Length includes one SHA-256 prefix for each nonempty block.
func Length(size int64) (int64, error) {
	if size < 0 {
		return 0, errors.New("negative download size")
	}
	if size == 0 {
		return 0, nil
	}
	overhead := ((size-1)/Block + 1) * sha256.Size
	if size > math.MaxInt64-overhead {
		return 0, errors.New("download size overflow")
	}
	return size + overhead, nil
}

// HashSource overlaps sequential disk reads with the initial whole-file
// hash. The sender still commits to that digest before streaming any frames.
func HashSource(r io.Reader, size int64) (string, error) {
	h := sha256.New()
	err := pipeline(size, func(frame []byte, _ int64) error {
		_, err := io.ReadFull(r, frame[sha256.Size:])
		return err
	}, func(frame []byte) error {
		_, err := h.Write(frame[sha256.Size:])
		return err
	})
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Send overlaps reading and hashing the next block with writing the current
// one. Wait for the writer before reusing its buffer or returning the stream.
func Send(w io.Writer, r io.Reader, size int64) error {
	return pipeline(size, func(frame []byte, offset int64) error {
		data := frame[sha256.Size:]
		if _, err := io.ReadFull(r, data); err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		copy(frame, sum[:])
		return nil
	}, func(frame []byte) error { return writeAll(w, frame) })
}

func writeAll(w io.Writer, data []byte) error {
	n, err := w.Write(data)
	if err == nil && n != len(data) {
		return io.ErrShortWrite
	}
	return err
}

// Retain at most four dual-frame buffers. No data from a previous
// transfer is exposed: prepare must fill a frame before commit.
var buffers = make(chan []byte, 4)

func acquire() []byte {
	select {
	case b := <-buffers:
		return b
	default:
		return make([]byte, 2*(Block+sha256.Size))
	}
}
func release(b []byte) {
	clear(b)
	select {
	case buffers <- b:
	default:
	}
}

// pipeline alternates two owned buffers. Exactly one worker commits frames
// in order while the caller prepares the next one. Join it before returning
// even if the next read or digest check fails.
func pipeline(size int64, prepare func([]byte, int64) error, commit func([]byte) error) error {
	if _, err := Length(size); err != nil {
		return err
	}
	if size == 0 {
		return nil
	}
	if size <= Block {
		buf := make([]byte, size+sha256.Size)
		if err := prepare(buf, 0); err != nil {
			return err
		}
		return commit(buf)
	}
	pair := acquire()
	defer release(pair)
	const length = Block + sha256.Size
	buf, spare := pair[:length:length], pair[length:]
	frames := make(chan []byte)
	done := make(chan error, 1)
	defer close(frames)
	go func() {
		for frame := range frames {
			done <- commit(frame)
		}
	}()
	for offset := int64(0); offset < size; {
		n := min(size-offset, Block)
		frame := buf[:sha256.Size+n]
		err := prepare(frame, offset)
		if offset != 0 {
			if writeErr := <-done; writeErr != nil {
				return writeErr
			}
		}
		if err != nil {
			return err
		}
		frames <- frame
		buf, spare = spare, buf
		offset += n
	}
	return <-done
}

// Receive writes verified blocks to an unpublished staging file. Only a
// successful return authorizes the caller to publish it.
func Receive(w io.Writer, r io.Reader, size int64, digest string) error {
	expected, err := hex.DecodeString(digest)
	if err != nil || len(expected) != sha256.Size {
		return errors.New("invalid whole-file digest")
	}
	h := sha256.New()
	err = pipeline(size, func(frame []byte, offset int64) error {
		if _, err := io.ReadFull(r, frame); err != nil {
			return fmt.Errorf("download at offset %d: %w", offset, err)
		}
		sum := sha256.Sum256(frame[sha256.Size:])
		if !bytes.Equal(frame[:sha256.Size], sum[:]) {
			return fmt.Errorf("digest mismatch at offset %d", offset)
		}
		return nil
	}, func(frame []byte) error {
		data := frame[sha256.Size:]
		h.Write(data)
		return writeAll(w, data)
	})
	if err != nil {
		return err
	}
	if !bytes.Equal(expected, h.Sum(nil)) {
		return errors.New("whole-file digest mismatch; the source may have changed during download")
	}
	return nil
}
