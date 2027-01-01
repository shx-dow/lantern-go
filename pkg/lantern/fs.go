package lantern

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/multiformats/go-multiaddr"
	"github.com/shx-dow/lantern-go/internal/p2p"
)

// Entry is one file or directory reported by a remote filesystem call.
type Entry = p2p.FSEntry

// ReadResult is one byte range pulled from a paired device. SHA256 is the
// serving device's digest of Data, so a caller that places the bytes can verify
// them first. It is empty on a peer that does not report a digest.
type ReadResult struct {
	Entry  Entry
	Data   []byte
	Offset int64
	EOF    bool
	SHA256 string

	FileSHA256 string
}

const (
	resolutionTimeout   = 30 * time.Second
	knownDialTimeout    = 2 * time.Second
	recoveryDialTimeout = 10 * time.Second
)

// resolvePeer establishes a connection before opening a filesystem stream.
// Recovery can retry dialing without replaying any remote operation.
func (l *Lantern) resolvePeer(ctx context.Context, ref string) (peer.AddrInfo, error) {
	if l.node == nil || l.node.Host == nil {
		return peer.AddrInfo{}, fmt.Errorf("node not ready")
	}
	id, err := peer.Decode(strings.TrimSpace(ref))
	if err != nil {
		return peer.AddrInfo{}, fmt.Errorf("invalid peer ID: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return peer.AddrInfo{}, err
	}
	host := l.node.Host
	ctx, cancel := context.WithTimeout(ctx, resolutionTimeout)
	defer cancel()
	if len(l.directConnections(id)) != 0 {
		release, err := l.beginValidation(ctx, id)
		if err != nil {
			return peer.AddrInfo{}, err
		}
		defer release()
		snapshot := l.connectionSnapshot(id)
		if l.validatedRecently(id, snapshot) {
			return host.Peerstore().PeerInfo(id), nil
		}
		connected, validated, err := l.recoverStaleConnections(ctx, id)
		if err != nil {
			return peer.AddrInfo{}, err
		}
		if connected {
			if validated {
				l.recordValidation(id, snapshot)
			}
			return host.Peerstore().PeerInfo(id), nil
		}
	}
	known := host.Peerstore().PeerInfo(id)
	if l.knownAddrs != nil {
		for _, address := range l.knownAddrs(id.String()) {
			if addr, err := multiaddr.NewMultiaddr(address); err == nil {
				known.Addrs = append(known.Addrs, addr)
			}
		}
	}

	var circuits []multiaddr.Multiaddr
	directOnly := func(info peer.AddrInfo) peer.AddrInfo {
		direct := peer.AddrInfo{ID: id}
		for _, addr := range info.Addrs {
			if isCircuit(addr) {
				circuits = append(circuits, addr)
			} else {
				direct.Addrs = append(direct.Addrs, addr)
			}
		}
		return direct
	}
	// Connect also consults the peerstore, so filtering AddrInfo alone
	// cannot prevent a circuit dial during the direct attempts.
	dial := func(info peer.AddrInfo, budget time.Duration) error {
		dialCtx, stop := context.WithTimeout(ctx, budget)
		defer stop()
		if len(circuits) != 0 || host.Network().Connectedness(id) == network.Limited {
			dialCtx = network.WithForceDirectDial(dialCtx, "Lantern payload")
		}
		err := host.Connect(dialCtx, info)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if len(l.directConnections(id)) != 0 {
			l.recordValidation(id, l.connectionSnapshot(id))
			return nil
		}
		if dialCtx.Err() != nil {
			return dialCtx.Err()
		}
		if err == nil {
			return errors.New("dial completed without a live direct connection")
		}
		return err
	}
	known = directOnly(known)
	var dialErr, lookupErr error
	if len(known.Addrs) != 0 {
		budget := knownDialTimeout
		if l.pairedLookup == nil && len(circuits) == 0 && host.Network().Connectedness(id) != network.Limited {
			budget = resolutionTimeout
		}
		if dialErr = dial(known, budget); dialErr == nil {
			return host.Peerstore().PeerInfo(id), nil
		}
	}
	if ctx.Err() != nil {
		return peer.AddrInfo{}, ctx.Err()
	}
	if l.pairedLookup != nil {
		fresh, err := l.pairedLookup(ctx, id)
		if ctx.Err() != nil {
			return peer.AddrInfo{}, ctx.Err()
		}
		lookupErr = err
		if lookupErr == nil && (fresh.ID != id || len(fresh.Addrs) == 0) {
			lookupErr = errors.New("lookup returned no address for the expected device")
		}
		var retry peer.AddrInfo
		if lookupErr == nil {
			retry = directOnly(fresh)
		}
		if len(retry.Addrs) == 0 && errors.Is(dialErr, context.DeadlineExceeded) {
			// A slow known route can outlast the fast attempt.
			retry = known
		}
		if len(retry.Addrs) != 0 {
			if dialErr = dial(retry, recoveryDialTimeout); dialErr == nil {
				return host.Peerstore().PeerInfo(id), nil
			}
		}
	}
	if ctx.Err() != nil {
		return peer.AddrInfo{}, ctx.Err()
	}
	if len(l.directConnections(id)) != 0 {
		return host.Peerstore().PeerInfo(id), nil
	}
	if len(circuits) != 0 || len(host.Network().ConnsToPeer(id)) != 0 {
		return l.awaitDirectUpgrade(ctx, peer.AddrInfo{ID: id, Addrs: circuits})
	}
	if lookupErr != nil {
		if dialErr == nil {
			return peer.AddrInfo{}, fmt.Errorf("peer %s is not on this network yet; address lookup failed: %w", id, lookupErr)
		}
		return peer.AddrInfo{}, fmt.Errorf("could not dial known addresses or refresh them for %s: %w", id, errors.Join(dialErr, lookupErr))
	}
	if dialErr != nil {
		return peer.AddrInfo{}, fmt.Errorf("could not connect to %s: %w", id, dialErr)
	}
	return peer.AddrInfo{}, fmt.Errorf("peer %s is not on this network yet; pair it, or make sure it is switched on", id)
}

func isCircuit(addr multiaddr.Multiaddr) bool {
	_, err := addr.ValueForProtocol(multiaddr.P_CIRCUIT)
	return err == nil
}

// Allow libp2p hole punching to finish before opening any payload stream.
func (l *Lantern) awaitDirectUpgrade(ctx context.Context, info peer.AddrInfo) (peer.AddrInfo, error) {
	ctx, cancel := context.WithTimeout(ctx, recoveryDialTimeout)
	defer cancel()
	host := l.node.Host
	if len(host.Network().ConnsToPeer(info.ID)) == 0 {
		if err := host.Connect(ctx, info); err != nil {
			return peer.AddrInfo{}, fmt.Errorf("relay coordination with %s failed: %w", info.ID, err)
		}
	}
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return peer.AddrInfo{}, fmt.Errorf("only a limited relay path to %s; direct upgrade required: %w", info.ID, err)
		}
		if len(l.directConnections(info.ID)) != 0 {
			return host.Peerstore().PeerInfo(info.ID), nil
		}
		if len(host.Network().ConnsToPeer(info.ID)) == 0 {
			return peer.AddrInfo{}, fmt.Errorf("relay connection to %s closed before direct upgrade", info.ID)
		}
		select {
		case <-ctx.Done():
		case <-tick.C:
		}
	}
}

