package lantern

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/shx-dow/lantern-go/internal/p2p"
	"github.com/shx-dow/lantern-go/internal/paths"
	"github.com/shx-dow/lantern-go/internal/storage"
)

// Config selects the listen port, the directory for local advertisements,
// and explicit bootstrap peers (defaults to the public libp2p bootstraps).
type Config struct {
	Port      int
	DataDir   string
	Bootstrap []string
	// NoMDNS brings the node up without announcing itself on the LAN.
	//
	// A node normally advertises itself so other devices can find it, which is
	// what mDNS is for. That is wrong for a host a test brings up: it publishes
	// a throwaway identity on whatever network the machine running the tests
	// happens to be on, and competes for the same multicast traffic as every
	// other test process.
	NoMDNS bool
	// LoopbackOnly listens on localhost without LAN discovery or router mapping.
	LoopbackOnly bool
	// Relay holds static relay/circuit multiaddrs dialed after boot for
	// NAT traversal. Empty means no static relays.
	Relay []string
	// StaticPeers holds full peer multiaddrs (each ending in /p2p/<peer-id>)
	// recorded in the peerstore with a permanent TTL. They are dialed on
	// demand by resolvePeer, so devices that discovery cannot introduce —
	// across a WSL2 NAT, Docker bridge, or multicast-blocking Wi-Fi — can
	// still reach each other. Empty means discovery only.
	StaticPeers []string
	// DialTimeout bounds one dial to one address. Zero keeps go-libp2p's own
	// limits: 15 seconds, and 5 for a private address.
	//
	// The swarm enforces these itself, so a caller cannot raise them by
	// passing a longer context — every filesystem operation caps its own
	// context, and a later deadline than the parent is discarded. Raise this
	// instead, on a network where a handshake genuinely takes longer: a device
	// waking from sleep on a busy LAN, for instance.
	DialTimeout time.Duration
}

// ListEntry is one file or directory in a local or remote listing.
// It aliases the transport type so callers never import internal/p2p.
type ListEntry = p2p.ListEntry

// EventType classifies a Lantern event; progress events may be dropped
// under backpressure but terminal events (done/error) are always delivered.
type EventType int

const (
	EventTransferProgress EventType = iota
	EventTransferDone
	EventPeerFound
	EventPeerConnected
	EventError
)

// TransferState is the lifecycle of a Session; it moves forward only,
// ending in done, failed, or canceled.
type TransferState int

const (
	TransferPending TransferState = iota
	TransferRunning
	TransferDone
	TransferFailed
	TransferCanceled
)

// Event is a transfer lifecycle notification. TransferID correlates it
// with the Session that produced it; Err is set only on EventError.
type Event struct {
	TransferID string
	Type       EventType
	PeerID     string
	FileName   string
	Bytes      int64
	Total      int64
	Code       string
	Err        error
}

// Peer describes the other side of a transfer: its peer ID, the share
// code, and (for shares) the advertised file.
type Peer struct {
	ID       string
	Code     string
	FileName string
	FileSize int64
}

// Lantern is the high-level transfer API. Use ShareSession/ReceiveSession
// for transfers; the zero value is not usable, construct via New.
type Lantern struct {
	node           *p2p.Node
	events         chan Event
	mu             sync.Mutex
	subscribers    map[uint64]subscription
	nextSubscriber uint64
	closeOnce      sync.Once
	closeErr       error
	closed         bool

	// knownAddrs supplies last-known addresses for a peer ID. It is a
	// fallback for when the network has not announced a peer recently, so a
	// restart can still reach a paired device straight away. Optional: when
	// nil, only live connections and fresh announcements are used.
	knownAddrs func(peerID string) []string

	// pairedLookup resolves a paired device through the name the pairing
	// gives the two. It is consulted when known addresses are missing or fail to connect. Optional: without it, an unknown peer stays unknown.
	pairedLookup func(ctx context.Context, id peer.ID) (peer.AddrInfo, error)

	// readPathFetches counts fetches that went over the fs read path rather
	// than the transfer protocol. It is read by tests in this package: the
	// whole point of the read-path shortcut is invisible from outside, since
	// both paths deliver the same file.
	readPathFetches atomic.Int64
}

