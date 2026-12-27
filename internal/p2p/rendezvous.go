package p2p

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/ipfs/go-cid"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/multiformats/go-multihash"
	"github.com/shx-dow/lantern-go/internal/storage"
)

func (n *Node) peerFilePath(code string) (string, error) {
	if code == "" || code == "." || code == ".." || filepath.Base(code) != code {
		return "", fmt.Errorf("invalid code %q", code)
	}
	dir := n.localDir
	if dir == "" {
		dir = os.TempDir()
	}
	return filepath.Join(dir, "lantern-"+code+".peer"), nil
}

// AdvertiseLocal stores the device's addresses under its rendezvous code.
// DiscoverLocal reads the same directory, so devices with separate data
// directories use the DHT to resolve the code.
func (n *Node) AdvertiseLocal(code string) error {
	info := peer.AddrInfo{
		ID:    n.Host.ID(),
		Addrs: n.Host.Addrs(),
	}
	if info.ID == "" {
		return fmt.Errorf("local host has no peer ID")
	}
	data, err := json.Marshal(info)
	if err != nil {
		return err
	}
	destination, err := n.peerFilePath(code)
	if err != nil {
		return err
	}
	if err := storage.WritePrivateFile(destination, data); err != nil {
		return fmt.Errorf("write local advertisement: %w", err)
	}
	return nil
}

// DiscoverLocal reads a local advertisement; corrupt entries are removed
// and reported as errors so callers fall through to the DHT.
func (n *Node) DiscoverLocal(ctx context.Context, code string) (*peer.AddrInfo, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	default:
	}
	path, err := n.peerFilePath(code)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var info peer.AddrInfo
	if err := json.Unmarshal(data, &info); err != nil {
		_ = os.Remove(path)
		return nil, err
	}
	if info.ID == "" {
		_ = os.Remove(path)
		return nil, fmt.Errorf("local advertisement has no peer ID")
	}
	return &info, nil
}

// ClearLocal removes a local advertisement; invalid codes are ignored.
func (n *Node) ClearLocal(code string) {
	path, err := n.peerFilePath(code)
	if err != nil {
		return
	}
	_ = os.Remove(path)
}

// Discovery timing policy for DHT advertisement and lookup.
const (
	customSeedRetryInterval   = 5 * time.Second
	advertiseInterval         = time.Hour
	advertiseRetryInterval    = 30 * time.Second
	maxAdvertiseRetryInterval = 10 * time.Minute
	defaultDiscoverTimeout    = 30 * time.Second
	dhtLookupTimeout          = 3 * time.Second
	discoverPollInterval      = 500 * time.Millisecond
	mdnsExpiryKey             = "lantern/mdns-expiry"
	maxLANAttempts            = 4
)

// Seed an empty routing table one peer per poll. A connection only gives
// the DHT a route. Only a provider lookup can select the rendezvous peer.
func (n *Node) seedLAN(ctx context.Context, tried map[peer.ID]bool) {
	// Once started, continue after misses. The first LAN peer may itself
	// have no route to the advertiser.
	if len(tried) >= maxLANAttempts {
		return
	}
	ps := n.Host.Peerstore()
	for _, id := range ps.PeersWithAddrs() {
		if tried[id] || id == n.Host.ID() {
			continue
		}
		value, _ := ps.Get(id, mdnsExpiryKey)
		expiry, ok := value.(time.Time)
		if !ok || time.Now().After(expiry) {
			continue
		}
		tried[id] = true
		dialCtx, cancel := context.WithTimeout(ctx, dhtLookupTimeout)
		_ = n.Host.Connect(dialCtx, peer.AddrInfo{ID: id})
		cancel()
		return
	}
}

func (n *Node) missingCustomRoute() bool {
	return n.customSeeds && n.DHT != nil && n.DHT.RoutingTable().Size() == 0
}

