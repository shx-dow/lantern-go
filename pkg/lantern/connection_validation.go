package lantern

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/protocol"
	"github.com/libp2p/go-libp2p/p2p/protocol/ping"
	"github.com/multiformats/go-multistream"
)

// connectionProbeTimeout bounds one validation of an already-connected peer;
// connectionValidationWindow bounds reuse while the peer's snapshot is unchanged.
const (
	connectionProbeTimeout     = 3 * time.Second
	connectionValidationWindow = 10 * time.Second
	connectionValidationKey    = "lantern/connection-validation"
)

var pingProtocol = protocol.ID(ping.ID)

// A raw ping stream looks like a negotiating transfer. Wait for the previous
// resolver to finish recovery before inspecting streams or cached validation.
func (l *Lantern) beginValidation(ctx context.Context, id peer.ID) (func(), error) {
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		l.mu.Lock()
		if done := l.validating[id]; done != nil {
			l.mu.Unlock()
			select {
			case <-done:
				continue
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		if l.validating == nil {
			l.validating = make(map[peer.ID]chan struct{})
		}
		done := make(chan struct{})
		l.validating[id] = done
		l.mu.Unlock()
		return func() {
			l.mu.Lock()
			delete(l.validating, id)
			close(done)
			l.mu.Unlock()
		}, nil
	}
}

type connectionValidation struct {
	snapshot string
	at       time.Time
}

// connectionSnapshot is the peerstore addresses, cached trust addresses
// (kept raw so healthy reuse does not reparse them), and live direct connection IDs.
func (l *Lantern) connectionSnapshot(id peer.ID) string {
	host := l.node.Host
	addrs := make([]string, 0)
	for _, addr := range host.Peerstore().Addrs(id) {
		addrs = append(addrs, addr.String())
	}
	if l.knownAddrs != nil {
		addrs = append(addrs, l.knownAddrs(id.String())...)
	}
	var connIDs []string
	for _, conn := range l.directConnections(id) {
		connIDs = append(connIDs, conn.ID())
	}
	sort.Strings(addrs)
	sort.Strings(connIDs)
	return strings.Join(addrs, "\x00") + "\x01" + strings.Join(connIDs, "\x00")
}

func (l *Lantern) validatedRecently(id peer.ID, snapshot string) bool {
	raw, err := l.node.Host.Peerstore().Get(id, connectionValidationKey)
	if err != nil {
		return false
	}
	rec, ok := raw.(connectionValidation)
	return ok && rec.snapshot == snapshot && time.Since(rec.at) < connectionValidationWindow
}

func (l *Lantern) recordValidation(id peer.ID, snapshot string) {
	_ = l.node.Host.Peerstore().Put(id, connectionValidationKey,
		connectionValidation{snapshot: snapshot, at: time.Now()})
}

func (l *Lantern) directConnections(id peer.ID) []network.Conn {
	var live []network.Conn
	for _, conn := range l.node.Host.Network().ConnsToPeer(id) {
		if !conn.IsClosed() && !conn.Stat().Limited && !isCircuit(conn.RemoteMultiaddr()) {
			live = append(live, conn)
		}
	}
	return live
}

type probeVerdict int

const (
	probeHealthy probeVerdict = iota
	probeStale
	probeInconclusive
	probeCanceled
)

// recoverStaleConnections validates every idle direct connection to id and drops only
// those proven stale. Connections carrying an active Lantern stream are left
// alone. It reports whether any connection remains and whether all remaining
// connections were proven healthy.
func (l *Lantern) recoverStaleConnections(ctx context.Context, id peer.ID) (connected, validated bool, err error) {
	conns := l.directConnections(id)
	if len(conns) == 0 {
		return false, false, nil
	}
	all := true
	validatedIDs := make(map[string]struct{}, len(conns))
	for _, conn := range conns {
		if err := ctx.Err(); err != nil {
			return false, false, err
		}
		if conn.IsClosed() {
			continue
		}
		if hasActiveTransfer(conn) {
			all = false
			continue
		}
		switch probeConnection(ctx, conn) {
		case probeHealthy:
			validatedIDs[conn.ID()] = struct{}{}
		case probeInconclusive:
			all = false
		case probeCanceled:
			if err := ctx.Err(); err != nil {
				return false, false, err
			}
			return false, false, context.Canceled
		case probeStale:
			if err := ctx.Err(); err != nil {
				return false, false, err
			}
			if conn.IsClosed() {
				continue
			}
			if hasActiveTransfer(conn) {
				all = false
				continue
			}
			_ = conn.Close()
		}
	}
	remaining := l.directConnections(id)
	if len(remaining) == 0 {
		return false, false, nil
	}
	if all {
		for _, conn := range remaining {
			if _, ok := validatedIDs[conn.ID()]; !ok {
				all = false
				break
			}
		}
	}
	return true, all, nil
}

// hasActiveTransfer reports whether a connection carries an in-flight Lantern
// stream, including one still negotiating its protocol.
func hasActiveTransfer(conn network.Conn) bool {
	for _, stream := range conn.GetStreams() {
		proto := stream.Protocol()
		if proto == "" || strings.HasPrefix(string(proto), "/lantern/") {
			return true
		}
	}
	return false
}

// probeConnection checks one exact connection with a single bounded ping over
// a no-dial stream. A protocol rejection still proves the peer answered.
func probeConnection(parent context.Context, conn network.Conn) probeVerdict {
	if parent.Err() != nil {
		return probeCanceled
	}
	probeCtx, cancel := context.WithTimeout(parent, connectionProbeTimeout)
	defer cancel()
	stream, err := conn.NewStream(probeCtx)
	if err != nil {
		return classifyProbeError(parent, probeCtx, err)
	}
	defer stream.Reset()
	stop := context.AfterFunc(probeCtx, func() { _ = stream.Reset() })
	defer stop()
	if deadline, ok := probeCtx.Deadline(); ok {
		_ = stream.SetDeadline(deadline)
	}
	return classifyProbeError(parent, probeCtx, exchangePing(stream))
}

func exchangePing(stream network.Stream) error {
	if _, err := multistream.SelectOneOf([]protocol.ID{pingProtocol}, stream); err != nil {
		return err
	}
	payload := bytes.Repeat([]byte{0x5a}, ping.PingSize)
	if _, err := stream.Write(payload); err != nil {
		return err
	}
	reply := make([]byte, ping.PingSize)
	if _, err := io.ReadFull(stream, reply); err != nil {
		return err
	}
	if !bytes.Equal(payload, reply) {
		return errors.New("ping reply did not match")
	}
	return nil
}

// classifyProbeError is conservative: only a timeout, closed transport, or
// protocol rejection is actionable. Unknown local errors leave the conn alone.
func classifyProbeError(parent, probeCtx context.Context, err error) probeVerdict {
	if parent.Err() != nil {
		return probeCanceled
	}
	if err == nil {
		return probeHealthy
	}
	var notSupported multistream.ErrNotSupported[protocol.ID]
	var unrecognized multistream.ErrUnrecognizedResponse[protocol.ID]
	if errors.As(err, &notSupported) || errors.As(err, &unrecognized) {
		return probeHealthy
	}
	if errors.Is(err, network.ErrResourceLimitExceeded) || errors.Is(err, network.ErrResourceScopeClosed) {
		return probeInconclusive
	}
	if errors.Is(probeCtx.Err(), context.DeadlineExceeded) ||
		errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, os.ErrDeadlineExceeded) {
		return probeStale
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return probeStale
	}
	// EOF or a reset can affect only the ping stream. directConnections
	// independently filters transports that actually closed.
	return probeInconclusive
}