// WithKnownAddrs supplies cached addresses used when discovery has not
// announced a peer recently. It exists so the daemon can lend its trust
// store's address cache to the session layer without that layer knowing
// anything about pairing.
func (l *Lantern) WithKnownAddrs(f func(peerID string) []string) *Lantern {
	l.knownAddrs = f
	return l
}

// WithPairedLookup supplies the last-resort address lookup for a paired
// device, used when known addresses are absent or fail to connect. The daemon installs this from its trust store, so an unpaired peer is
// refused before any network work and only a device this one paired with is
// ever asked.
func (l *Lantern) WithPairedLookup(f func(ctx context.Context, id peer.ID) (peer.AddrInfo, error)) *Lantern {
	l.pairedLookup = f
	return l
}

// Event buffer sizes: broadcasts tolerate slow consumers by dropping
// progress events, while per-session buffers are generous enough that a
// terminal event is never lost behind progress backlog.
const (
	broadcastBufferSize = 64
	sessionBufferSize   = 128
)

type subscription struct {
	channel chan Event
	session *Session
}

// Session tracks one transfer: its events, terminal state, and
// cancellation. Close is idempotent; the first terminal event wins.
type Session struct {
	mu          sync.RWMutex
	id          string
	ctx         context.Context
	cancel      context.CancelFunc
	events      <-chan Event
	unsubscribe func()
	done        chan struct{}
	state       TransferState
	finishOnce  sync.Once
}

// ID returns the share code this session tracks. It is fixed at creation.
func (s *Session) ID() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.id
}

// Events streams this session's events; the channel closes when the
// session finishes or is closed.
func (s *Session) Events() <-chan Event { return s.events }

// Done closes when the session reaches a terminal state.
func (s *Session) Done() <-chan struct{} { return s.done }

// State reports the session's current lifecycle state.
func (s *Session) State() TransferState {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.state
}

// Cancel is shorthand for Close.
func (s *Session) Cancel() { s.Close() }

// Close cancels the transfer and releases the session. It is idempotent.
func (s *Session) Close() {
	s.finish(TransferCanceled)
}

func (s *Session) finish(state TransferState) {
	s.finishOnce.Do(func() {
		s.cancel()
		s.mu.Lock()
		if s.state == TransferPending || s.state == TransferRunning {
			s.state = state
		}
		s.mu.Unlock()
		close(s.done)
		go s.unsubscribe()
	})
}

// New starts the p2p node and returns a Lantern bound to it. An empty
// DataDir falls back to the OS temp dir. The identity key is loaded from
// (or created in) the data dir, so the peer ID is stable across restarts.
func New(cfg Config) (*Lantern, error) {
	if cfg.DataDir == "" {
		// Persistent by default. A temporary directory here would mint a new
		// identity on every reboot and silently unpair the device.
		cfg.DataDir = paths.Data()
	}

	key, err := p2p.LoadOrCreatePrivKey(cfg.DataDir)
	if err != nil {
		return nil, fmt.Errorf("init identity: %w", err)
	}
	opts := []p2p.NodeOption{p2p.WithDialTimeout(cfg.DialTimeout)}
	if cfg.NoMDNS || cfg.LoopbackOnly {
		opts = append(opts, p2p.WithoutMDNS())
	}
	if cfg.LoopbackOnly {
		opts = append(opts, p2p.ListenOnLoopback())
		if len(cfg.Bootstrap) == 0 {
			cfg.Bootstrap = []string{"none"}
		}
	}
	node, err := p2p.NewNode(cfg.Port, cfg.Bootstrap, key, cfg.DataDir, opts...)
	if err != nil {
		return nil, fmt.Errorf("init p2p: %w", err)
	}
	if len(cfg.Relay) > 0 {
		dialCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		node.ConnectStaticRelays(dialCtx, cfg.Relay)
		cancel()
	}
	if len(cfg.StaticPeers) > 0 {
		node.AddStaticPeers(cfg.StaticPeers)
	}

	l := &Lantern{
		node:        node,
		events:      make(chan Event, broadcastBufferSize),
		subscribers: make(map[uint64]subscription),
	}
	// Serve the fs protocol whenever anyone grants read access, not only when
	// the daemon wires it. Without this a Lantern used in-process would never
	// answer a read, so a fetch from it would quietly take the transfer path
	// even though the peer was perfectly willing to serve the file directly.
	//
	// It is safe to register unconditionally: the handler serves no roots
	// until SetReadAccess is called, and it refuses everything until then.
	node.RegisterFSHandler()
	return l, nil
}