// Share the cooldown across concurrent lookups and advertisements.
// Bootstrap schedules asynchronous work and does not confirm a route.
func (n *Node) retryBootstrap(ctx context.Context) {
	if ctx.Err() != nil || !n.missingCustomRoute() {
		return
	}
	n.bootstrapMu.Lock()
	defer n.bootstrapMu.Unlock()
	if time.Now().Before(n.nextBootstrap) || ctx.Err() != nil {
		return
	}
	n.nextBootstrap = time.Now().Add(customSeedRetryInterval)
	_ = n.DHT.Bootstrap(ctx)
}

// Advertise re-provides code on the DHT until ctx ends, refreshing on
// advertiseInterval. Provide failures are best-effort: the share stays up
// for mDNS and local discovery (late joiners), retrying with backoff
// instead of failing the transfer. Only ctx cancellation ends the loop.
func (n *Node) Advertise(ctx context.Context, code string) error {
	c := codeToCID(code)

	ticker := time.NewTicker(advertiseInterval)
	defer ticker.Stop()

	initial := advertiseRetryInterval
	if n.customSeeds {
		initial = customSeedRetryInterval
	}
	backoff := initial
	for {
		if err := n.DHT.Provide(ctx, c, true); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			n.retryBootstrap(ctx)
			fmt.Fprintf(os.Stderr, "lantern: DHT provide failed (retrying): %v\n", err)
			select {
			case <-time.After(backoff):
				backoff *= 2
				if backoff > maxAdvertiseRetryInterval {
					backoff = maxAdvertiseRetryInterval
				}
			case <-ctx.Done():
				return ctx.Err()
			}
			continue
		}
		backoff = initial

		select {
		case <-ticker.C:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// Discover returns the first provider for code, preferring local
// advertisements. Without a caller deadline it waits defaultDiscoverTimeout.
func (n *Node) Discover(ctx context.Context, code string) (peer.AddrInfo, error) {
	return n.discover(ctx, code, false)
}

// discover is Discover with control over whether a hit consumes the local
// advertisement. A pairing keeps it until the invitation expires, so a second
// attempt still reaches the inviter and is refused as used rather than looking
// like an offline device.
func (n *Node) discover(ctx context.Context, code string, keepLocal bool) (peer.AddrInfo, error) {
	c := codeToCID(code)

	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, defaultDiscoverTimeout)
		defer cancel()
	}

	tried := make(map[peer.ID]bool)
	poll := time.NewTimer(discoverPollInterval)
	defer poll.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return peer.AddrInfo{}, fmt.Errorf("no peers found for code: %w", err)
		}
		if pi, err := n.DiscoverLocal(ctx, code); err == nil {
			if !keepLocal {
				n.ClearLocal(code)
			}
			return *pi, nil
		}

		// A hand-built Node in a test has no DHT; local advertisements are the
		// only rendezvous it can offer, so do not dereference it.
		var peers []peer.AddrInfo
		if n.DHT != nil {
			if ctx.Err() == nil {
				n.retryBootstrap(ctx)
				n.seedLAN(ctx, tried)
			}
			dhtCtx, dhtCancel := context.WithTimeout(ctx, dhtLookupTimeout)
			var err error
			peers, err = n.DHT.FindProviders(dhtCtx, c)
			dhtCancel()
			if err != nil {
				peers = nil
			}
			if len(peers) == 0 && ctx.Err() == nil {
				n.seedLAN(ctx, tried)
			}
		}
		for _, p := range peers {
			if p.ID == n.Host.ID() {
				continue
			}
			return p, nil
		}

		select {
		case <-poll.C:
			poll.Reset(discoverPollInterval)
		case <-ctx.Done():
			return peer.AddrInfo{}, fmt.Errorf("no peers found for code: %w", ctx.Err())
		}
	}
}

func codeToCID(code string) cid.Cid {
	h, err := multihash.Sum([]byte(code), multihash.SHA2_256, -1)
	if err != nil {
		panic(err)
	}
	return cid.NewCidV1(cid.Raw, h)
}

// pairedLookupTimeout bounds one paired-device lookup. The caller is already
// about to dial and has no other address to try, so waiting a little is
// worthwhile; waiting as long as a share-code lookup would make an offline
// paired device feel like a hang.
const pairedLookupTimeout = 15 * time.Second

