package p2p

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/shx-dow/lantern-go/internal/change"
	"github.com/shx-dow/lantern-go/internal/filewire"
	"github.com/shx-dow/lantern-go/internal/protocol"
)

const (
	opStripe        Op = "download-stripe-v1"
	parallelMinimum    = 32 << 20
	probeSize          = 4 << 20
	frameSize          = filewire.Block + sha256.Size
	probeWire          = probeSize / filewire.Block * frameSize
)

// The receiving daemon can opt out for constrained devices and A/B tests.
func canParallelize() bool {
	mode := os.Getenv("LANTERN_DOWNLOAD_STREAMS")
	return runtime.GOMAXPROCS(0) > 1 && mode != "1" && (mode == "2" || !change.Saver())
}

// Time includes downstream backpressure. Avoid competing with an already
// fast stream (at least 100 MiB/s) or adding work to a slow link or
// stalled destination (below 16 MiB/s).
func useSecondStream(elapsed time.Duration) bool {
	return elapsed > 40*time.Millisecond && elapsed <= 250*time.Millisecond
}

// stripeSource maps consecutive blocks of a logical stripe to alternating
// positions in the file. Only the final block can be short.
type stripeSource struct {
	file   io.ReaderAt
	offset int64
}

func (s *stripeSource) Read(p []byte) (int, error) {
	p = p[:min(int64(len(p)), filewire.Block-s.offset%filewire.Block)]
	n, err := s.file.ReadAt(p, s.offset)
	s.offset += int64(n)
	if n > 0 && s.offset%filewire.Block == 0 {
		s.offset += filewire.Block
	}
	return n, err
}

func sendStripe(w io.Writer, f io.ReaderAt, size int64, lane int) error {
	if size < parallelMinimum || (lane != 0 && lane != 1) {
		return errors.New("invalid download stripe")
	}
	tail := size - probeSize
	pairs := tail / (2 * filewire.Block)
	extra := tail % (2 * filewire.Block)
	start := int64(lane) * filewire.Block
	length := pairs*filewire.Block + min(int64(filewire.Block), max(int64(0), extra-start))
	return filewire.Send(w, &stripeSource{file: f, offset: probeSize + start}, length)
}

type stripeStream struct {
	idleStream
	stop func() bool
}

func (s *stripeStream) Close() error {
	s.stop()
	return s.idleStream.Close()
}

func (n *Node) openStripe(ctx context.Context, pi peer.AddrInfo, path string, size int64) (io.ReadCloser, error) {
	// A failed optimization must leave time to resume the primary before
	// its idle deadline. Bound dialing and the secondary handshake together.
	setup, cancel := context.WithTimeout(ctx, min(2*time.Second, fsiOTimeout/2))
	defer cancel()
	raw, err := n.openFSStream(setup, pi)
	if err != nil {
		return nil, err
	}
	s := &stripeStream{idleStream: idleStream{Stream: raw, timeout: fsiOTimeout}}
	stopSetup := context.AfterFunc(setup, func() { _ = raw.Reset() })
	req := FSRequest{Op: opStripe, ContentLen: size}
	req.setPath(path)
	var head FSResponse
	if err = protocol.WriteMetadata(s, req); err == nil {
		err = protocol.ReadMetadata(s, &head)
	}
	if !stopSetup() {
		err = setup.Err()
	}
	if err == nil && (head.Error != "" || !head.Adaptive || head.Bytes != size) {
		err = errors.New("secondary stream unavailable")
	}
	if err != nil {
		_ = raw.Reset()
		return nil, err
	}
	s.stop = context.AfterFunc(ctx, func() { _ = raw.Reset() })
	return s, nil
}

// Merge frames in file order without buffering the other stream in memory.
// The caller limits the entire response to its exact framed length. Never
// restart or change lanes after accepting a striped body.
type adaptiveReader struct {
	primary        io.ReadWriter
	secondary      io.ReadCloser
	open           func() (io.ReadCloser, error)
	started        time.Time
	midpoint       time.Time
	remainingBytes int64
	latency        time.Duration
	remaining      int
	second         bool
}

func newAdaptiveReader(primary io.ReadWriter, open func() (io.ReadCloser, error)) *adaptiveReader {
	return &adaptiveReader{primary: primary, open: open, started: time.Now(), remaining: probeWire}
}

func (a *adaptiveReader) Close() error {
	if a.secondary != nil {
		return a.secondary.Close()
	}
	return nil
}

func (a *adaptiveReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if a.remaining == 0 && a.open != nil {
		count := byte(1)
		elapsed := time.Since(a.started)
		if os.Getenv("LANTERN_DOWNLOAD_STREAMS") == "2" || (consistentProbe(elapsed, a.midpoint.Sub(a.started)) && stripeWorthwhile(elapsed, a.latency, a.remainingBytes)) {
			if stream, err := a.open(); err == nil {
				a.secondary = stream
				count = 2
			}
		}
		if os.Getenv("LANTERN_DOWNLOAD_TRACE") == "1" {
			fmt.Fprintf(os.Stderr, "lantern download streams=%d probe_us=%d\n", count, elapsed.Microseconds())
		}
		a.open = nil
		if err := protocol.WriteFull(a.primary, []byte{count}); err != nil {
			return 0, err
		}
	}
	if a.open == nil && a.secondary == nil {
		return a.primary.Read(p)
	}
	if a.remaining == 0 {
		a.remaining = frameSize
	}
	var r io.Reader = a.primary
	if a.second {
		r = a.secondary
	}
	n, err := r.Read(p[:min(len(p), a.remaining)])
	a.remaining -= n
	if a.open != nil && a.midpoint.IsZero() && a.remaining <= probeWire/2 {
		a.midpoint = time.Now()
	}
	if a.remaining == 0 && a.secondary != nil {
		a.second = !a.second
	}
	// A lane can end on a frame boundary while the other still has data.
	// Suppress EOF only with progress. A premature end on the next read
	// is detected by the outer length check.
	if n > 0 && err == io.EOF && a.remaining == 0 {
		err = nil
	}
	return n, err
}

// A single scheduling stall or slow start can make a fast link look
// bandwidth-limited. Add a lane only for two comparable probe halves.
func consistentProbe(total, first time.Duration) bool {
	return useSecondStream(total) && first >= total/4 && first <= total*3/4
}

// A second lane pays at least one handshake. Require enough remaining
// work to cover four round trips, using the measured probe rate.
func stripeWorthwhile(probe, rtt time.Duration, tail int64) bool {
	if rtt <= 0 || tail <= 0 {
		return true
	}
	return float64(tail)/probeSize*float64(probe) > 4*float64(rtt)
}