// Events exposes the global broadcast channel. Prefer Session.Events for
// per-transfer handling; progress events here may be dropped.
func (l *Lantern) Events() <-chan Event {
	return l.events
}

// Subscribe adds a broadcast listener with the given buffer size; the
// returned function unsubscribes and closes the channel.
func (l *Lantern) Subscribe(buffer int) (<-chan Event, func()) {
	return l.subscribe(buffer, nil)
}

func (l *Lantern) subscribe(buffer int, session *Session) (<-chan Event, func()) {
	if buffer < 1 {
		buffer = 1
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.nextSubscriber++
	id := l.nextSubscriber
	ch := make(chan Event, buffer)
	if l.closed {
		close(ch)
		return ch, func() {}
	}
	l.subscribers[id] = subscription{channel: ch, session: session}
	return ch, func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		if current, ok := l.subscribers[id]; ok {
			delete(l.subscribers, id)
			close(current.channel)
		}
	}
}

func (l *Lantern) newSession(ctx context.Context, id string) *Session {
	sessionCtx, cancel := context.WithCancel(ctx)
	s := &Session{
		id:     id,
		ctx:    sessionCtx,
		cancel: cancel,
		state:  TransferRunning,
		done:   make(chan struct{}),
	}
	s.events, s.unsubscribe = l.subscribe(sessionBufferSize, s)
	context.AfterFunc(sessionCtx, func() { s.finish(TransferCanceled) })
	return s
}

// ShareSession advertises path under a fresh code and returns a session
// tracking the transfer. Directories are zipped to a temp "<base>.zip"
// served as a single file. The session's context drives advertisement and
// the transfer; closing it stops both and cleans any staging dir.
func (l *Lantern) ShareSession(ctx context.Context, path string) (*Session, *Peer, error) {
	code, err := p2p.GenerateCode()
	if err != nil {
		return nil, nil, fmt.Errorf("generate code: %w", err)
	}
	session := l.newSession(ctx, code)
	var staged *storage.Archive
	if fi, err := os.Stat(path); err == nil && fi.IsDir() {
		staged, err = storage.ZipDirToTemp(path)
		if err != nil {
			session.Close()
			return nil, nil, err
		}
		path = staged.Path
		go func() {
			<-session.Done()
			_ = staged.Close()
		}()
	}
	peer, err := l.shareWithCode(session, path)
	if err != nil {
		if staged != nil {
			_ = staged.Close()
		}
		session.Close()
		return nil, nil, err
	}
	return session, peer, nil
}

func (l *Lantern) shareWithCode(session *Session, path string) (*Peer, error) {
	ctx, code := session.ctx, session.ID()
	if code == "" {
		return nil, fmt.Errorf("share code must not be empty")
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("stat path: %w", err)
	}
	if info.IsDir() {
		return nil, fmt.Errorf("path is a directory: %s", path)
	}

	progress := make(chan p2p.TransferProgress, broadcastBufferSize)

	advCtx, advCancel := context.WithCancel(ctx)
	if err := l.node.RegisterShareHandler(advCtx, code, path, progress, advCancel); err != nil {
		advCancel()
		return nil, err
	}

	if err := l.node.AdvertiseLocal(code); err != nil {
		advCancel()
		return nil, fmt.Errorf("local advertise: %w", err)
	}

	go l.forwardProgress(advCtx, progress, session)

	go func() {
		// advCancel fires on normal completion (serveShare's deferred
		// state.done), so ignore cancellation of advCtx itself: it only
		// means the share finished, not that advertising failed.
		if err := l.node.Advertise(advCtx, code); err != nil && ctx.Err() == nil && advCtx.Err() == nil {
			l.emit(session, Event{TransferID: code, Type: EventError, Err: fmt.Errorf("advertise: %w", err)})
		}
		advCancel()
	}()

	l.emit(session, Event{TransferID: code, Type: EventPeerFound, Code: code})

	return &Peer{
		ID:       l.node.Host.ID().String(),
		Code:     code,
		FileName: info.Name(),
		FileSize: info.Size(),
	}, nil
}