// ReadRemote pulls offset..offset+length from path on a paired device. A
// zero length reads to the end of file, capped by the protocol's default.
// Fetch is this call plus a write to disk.
func (l *Lantern) ReadRemote(ctx context.Context, ref, path string, offset, length int64) (ReadResult, error) {
	return l.ReadRemoteWithDigest(ctx, ref, path, offset, length, false)
}

// ReadRemoteWithDigest optionally requests a whole-file digest on a partial first range.
func (l *Lantern) ReadRemoteWithDigest(ctx context.Context, ref, path string, offset, length int64, want bool) (ReadResult, error) {
	pi, err := l.resolvePeer(ctx, ref)
	if err != nil {
		return ReadResult{}, err
	}
	res, err := l.node.ReadFSResult(ctx, pi, p2p.FSRequest{
		Op:             p2p.OpRead,
		Path:           path,
		Offset:         offset,
		Length:         length,
		WantFileSHA256: want,
	})
	if err != nil {
		return ReadResult{}, err
	}
	var head Entry
	if res.Entry != nil {
		head = *res.Entry
	}
	return ReadResult{Entry: head, Data: res.Data, Offset: offset, EOF: res.EOF, SHA256: res.SHA256, FileSHA256: res.FileSHA256}, nil
}

// ProbePeer reports whether a paired device can be reached right now, by
// dialing it. Unlike a read it transfers nothing, so it is safe to call for
// every pair on demand, and it is bounded so one unreachable peer cannot hang
// the caller.
func (l *Lantern) ProbePeer(ctx context.Context, ref string) error {
	dialCtx, cancel := context.WithTimeout(ctx, 28*time.Second)
	defer cancel()
	_, err := l.resolvePeer(dialCtx, ref)
	return err
}

// StatRemote returns metadata for one path on a paired device.
func (l *Lantern) StatRemote(ctx context.Context, ref, path string) (Entry, error) {
	pi, err := l.resolvePeer(ctx, ref)
	if err != nil {
		return Entry{}, err
	}
	_, entry, _, _, err := l.node.ReadFS(ctx, pi, p2p.FSRequest{Op: p2p.OpStat, Path: path})
	if err != nil {
		return Entry{}, err
	}
	if entry == nil {
		return Entry{}, fmt.Errorf("remote: no entry for %q", path)
	}
	return *entry, nil
}

// PushResult describes what a remote stored.
//
// For a directory push, Entries lists the tree that landed and Entry is the
// zero value, because the result is a directory rather than a stored file.
type PushResult struct {
	Truncated bool // Entries is a partial listing when true.
	Entry     Entry
	Entries   []Entry
	Bytes     int64
	SHA256    string
}

