package filewire

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io"
	"math"
	"testing"
)

func TestFraming(t *testing.T) {
	for _, n := range []int{0, 1, Block - 1, Block, Block + 1, 3*Block + 1} {
		data := bytes.Repeat([]byte{0xff}, n)
		digest := fmt.Sprintf("%x", sha256.Sum256(data))
		var wire, out bytes.Buffer
		if err := Send(&wire, bytes.NewReader(data), int64(n)); err != nil {
			t.Fatal(err)
		}
		length, err := Length(int64(n))
		if err != nil || int64(wire.Len()) != length {
			t.Fatalf("length for %d: %d, %v", n, length, err)
		}
		if err := Receive(&out, bytes.NewReader(wire.Bytes()), int64(n), digest); err != nil || !bytes.Equal(data, out.Bytes()) {
			t.Fatalf("round trip for %d: %v", n, err)
		}
		if n == 0 {
			continue
		}
		if err := Receive(io.Discard, bytes.NewReader(wire.Bytes()[:length-1]), int64(n), digest); err == nil {
			t.Fatal("accepted truncation")
		}
		wire.Bytes()[0] ^= 1
		out.Reset()
		if err := Receive(&out, &wire, int64(n), digest); err == nil || out.Len() != 0 {
			t.Fatal("published corrupt block")
		}
	}
	for _, size := range []int64{-1, math.MaxInt64} {
		if _, err := Length(size); err == nil {
			t.Fatal("invalid size accepted")
		}
	}
}

func BenchmarkDownloadPipeline(b *testing.B) {
	data := make([]byte, 16<<20)
	digest := fmt.Sprintf("%x", sha256.Sum256(data))
	b.SetBytes(int64(len(data)))
	b.ReportAllocs()
	for b.Loop() {
		r, w := io.Pipe()
		go func() { w.CloseWithError(Send(w, bytes.NewReader(data), int64(len(data)))) }()
		err := Receive(io.Discard, r, int64(len(data)), digest)
		r.Close()
		if err != nil {
			b.Fatal(err)
		}
	}
}

type shortSink struct{}

func (shortSink) Write(data []byte) (int, error) { return len(data) - 1, nil }

func TestPipelinePropagatesWriteFailure(t *testing.T) {
	data := make([]byte, 3*Block)
	if err := Send(shortSink{}, bytes.NewReader(data), int64(len(data))); err != io.ErrShortWrite {
		t.Fatalf("send: %v", err)
	}
	var wire bytes.Buffer
	if err := Send(&wire, bytes.NewReader(data), int64(len(data))); err != nil {
		t.Fatal(err)
	}
	if err := Receive(shortSink{}, &wire, int64(len(data)), fmt.Sprintf("%x", sha256.Sum256(data))); err != io.ErrShortWrite {
		t.Fatalf("receive: %v", err)
	}
}

func TestHashSource(t *testing.T) {
	for _, size := range []int{0, 1, Block, Block + 1, 3*Block + 17} {
		data := bytes.Repeat([]byte{0x81}, size)
		sum, err := HashSource(bytes.NewReader(data), int64(size))
		if err != nil || sum != fmt.Sprintf("%x", sha256.Sum256(data)) {
			t.Fatal(size, sum, err)
		}
		if _, err := HashSource(bytes.NewReader(data), int64(size)+1); err == nil {
			t.Fatal("accepted a short source")
		}
	}
}

func TestLargeFrameAccounting(t *testing.T) {
	const size int64 = 100 << 30
	for _, n := range []int64{size - 1, size, size + 1} {
		got, err := Length(n)
		if err != nil || got != n+((n+Block-1)/Block)*sha256.Size {
			t.Fatal(n, got, err)
		}
	}
}

func TestPipelineJoinsCommitBeforePrepareError(t *testing.T) {
	// A prior commit failure takes precedence over a later prepare error.
	err := pipeline(Block+1, func(_ []byte, offset int64) error {
		if offset != 0 {
			return io.ErrUnexpectedEOF
		}
		return nil
	}, func([]byte) error { return io.ErrClosedPipe })
	if err != io.ErrClosedPipe {
		t.Fatalf("lost previous commit error: %v", err)
	}
}