// ReceiveSession discovers the peer behind code and pulls the file into
// outputDir, resuming any partial download. See ShareSession for the
// session contract.
func (l *Lantern) ReceiveSession(ctx context.Context, code string, outputDir string) (*Session, *Peer, error) {
	// A code that cannot be one of ours is refused here, before discovery
	// spends its whole timeout looking for a peer that cannot exist.
	code = p2p.NormalizeCode(code)
	if err := p2p.ValidateCode(code); err != nil {
		return nil, nil, err
	}
	session := l.newSession(ctx, code)
	peer, err := l.receive(session, outputDir)
	if err != nil {
		session.Close()
		return nil, nil, err
	}
	return session, peer, nil
}

// PrepareReceive validates the code and returns a cancellable session before
// discovery. Call start after registering the session, or Close to discard it.
// Unlike ReceiveSession, start reports discovery and setup errors via Events.
func (l *Lantern) PrepareReceive(ctx context.Context, code, outputDir string) (*Session, func(), error) {
	code = p2p.NormalizeCode(code)
	if err := p2p.ValidateCode(code); err != nil {
		return nil, nil, err
	}
	session := l.newSession(ctx, code)
	return session, sync.OnceFunc(func() {
		if session.ctx.Err() != nil {
			return
		}
		if _, err := l.receive(session, outputDir); err != nil && session.ctx.Err() == nil {
			l.emit(session, Event{TransferID: code, Type: EventError, Err: err})
		}
	}), nil
}

// errReadPathCommitted marks a fetch that was started on the read path and
// then failed, as distinct from one that never got off the ground.
//
// The difference decides what happens next. A share the sender will not serve
// over the read path is the transfer path's turn. A share the sender *did*
// start serving and that then failed is a failure, and asking for the same
// bytes again over the transfer protocol is a retry dressed up as a route
// choice.
var errReadPathCommitted = errors.New("read path started and failed")

func (l *Lantern) receive(session *Session, outputDir string) (*Peer, error) {
	ctx, code := session.ctx, session.ID()
	pi, err := l.node.Discover(ctx, code)
	if err != nil {
		return nil, fmt.Errorf("discover: %w", err)
	}

	l.emit(session, Event{TransferID: code, Type: EventPeerConnected, PeerID: pi.ID.String()})

	progress := make(chan p2p.TransferProgress, broadcastBufferSize)
	go l.forwardProgress(ctx, progress, session)

	// progress has exactly one owner, and this is where that is decided.
	//
	// Both routes below want to close it, because each ends by signalling "no
	// more progress". Only one of them runs -- but receive cannot know that in
	// advance, so both used to close it. When the read path failed and the
	// transfer path took over, the second close panicked, and it sent on the
	// already-closed channel before that. `lantern receive` could crash the
	// process on any fetch that failed on the read path.
	//
	// So the rule is: tryFetchViaRead does not close, RegisterReceive does,
	// and every path that does not hand over to RegisterReceive closes here.
	// Handing over is the one case where receive must keep its hands off.
	closeUnlessHandingOver := func(handedOver bool) {
		if !handedOver {
			close(progress)
		}
	}

	// A paired sender is asked whether it will serve this code over the read
	// path. If it will, the bytes come from the fs protocol and the transfer
	// protocol is never opened, so a fetch between paired devices uses one
	// protocol rather than two.
	//
	// The sender decides, not the receiver: only it knows the path behind a
	// code, and only it can say whether that path is inside its shared roots.
	// A refusal here is not an error, it is the transfer path's turn.
	readErr := l.tryFetchViaRead(ctx, pi, code, outputDir, progress)
	switch {
	case readErr == nil:
		closeUnlessHandingOver(false)
		return &Peer{ID: pi.ID.String(), Code: code}, nil

	case errors.Is(readErr, errReadPathCommitted):
		// The read path was chosen, started, and failed. That is a failure,
		// not the transfer path's turn: falling through would ask for the
		// same bytes a second time over a different protocol, having already
		// refused them once. The bytes may well be what is wrong.
		closeUnlessHandingOver(false)
		return nil, readErr

	case ctx.Err() != nil:
		// The caller went away mid-decision. Falling through would open a
		// transfer that cannot finish.
		//
		// Safe to close here: tryFetchViaRead returns only once its goroutine
		// has sent its result, and that goroutine does nothing else.
		closeUnlessHandingOver(false)
		return nil, readErr
	}

	// Handing over. RegisterReceive closes progress when the transfer ends.
	l.node.RegisterReceive(ctx, pi, code, outputDir, progress)

	return &Peer{
		ID:   pi.ID.String(),
		Code: code,
	}, nil
}