// PairedLookupKey is the rendezvous name two paired devices share. It is
// derived from both peer IDs in sorted order under a domain separator, so both
// sides compute the same name and neither can be found under it by a device
// that knows only one of them. The peer IDs are not secrets; the gate is that
// a device advertises this name only for devices it has paired with.
//
// The "paired-" prefix keeps a pairing name from colliding with a share code
// (hex) or an invitation's "pair-" name.
func PairedLookupKey(a, b peer.ID) string {
	x, y := a.String(), b.String()
	if x > y {
		x, y = y, x
	}
	sum := sha256.Sum256([]byte("lantern/paired-lookup/1\x00" + x + "\x00" + y))
	return "paired-" + base64.RawURLEncoding.EncodeToString(sum[:])
}

// AdvertisePaired publishes this node's addresses under the name it shares
// with other, until ctx ends. It is how a paired device whose cached address
// has gone stale — a laptop that moved networks — is found again without mDNS
// or a --peer flag.
//
// Only the device being advertised for can derive the same name from its own
// ID and this one's, so this is a pairing's rendezvous, not a public listing.
func (n *Node) AdvertisePaired(ctx context.Context, other peer.ID) error {
	if n == nil || n.Host == nil {
		return fmt.Errorf("node is not running")
	}
	if n.DHT == nil {
		return fmt.Errorf("DHT discovery is not available on this node")
	}
	return n.Advertise(ctx, PairedLookupKey(n.Host.ID(), other))
}

// FindPaired returns where other is advertising the name the two devices
// share. It accepts only other's own provider record: a third party that
// learned both peer IDs and advertised the same name cannot redirect this
// dial to itself.
func (n *Node) FindPaired(ctx context.Context, other peer.ID) (peer.AddrInfo, error) {
	if n == nil || n.Host == nil {
		return peer.AddrInfo{}, fmt.Errorf("node is not ready")
	}
	if n.DHT == nil {
		return peer.AddrInfo{}, fmt.Errorf("DHT discovery is not available on this node")
	}
	// Waiters cancel independently. One canceled file request must not abort
	// discovery for another operation headed to the same device.
	result := n.pairedLookups.DoChan(other.String(), func() (any, error) {
		lookupCtx, cancel := context.WithTimeout(n.ctx, pairedLookupTimeout)
		defer cancel()
		return n.findPaired(lookupCtx, other)
	})
	select {
	case <-ctx.Done():
		return peer.AddrInfo{}, ctx.Err()
	case found := <-result:
		if found.Err != nil {
			return peer.AddrInfo{}, found.Err
		}
		return found.Val.(peer.AddrInfo), nil
	}
}

func (n *Node) findPaired(ctx context.Context, other peer.ID) (peer.AddrInfo, error) {
	store := n.Host.Peerstore()
	known := make(map[string]bool)
	for _, addr := range store.Addrs(other) {
		known[string(addr.Bytes())] = true
	}
	providers := n.DHT.FindProvidersAsync(ctx, codeToCID(PairedLookupKey(n.Host.ID(), other)), 0)
	found := false
	for p := range providers {
		if p.ID != other {
			continue
		}
		found = true
		for _, addr := range p.Addrs {
			if !known[string(addr.Bytes())] {
				return p, nil
			}
		}
	}
	if !found {
		if err := ctx.Err(); err != nil {
			return peer.AddrInfo{}, fmt.Errorf("look up paired device %s: %w", other, err)
		}
		return peer.AddrInfo{}, fmt.Errorf("paired device %s is not advertising an address", other)
	}

	// The DHT can emit a cached provider first and suppress later duplicates,
	// but it still merges the later addresses into the peerstore. If the
	// provider search found no new route, try routing by the verified peer ID.
	info := store.PeerInfo(other)
	for _, addr := range info.Addrs {
		if !known[string(addr.Bytes())] {
			return info, nil
		}
	}
	if routed, err := n.DHT.FindPeer(ctx, other); err == nil && len(routed.Addrs) > 0 {
		return routed, nil
	}
	if len(info.Addrs) > 0 {
		return info, nil
	}
	return peer.AddrInfo{}, fmt.Errorf("paired device %s is not advertising an address", other)
}
