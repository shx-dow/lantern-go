package p2p

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/shx-dow/lantern-go/internal/blockwire"
	"github.com/shx-dow/lantern-go/internal/change"
	"github.com/shx-dow/lantern-go/internal/filewire"
	"github.com/shx-dow/lantern-go/internal/protocol"
)

const opDownload Op = "download-v1"

func useCompression(size int64) bool {
	return size >= blockwire.MinSize && os.Getenv("LANTERN_COMPRESSION") != "off"
}

// ErrDownloadUnsupported permits range fallback only before any data is sent.
var ErrDownloadUnsupported = errors.New("peer does not support streaming downloads")

// serveDownload runs after the same rooted open and pin checks as a range read.
// Keep the original whole-file commitment. Hashing only the outgoing bytes
// would also accept a file assembled from two different source versions.
func serveDownload(s io.ReadWriter, f *os.File, fi os.FileInfo, path string, adaptive, snappy bool) error {
	reject := func(err error) error {
		_ = protocol.WriteMetadata(s, fail(err.Error()))
		return err
	}
	if !fi.Mode().IsRegular() {
		return reject(errors.New("download requires a regular file"))
	}
	size := fi.Size()
	var source io.ReaderAt = f
	var src io.Reader = io.NewSectionReader(source, 0, size)
	var release func()
	// A one-block file has identical block and whole-file digests.
	// Build its final frame directly and reuse that digest in the header.
	var frame []byte
	var digest string
	if size <= filewire.Block {
		frame = make([]byte, sha256.Size+size)
		data := frame[sha256.Size:]
		if _, err := io.ReadFull(src, data); err != nil {
			return reject(err)
		}
		sum := sha256.Sum256(data)
		copy(frame, sum[:])
		digest = hex.EncodeToString(sum[:])
	} else {
		var err error
		digest, err = change.DownloadDigest(f, size, func() (string, error) {
			// A cold commitment must precede the response. Retain the exact
			// bytes as they are hashed, within a single process-wide budget.
			if buf, free := reserveSnapshot(size); buf != nil {
				release = free
				snapshot := bytes.NewBuffer(buf[:0])
				sum, err := filewire.HashSource(io.TeeReader(f, snapshot), size)
				if err != nil {
					return "", err
				}
				source = bytes.NewReader(snapshot.Bytes())
				src = io.NewSectionReader(source, 0, size)
				return sum, nil
			}
			return filewire.HashSource(f, size)
		})
		if release != nil {
			defer release()
		}
		if err != nil {
			return reject(err)
		}
		afterReadHash(path)
		after, err := f.Stat()
		if err != nil || !os.SameFile(fi, after) || size != after.Size() || !fi.ModTime().Equal(after.ModTime()) {
			return reject(errors.New("file changed while computing whole-file digest"))
		}
	}
	compressed := snappy && useCompression(size) && blockwire.Useful(source, size)
	head := stamped(FSResponse{Snappy: compressed, Adaptive: !compressed && adaptive && size >= parallelMinimum, Bytes: size, FileSHA256: digest})
	if err := protocol.WriteMetadata(s, head); err != nil {
		return err
	}
	if size == 0 {
		return nil
	}
	var payload io.Writer = s
	if compressed {
		payload = &blockwire.Writer{W: s}
	}
	if frame != nil {
		return protocol.WriteFull(payload, frame)
	}
	if head.Adaptive {
		if err := filewire.Send(s, src, probeSize); err != nil {
			return err
		}
		var choice [1]byte
		if _, err := io.ReadFull(s, choice[:]); err != nil {
			return err
		}
		switch choice[0] {
		case 1:
			return filewire.Send(s, src, size-probeSize)
		case 2:
			return sendStripe(s, source, size, 0)
		default:
			return errors.New("invalid download stream count")
		}
	}
	return filewire.Send(payload, src, size)
}

// DownloadFS keeps one stream open for the lifetime of consume. The body is
// framed, so a relay can forward it without buffering or re-encoding the file.
func (n *Node) DownloadFS(ctx context.Context, pi peer.AddrInfo, path string, consume func(int64, string, io.Reader) error) error {
	raw, err := n.openFSStream(ctx, pi)
	if err != nil {
		return err
	}
	defer raw.Close()
	stop := context.AfterFunc(ctx, func() { _ = raw.Reset() })
	defer stop()
	s := idleStream{Stream: raw, timeout: fsiOTimeout}
	// A forced two-stream diagnostic must still exercise the stripe path
	// even if the payload would qualify for single-stream compression.
	req := FSRequest{Op: opDownload, Adaptive: canParallelize(),
		Snappy: os.Getenv("LANTERN_COMPRESSION") != "off" && os.Getenv("LANTERN_DOWNLOAD_STREAMS") != "2",
	}
	req.setPath(path)
	if err := protocol.WriteMetadata(s, req); err != nil {
		return err
	}
	var head FSResponse
	if err := protocol.ReadMetadata(s, &head); err != nil {
		return err
	}
	if head.Error == fmt.Sprintf("unknown op %q", opDownload) {
		return ErrDownloadUnsupported
	}
	if head.Error != "" {
		return fmt.Errorf("remote: %s", head.Error)
	}
	length, err := filewire.Length(head.Bytes)
	if err != nil {
		return err
	}
	sum, err := hex.DecodeString(head.FileSHA256)
	if err != nil || len(sum) != sha256.Size {
		return errors.New("invalid download digest")
	}
	var reader io.Reader = s
	var decoder *blockwire.Reader
	if head.Snappy {
		if !req.Snappy || head.Adaptive || head.Bytes < blockwire.MinSize {
			return errors.New("unexpected compressed download")
		}
		decoder = &blockwire.Reader{R: s, Remaining: length}
		reader = decoder
	}
	if head.Adaptive {
		if !req.Adaptive || head.Bytes < parallelMinimum {
			return errors.New("unexpected adaptive response")
		}
		a := newAdaptiveReader(s, func() (io.ReadCloser, error) {
			return n.openStripe(ctx, pi, path, head.Bytes)
		})
		a.remainingBytes = head.Bytes - probeSize
		a.latency = n.Host.Peerstore().LatencyEWMA(pi.ID)
		defer a.Close()
		reader = a
	}
	body := &io.LimitedReader{R: reader, N: length}
	if err := consume(head.Bytes, head.FileSHA256, body); err != nil {
		_ = raw.Reset()
		return err
	}
	if decoder != nil && os.Getenv("LANTERN_DOWNLOAD_TRACE") == "1" {
		fmt.Fprintf(os.Stderr, "lantern compression download logical=%d wire=%d\n", length, decoder.WireBytes)
	}
	if body.N != 0 {
		return io.ErrUnexpectedEOF
	}
	return nil
}