// tryFetchViaRead pulls the code's file over the fs read path, reporting whether
// it took ownership of the transfer. It returns nil when the read path handled
// the fetch, and an error when the caller should fall back to the transfer path.
//
// It runs on the caller's goroutine rather than in the background because the
// decision itself must be made before anything is announced: a sender that
// cannot serve the code over the read path has to be asked through the
// transfer protocol instead, and starting two pulls for one code would leave a
// partial file and a duplicate advertisement behind.
func (l *Lantern) tryFetchViaRead(ctx context.Context, pi peer.AddrInfo, code string, outputDir string, progress chan<- p2p.TransferProgress) error {
	info, err := l.node.ResolveShare(ctx, pi, code)
	if err != nil || info == nil {
		// Not resolvable over the read path: an unpaired sender, a code it no
		// longer advertises, or a file outside its shared roots. All three are
		// the transfer path's normal case, not failures.
		return fmt.Errorf("read path unavailable for this share")
	}

	done := make(chan error, 1)
	go func() {
		// Deliberately does not close progress. receive owns that channel and
		// decides once, before either route starts, which of them is
		// responsible for closing it -- see the comment there.
		done <- l.node.FetchFS(ctx, pi, code, outputDir, progress)
	}()

	// Wait for the fetch, and only for the fetch. Selecting against ctx.Done()
	// here was wrong twice over.
	//
	// First: a fetch that fails reports an EventError carrying the transfer ID,
	// which finishes the session, which calls s.cancel(). Both arms are then
	// ready at once and Go picks between them at random, so about half the
	// time a real failure reached the caller as "context canceled" -- a reason
	// that invites a retry and names none of what went wrong.
	//
	// Second, which is worse: FetchFS reports Done before it returns, so a
	// *successful* fetch can finish the session and cancel this context before
	// the goroutine has sent its result. A file saved on disk was reported as
	// cancelled.
	//
	// Racing is unnecessary. The goroutine always sends, and FetchFS takes
	// this context, so it returns when the caller goes away as surely as it
	// returns when the transfer ends. There is nothing to wait for except the
	// fetch itself, and its error already says why if the context is why.
	if err := <-done; err != nil {
		// The read path was committed to. A failure here is a real failure
		// and must not silently restart as a transfer.
		return fmt.Errorf("%w: %w", errReadPathCommitted, err)
	}
	l.readPathFetches.Add(1)
	return nil
}

// RemoteFiles lists one level of dir on a connected peer. The remote side
// serves only its shared dirs and only to paired devices; anything else
// surfaces as an error.
func (l *Lantern) RemoteFiles(ctx context.Context, peerID, dir string) ([]ListEntry, error) {
	if l.node == nil || l.node.Host == nil {
		return nil, fmt.Errorf("node not ready")
	}
	id, err := peer.Decode(strings.TrimSpace(peerID))
	if err != nil {
		return nil, fmt.Errorf("invalid peer ID: %w", err)
	}
	host := l.node.Host
	var info peer.AddrInfo
	found := false
	for _, p := range host.Network().Peers() {
		if p == id {
			found = true
			info = peer.AddrInfo{ID: p, Addrs: host.Peerstore().Addrs(p)}
			break
		}
	}
	if !found {
		return nil, fmt.Errorf("peer %s is not connected", id.String())
	}
	return l.node.ListRemote(ctx, info, dir)
}

