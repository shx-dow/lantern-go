package p2p

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/shx-dow/lantern-go/internal/filewire"
)

func TestAdaptiveThresholds(t *testing.T) {
	for d, want := range map[time.Duration]bool{0: false, 40 * time.Millisecond: false, 41 * time.Millisecond: true, 250 * time.Millisecond: true, time.Second: false} {
		if useSecondStream(d) != want {
			t.Fatalf("probe %v", d)
		}
	}
}

func TestAdaptiveTransfer(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "large")
	data := make([]byte, parallelMinimum+filewire.Block+37)
	for i := range data {
		data[i] = byte(i/filewire.Block + 1)
	}
	writeFile(t, path, string(data))
	node, pi := fsPair(t, root)
	for _, mode := range []string{"2", "1"} {
		t.Setenv("LANTERN_DOWNLOAD_STREAMS", mode)
		err := node.DownloadFS(fsCtx(t), pi, path, func(n int64, d string, r io.Reader) error {
			if d != digestOfBytes(data) || n != int64(len(data)) {
				t.Fatal("wrong source metadata")
			}
			if err := filewire.Receive(io.Discard, r, n, d); err != nil {
				return err
			}
			a, ok := r.(*io.LimitedReader).R.(*adaptiveReader)
			if mode == "1" && ok {
				t.Fatal("single mode negotiated striping")
			}
			if mode == "2" && canParallelize() && (!ok || a.secondary == nil) {
				t.Fatal("missing second stream")
			}
			return nil
		})
		if err != nil {
			t.Fatalf("mode %s: %v", mode, err)
		}
	}
}

type duplex struct {
	io.Reader
	io.Writer
}

func TestAdaptiveFallback(t *testing.T) {
	t.Setenv("LANTERN_DOWNLOAD_STREAMS", "2")
	var choice bytes.Buffer
	data := bytes.Repeat([]byte{7}, probeWire+99)
	a := newAdaptiveReader(duplex{bytes.NewReader(data), &choice}, func() (io.ReadCloser, error) { return nil, errors.New("unavailable") })
	got, err := io.ReadAll(a)
	if err != nil || !bytes.Equal(data, got) || !bytes.Equal(choice.Bytes(), []byte{1}) {
		t.Fatalf("selection %v: %v", choice.Bytes(), err)
	}
}

func TestAdaptiveTruncatedStripe(t *testing.T) {
	t.Setenv("LANTERN_DOWNLOAD_STREAMS", "2")
	primary := bytes.NewReader(make([]byte, probeWire+2*frameSize))
	a := newAdaptiveReader(duplex{primary, io.Discard}, func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader([]byte{1})), nil })
	defer a.Close()
	n, err := io.CopyN(io.Discard, a, probeWire+3*frameSize)
	if err == nil || n != probeWire+frameSize+1 {
		t.Fatalf("short lane silently accepted: %d %v", n, err)
	}
}

func TestAdaptiveStripeChecksPathAndSize(t *testing.T) {
	root := t.TempDir()
	node, pi := fsPair(t, root)
	for _, dir := range []string{root, t.TempDir()} {
		path := filepath.Join(dir, "test.bin")
		writeFile(t, path, "")
		if err := os.Truncate(path, parallelMinimum); err != nil {
			t.Fatal(err)
		}
		size := int64(parallelMinimum)
		if dir == root {
			size++
		}
		if stream, err := node.openStripe(fsCtx(t), pi, path, size); err == nil {
			stream.Close()
			t.Fatal("secondary stream accepted invalid path or size")
		}
	}
}

func TestConsistentProbe(t *testing.T) {
	for _, tt := range []struct {
		first, total time.Duration
		want         bool
	}{{50, 100, true}, {1, 100, false}, {99, 100, false}, {10, 20, false}, {150, 300, false}} {
		if consistentProbe(tt.total*time.Millisecond, tt.first*time.Millisecond) != tt.want {
			t.Fatal(tt)
		}
	}
}

func TestStripeCost(t *testing.T) {
	if stripeWorthwhile(50*time.Millisecond, 150*time.Millisecond, 28<<20) {
		t.Fatal("too little work for handshake")
	}
	if !stripeWorthwhile(50*time.Millisecond, time.Millisecond, 28<<20) {
		t.Fatal("rejected short handshake")
	}
}

func TestAdaptiveShortFinalFrameOnEitherLane(t *testing.T) {
	t.Setenv("LANTERN_DOWNLOAD_STREAMS", "2")
	for _, full := range []int{1, 2} {
		primary := bytes.Repeat([]byte{1}, probeWire+frameSize)
		secondary := bytes.Repeat([]byte{2}, frameSize)
		tail := bytes.Repeat([]byte{3}, 32+37)
		want := append([]byte(nil), primary...)
		if full == 1 {
			secondary = tail
		} else {
			primary = append(primary, tail...)
			want = append(want, secondary...)
		}
		want = append(want, tail...)
		a := newAdaptiveReader(duplex{bytes.NewReader(primary), io.Discard}, func() (io.ReadCloser, error) {
			return io.NopCloser(bytes.NewReader(secondary)), nil
		})
		a.remainingBytes = int64(full*filewire.Block + 37)
		got, err := io.ReadAll(io.LimitReader(a, int64(len(want))))
		a.Close()
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("%d full frames before tail: got %d bytes, %v", full, len(got), err)
		}
	}
}