// PushRemote writes content to path on a paired device. The sending device
// dials the receiver and writes directly, so an agent holding a file can
// place it without the receiver having to ask for it.
//
// Whether the write lands is entirely the remote's decision: its write
// policy, its overwrite setting, and its shared roots all apply, and a
// refusal comes back before any content is sent.
func (l *Lantern) PushRemote(ctx context.Context, ref, path string, content []byte, overwrite bool) (PushResult, error) {
	pi, err := l.resolvePeer(ctx, ref)
	if err != nil {
		return PushResult{}, err
	}
	entry, sum, err := l.node.WriteFS(ctx, pi, path, content, overwrite)
	if err != nil {
		return PushResult{}, err
	}
	return PushResult{Entry: entry, Bytes: entry.Size, SHA256: sum}, nil
}

// PushDirRemote sends a zip archive to a paired device, which verifies it and
// expands it into a directory at path. It returns the entries that landed and
// the digest of the archive as sent.
//
// The archive is not the destination: the receiving device creates the tree
// itself, under its own write policy, and refuses to replace an existing
// directory unless overwrite is set. Use storage.ZipDir to build the archive.
func (l *Lantern) PushDirRemote(ctx context.Context, ref, path string, archive []byte, overwrite bool) (PushResult, error) {
	pi, err := l.resolvePeer(ctx, ref)
	if err != nil {
		return PushResult{}, err
	}
	entries, sum, truncated, err := l.node.WriteDirFS(ctx, pi, path, archive, overwrite)
	if err != nil {
		return PushResult{}, err
	}
	return PushResult{Entries: entries, Truncated: truncated, Bytes: int64(len(archive)), SHA256: sum}, nil
}

// PushStreamRemote is PushRemote with the content read from body instead of
// memory. size and digest describe exactly the bytes body will produce; the
// receiving device verifies them before it places anything, so both have to be
// known before the first byte is sent.
func (l *Lantern) PushStreamRemote(ctx context.Context, ref, path string, size int64, digest string, body io.Reader, overwrite bool) (PushResult, error) {
	pi, err := l.resolvePeer(ctx, ref)
	if err != nil {
		return PushResult{}, err
	}
	entry, sum, err := l.node.WriteStreamFS(ctx, pi, path, size, digest, body, overwrite)
	if err != nil {
		return PushResult{}, err
	}
	return PushResult{Entry: entry, Bytes: entry.Size, SHA256: sum}, nil
}

// PushStreamDirRemote is PushDirRemote for an archive on disk. The digest and
// size are the archive's, which is what crosses the wire and what the receiver
// verifies before expanding it.
func (l *Lantern) PushStreamDirRemote(ctx context.Context, ref, path string, size int64, digest string, body io.Reader, overwrite bool) (PushResult, error) {
	pi, err := l.resolvePeer(ctx, ref)
	if err != nil {
		return PushResult{}, err
	}
	entries, sum, truncated, err := l.node.WriteStreamDirFS(ctx, pi, path, size, digest, body, overwrite)
	if err != nil {
		return PushResult{}, err
	}
	return PushResult{Entries: entries, Truncated: truncated, Bytes: size, SHA256: sum}, nil
}

// ListRemoteEntries lists one directory level on a paired device. Empty dir
// lists the remote's shared roots.
func (l *Lantern) ListRemoteEntries(ctx context.Context, ref, dir string) ([]Entry, error) {
	pi, err := l.resolvePeer(ctx, ref)
	if err != nil {
		return nil, err
	}
	entries, _, _, _, err := l.node.ReadFS(ctx, pi, p2p.FSRequest{Op: p2p.OpList, Path: dir})
	if err != nil {
		return nil, err
	}
	return entries, nil
}

// ErrDownloadUnsupported identifies peers that only support range reads.
var ErrDownloadUnsupported = p2p.ErrDownloadUnsupported

// StreamDownload relays a framed binary download to consume. The reader
// must be consumed before the callback returns.
func (l *Lantern) StreamDownload(ctx context.Context, ref, path string, consume func(int64, string, io.Reader) error) error {
	pi, err := l.resolvePeer(ctx, ref)
	if err != nil {
		return err
	}
	return l.node.DownloadFS(ctx, pi, path, consume)
}

// PushTreeRemote sends a local directory and returns the verified receipt and sender digest.
func (l *Lantern) PushTreeRemote(ctx context.Context, ref, src, path string, overwrite bool) (PushResult, string, error) {
	pi, err := l.resolvePeer(ctx, ref)
	if err != nil {
		return PushResult{}, "", err
	}
	resp, sum, err := l.node.PushTreeFS(ctx, pi, src, path, overwrite)
	if err != nil {
		return PushResult{}, "", err
	}
	return PushResult{Entries: resp.Entries, Truncated: resp.Truncated, Bytes: resp.Bytes, SHA256: resp.SHA256}, sum, nil
}