func (l *Lantern) forwardProgress(ctx context.Context, progress <-chan p2p.TransferProgress, session *Session) {
	for {
		select {
		case <-ctx.Done():
			// Drain what is already queued before giving up.
			//
			// A share's completion queues Done and then closes the channel and
			// cancels this context. Both can be ready by the time this goroutine
			// next reaches the select, and when both are, which one it takes is
			// arbitrary -- so a forwarder that returns on cancellation may
			// return without ever emitting the completion. The receiver has the
			// file; the sender waits forever. Closing the channel narrows that
			// window but does not remove it. Draining removes it.
			//
			// Everything drained here was produced before the cancellation, so
			// reporting it is reporting what happened, not reviving a
			// cancelled transfer.
			for {
				select {
				case p, ok := <-progress:
					if !ok {
						return
					}
					l.emitProgress(session, p)
				default:
					return
				}
			}
		case p, ok := <-progress:
			if !ok {
				return
			}
			l.emitProgress(session, p)
		}
	}
}

// emitProgress turns one reported transfer state into one session event.
func (l *Lantern) emitProgress(session *Session, p p2p.TransferProgress) {
	transferID := session.ID()
	switch {
	case p.Err != nil:
		l.emit(session, Event{TransferID: transferID, Type: EventError, Err: p.Err})
	case p.Done:
		l.emit(session, Event{TransferID: transferID, Type: EventTransferDone, FileName: p.FileName, Bytes: p.Bytes, Total: p.Total})
	default:
		l.emit(session, Event{TransferID: transferID, Type: EventTransferProgress, FileName: p.FileName, Bytes: p.Bytes, Total: p.Total})
	}
}

// Node exposes the underlying p2p node for daemon status (peer ID,
// listen addresses). It stays exported until the transport seam is
// extracted; callers must not close or mutate it.
func (l *Lantern) Node() *p2p.Node {
	return l.node
}

// Close shuts down the node and all subscriptions. It is idempotent and
// reports the first shutdown error.
func (l *Lantern) Close() error {
	l.closeOnce.Do(func() {
		l.closeErr = l.node.Close()
		l.mu.Lock()
		l.closed = true
		for id, sub := range l.subscribers {
			close(sub.channel)
			delete(l.subscribers, id)
		}
		l.mu.Unlock()
	})
	return l.closeErr
}

// emit delivers to global subscribers and the originating session. A code
// may have been reused by the time a canceled forwarder drains its queue.
//
// The lock is held across the whole fan-out, not just the snapshot. A snapshot
// read the subscriber list safely but left the sends outside the lock, and
// unsubscribe closes a subscriber's channel while holding that same lock — so
// an emit could send on a channel another goroutine had just closed. That is a
// data race, and worse than that: sending on a closed channel panics.
//
// It is reachable in normal use rather than only under stress. Closing a
// session unsubscribes it, and both CLI commands do `defer session.Close()` on
// the line after a transfer finishes — while the goroutine forwarding that
// transfer's progress may still be emitting.
//
// Nothing called from here re-enters this lock. The terminal callback runs
// under it, but it only finishes the session, which unsubscribes on a separate
// goroutine and so waits rather than deadlocks.
func (l *Lantern) emit(session *Session, e Event) {
	l.mu.Lock()
	defer l.mu.Unlock()

	select {
	case l.events <- e:
	default:
	}
	terminal := e.Type == EventTransferDone || e.Type == EventError
	for _, sub := range l.subscribers {
		if sub.session != nil && (session == nil || sub.session != session || e.TransferID != session.ID()) {
			continue
		}
		if terminal {
			select {
			case sub.channel <- e:
			default:
				select {
				case <-sub.channel:
				default:
				}
				select {
				case sub.channel <- e:
				default:
				}
			}
		} else {
			select {
			case sub.channel <- e:
			default:
			}
		}
		if terminal && sub.session != nil {
			if e.Type == EventTransferDone {
				session.finish(TransferDone)
			} else {
				session.finish(TransferFailed)
			}
		}
	}
}
