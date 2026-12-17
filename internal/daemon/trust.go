package daemon

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/multiformats/go-multiaddr"
	"github.com/multiformats/go-multiaddr/net"

	"github.com/shx-dow/lantern-go/internal/paths"
	"github.com/shx-dow/lantern-go/internal/storage"
)

// AccessTier is what one paired device is allowed to do on this device.
//
// Tiers replace the old "pairing implies everything" model. A pairing is a
// long-lived, one-directional grant, so what it actually confers has to be
// chosen deliberately rather than inherited from the fact that pairing exists.
//
// The tiers are ordered, and a tier includes everything below it.
type AccessTier string

const (
	// TierNone grants nothing: the peer stays paired, so it is not an error,
	// but it can neither read nor write. Useful for keeping a pairing without
	// the standing capability.
	TierNone AccessTier = "none"
	// TierRead reads inside this device's shared dirs. This is the default for
	// a newly paired device, so pairing alone never confers a write.
	TierRead AccessTier = "read"
	// TierReadWrite adds writes inside this device's writable roots.
	TierReadWrite AccessTier = "read-write"
)

// DefaultTier is what a newly paired device gets. It is deliberately
// read-only: pairing a device should never hand it the ability to change this
// one without a second, explicit decision.
const DefaultTier = TierRead

// AllTiers lists every tier, for help text and validation errors.
var AllTiers = []AccessTier{TierNone, TierRead, TierReadWrite}

// ParseTier reads a tier name. An empty string means DefaultTier, which is how
// entries written before tiers existed get a defined meaning rather than
// failing to load.
func ParseTier(v string) (AccessTier, error) {
	t := AccessTier(strings.ToLower(strings.TrimSpace(v)))
	if t == "" {
		return DefaultTier, nil
	}
	for _, known := range AllTiers {
		if t == known {
			return t, nil
		}
	}
	names := make([]string, 0, len(AllTiers))
	for _, known := range AllTiers {
		names = append(names, string(known))
	}
	return "", fmt.Errorf("unknown access tier %q (want one of: %s)", v, strings.Join(names, ", "))
}

// CanRead reports whether this tier may read inside the shared dirs.
func (t AccessTier) CanRead() bool { return t == TierRead || t == TierReadWrite }

// CanWrite reports whether this tier may write.
func (t AccessTier) CanWrite() bool { return t == TierReadWrite }

// AtLeast reports whether t is at least as capable as other.
func (t AccessTier) AtLeast(other AccessTier) bool { return t.rank() >= other.rank() }

func (t AccessTier) rank() int {
	switch t {
	case TierReadWrite:
		return 2
	case TierRead:
		return 1
	default:
		return 0
	}
}

// TrustEntry is one paired device: its stable libp2p peer ID, a human alias,
// and what it is allowed to do.
//
// Tier is the standing capability the pairing confers. WritableRoots, when set,
// narrows where that device may write to a subset of this device's writable
// roots; it can never widen them, because --writable-dirs is the operator's
// hard bound and per-peer configuration only restricts further.
//
// Addrs are the last addresses this device was seen at, with SeenAt saying
// when. They are a cache, not a promise: they let a restart reach a paired
// device immediately instead of waiting for the network to announce it
// again. Anything recorded here may be stale, so a dial is still expected
// to fail and be retried by discovery.
type TrustEntry struct {
	PeerID        string     `json:"peer_id"`
	Alias         string     `json:"alias,omitempty"`
	AddedAt       string     `json:"added_at"`
	Tier          AccessTier `json:"tier,omitempty"`
	WritableRoots []string   `json:"writable_roots,omitempty"`
	Addrs         []string   `json:"addrs,omitempty"`
	SeenAt        string     `json:"seen_at,omitempty"`
}

// WriteScope reports where this paired device may write: the effective roots,
// which are its own subset if it has one, otherwise the device's own writable
// roots.
func (e TrustEntry) WriteScope(deviceRoots []string) []string {
	if len(e.WritableRoots) > 0 {
		return e.WritableRoots
	}
	return deviceRoots
}

// MaxTrackedAddrs bounds how many addresses one peer keeps. A device on a
// normal network offers a handful; the bound stops a peer that advertises
// many (or changes them often) from growing the trust file without limit.
const MaxTrackedAddrs = 8

// UpdateAddrs records where a peer was last seen. It never fails a
// transfer: a peerstore problem is not worth interrupting a request for,
// so a save failure is returned but callers may ignore it. Addresses that
// are loopback are dropped, since they are meaningless on another machine.
func (s *TrustStore) UpdateAddrs(peerID string, addrs []string) error {
	clean := usableAddrs(addrs)
	if len(clean) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	prev, ok := s.byID[peerID]
	if !ok {
		// Not a paired device; do not start tracking strangers.
		return nil
	}
	e := prev
	merged := make([]string, 0, MaxTrackedAddrs)
	// Filter the combined list, not just the new addresses, so an entry
	// stored before this rule existed is cleaned up on the next update.
	for _, a := range usableAddrs(append(append([]string(nil), e.Addrs...), clean...)) {
		if len(merged) >= MaxTrackedAddrs {
			break
		}
		if !slices.Contains(merged, a) {
			merged = append(merged, a)
		}
	}
	e.Addrs = merged
	e.SeenAt = time.Now().UTC().Format(time.RFC3339)

	// A paired read calls this after every range, and each save marshals and
	// rewrites the whole store while holding the lock access decisions take.
	// When the addresses are unchanged there is nothing to persist, so keep
	// the fresh SeenAt in memory and leave the disk alone: a long download
	// then stops writing the file once per chunk.
	if slices.Equal(merged, prev.Addrs) {
		s.byID[peerID] = e
		return nil
	}

	s.byID[peerID] = e
	if err := s.saveLocked(); err != nil {
		s.byID[peerID] = prev
		return fmt.Errorf("%w: %v", ErrNotPersisted, err)
	}
	return nil
}

// usableAddrs keeps addresses worth dialling on another machine.
func usableAddrs(addrs []string) []string {
	var out []string
	for _, a := range addrs {
		if a == "" {
			continue
		}
		ma, err := multiaddr.NewMultiaddr(a)
		if err != nil {
			continue
		}
		// Loopback and unspecified addresses never help across machines.
		if ip, err := manet.ToIP(ma); err == nil && (ip.IsLoopback() || ip.IsUnspecified()) {
			continue
		}
		out = append(out, a)
	}
	return out
}

// TrustStore persists paired devices in <dataDir>/trusted_peers.json.
type TrustStore struct {
	mu     sync.Mutex
	path   string
	byID   map[string]TrustEntry
	grants map[string]*writeGrant
	// save, when set, replaces the on-disk write. Tests use it to exercise a
	// persistence failure without depending on filesystem permissions.
	save func() error
}

// A grant belongs to one uninterrupted write authorization. Publication
// holds a read lock only during placement, never while receiving a body.
// Publishers must not call back into the store while holding this lock.
type writeGrant struct {
	mu      sync.RWMutex
	revoked bool
}

func (g *writeGrant) publish(place func() error) error {
	g.mu.RLock()
	defer g.mu.RUnlock()
	if g.revoked {
		return errors.New("write permission revoked during transfer; nothing was placed")
	}
	return place()
}

func (s *TrustStore) writeEntry(id string) (TrustEntry, *writeGrant, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id = peerIDOf(id)
	entry, ok := s.byID[id]
	if !ok {
		return TrustEntry{}, nil, false
	}
	if s.grants == nil {
		s.grants = make(map[string]*writeGrant)
	}
	if s.grants[id] == nil {
		s.grants[id] = new(writeGrant)
	}
	return entry, s.grants[id], true
}

// Called under s.mu only after persistence succeeds. A later regrant
// gets a fresh object, so it cannot revive an earlier transfer.
func (s *TrustStore) revokeLocked(id string) {
	if g := s.grants[id]; g != nil {
		g.mu.Lock()
		g.revoked = true
		g.mu.Unlock()
		delete(s.grants, id)
	}
}

func (s *TrustStore) invalidateChangedGrantLocked(prev, next TrustEntry) {
	if prev.Tier != next.Tier || !slices.Equal(prev.WritableRoots, next.WritableRoots) {
		s.revokeLocked(next.PeerID)
	}
}

// NewTrustStore loads path (missing file = empty store).
func NewTrustStore(dataDir string) (*TrustStore, error) {
	if dataDir == "" {
		// Pairing records must survive a reboot; see paths.Data.
		dataDir = paths.Data()
	}
	if err := os.MkdirAll(dataDir, storage.PrivateDirPerm); err != nil {
		return nil, fmt.Errorf("create data directory: %w", err)
	}
	s := &TrustStore{path: filepath.Join(dataDir, paths.TrustFileName), byID: make(map[string]TrustEntry)}
	raw, err := os.ReadFile(s.path)
	if err != nil {
		if os.IsNotExist(err) {
			return s, nil
		}
		return nil, fmt.Errorf("read trust store: %w", err)
	}
	var list []TrustEntry
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, fmt.Errorf("parse trust store: %w", err)
	}
	for _, e := range list {
		if e.PeerID != "" {
			// An entry written before tiers existed has no tier. Default it
			// rather than rejecting the file, so an upgrade does not lose
			// pairings; the effective tier becomes the safe default.
			if e.Tier == "" {
				e.Tier = DefaultTier
			}
			s.byID[e.PeerID] = e
		}
	}
	return s, nil
}

func (s *TrustStore) saveLocked() error {
	if s.save != nil {
		return s.save()
	}
	raw, err := json.MarshalIndent(s.listLocked(), "", "  ")
	if err != nil {
		return err
	}
	return storage.WritePrivateFile(s.path, raw)
}

// TrustSpec describes a pairing: who, what they are called, what they may do,
// and where they may write.
type TrustSpec struct {
	PeerID        string
	Alias         string
	Tier          string
	WritableRoots []string
	// DeviceRoots is this device's own --writable-dirs. Per-peer roots are
	// checked against it, so a peer can only ever be narrowed.
	DeviceRoots []string
}

// ErrNotPersisted marks a pairing change that was refused because it could not
// be written to disk. The store is left exactly as it was, so what a caller is
// told and what the next restart loads agree.
var ErrNotPersisted = errors.New("pairing change could not be saved")

// Add pairs peerID, validating the tier and confining the writable roots.
func (s *TrustStore) Add(spec TrustSpec) (TrustEntry, error) {
	return s.add(spec, false)
}

func (s *TrustStore) aliasTakenLocked(id, alias string) bool {
	if alias == "" {
		return false
	}
	for other, entry := range s.byID {
		if other != id && strings.EqualFold(strings.TrimSpace(entry.Alias), alias) {
			return true
		}
	}
	return false
}

func (s *TrustStore) add(spec TrustSpec, invitation bool) (TrustEntry, error) {
	peerID := strings.TrimSpace(spec.PeerID)
	if peerID == "" {
		return TrustEntry{}, fmt.Errorf("peer_id must not be empty")
	}
	tier, err := ParseTier(spec.Tier)
	if err != nil {
		return TrustEntry{}, err
	}
	roots, err := confineRoots(spec.WritableRoots, spec.DeviceRoots)
	if err != nil {
		return TrustEntry{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC().Format(time.RFC3339)
	e := TrustEntry{
		PeerID:        peerID,
		Alias:         strings.TrimSpace(spec.Alias),
		AddedAt:       now,
		Tier:          tier,
		WritableRoots: roots,
	}
	// Re-pairing an existing device keeps its added date and cached addresses,
	// so granting a tier back does not read as a brand new pairing.
	prev, existed := s.byID[peerID]
	if invitation && existed {
		return prev, nil
	}
	if s.aliasTakenLocked(peerID, e.Alias) {
		if !invitation {
			return TrustEntry{}, fmt.Errorf("device alias %q is already in use", e.Alias)
		}
		// The inviter may already have saved its half. Keep the pairing
		// addressable by ID without claiming another device's name.
		e.Alias = ""
	}
	if existed {
		e.AddedAt = prev.AddedAt
		e.Addrs = prev.Addrs
		e.SeenAt = prev.SeenAt
	}
	s.byID[peerID] = e
	if err := s.saveLocked(); err != nil {
		// A pairing that was not written would vanish at restart, so do not
		// let it take effect now either.
		if existed {
			s.byID[peerID] = prev
		} else {
			delete(s.byID, peerID)
		}
		return TrustEntry{}, fmt.Errorf("%w: %v", ErrNotPersisted, err)
	}
	s.invalidateChangedGrantLocked(prev, e)
	return e, nil
}

// mutate applies change to one pairing under the store lock and writes the
// result as a single operation. If the write fails the previous entry is put
// back, so a failed change cannot linger in memory until the next restart.
func (s *TrustStore) mutate(peerID string, change func(*TrustEntry) error) (TrustEntry, error) {
	peerID = peerIDOf(peerID)
	s.mu.Lock()
	defer s.mu.Unlock()
	prev, ok := s.byID[peerID]
	if !ok {
		return TrustEntry{}, fmt.Errorf("peer not found")
	}
	next := prev
	if err := change(&next); err != nil {
		return TrustEntry{}, err
	}
	if next.Alias != prev.Alias && s.aliasTakenLocked(peerID, next.Alias) {
		return TrustEntry{}, fmt.Errorf("device alias %q is already in use", next.Alias)
	}
	s.byID[peerID] = next
	if err := s.saveLocked(); err != nil {
		s.byID[peerID] = prev
		return TrustEntry{}, fmt.Errorf("%w: %v", ErrNotPersisted, err)
	}
	s.invalidateChangedGrantLocked(prev, next)
	return next, nil
}

// SetTier changes one paired device's tier, leaving everything else alone.
func (s *TrustStore) SetTier(peerID, tier string) (TrustEntry, error) {
	t, err := ParseTier(tier)
	if err != nil {
		return TrustEntry{}, err
	}
	return s.mutate(peerID, func(e *TrustEntry) error {
		e.Tier = t
		return nil
	})
}

// SetAlias renames one paired device, leaving its tier, roots, and cached
// addresses alone.
func (s *TrustStore) SetAlias(peerID, alias string) (TrustEntry, error) {
	return s.mutate(peerID, func(e *TrustEntry) error {
		e.Alias = strings.TrimSpace(alias)
		return nil
	})
}

// SetWritableRoots confines one paired device to a subset of this device's
// writable roots. Passing none clears the restriction, returning the device to
// its full writable roots.
func (s *TrustStore) SetWritableRoots(peerID string, roots, deviceRoots []string) (TrustEntry, error) {
	confined, err := confineRoots(roots, deviceRoots)
	if err != nil {
		return TrustEntry{}, err
	}
	return s.mutate(peerID, func(e *TrustEntry) error {
		e.WritableRoots = confined
		return nil
	})
}

// TrustPatch describes a change to an existing pairing. A nil field is left
// alone. Every field is validated before anything is applied, and the result is
// persisted in one write, so a request that names several fields cannot
// half-succeed.
type TrustPatch struct {
	Alias         *string
	Tier          *string
	WritableRoots []string
}

// Patch applies a validated, atomic change to one pairing.
func (s *TrustStore) Patch(peerID string, patch TrustPatch, deviceRoots []string) (TrustEntry, error) {
	var tier AccessTier
	if patch.Tier != nil {
		t, err := ParseTier(*patch.Tier)
		if err != nil {
			return TrustEntry{}, err
		}
		tier = t
	}
	var roots []string
	if patch.WritableRoots != nil {
		confined, err := confineRoots(patch.WritableRoots, deviceRoots)
		if err != nil {
			return TrustEntry{}, err
		}
		roots = confined
	}
	return s.mutate(peerID, func(e *TrustEntry) error {
		if patch.Alias != nil {
			e.Alias = strings.TrimSpace(*patch.Alias)
		}
		if patch.Tier != nil {
			e.Tier = tier
		}
		if patch.WritableRoots != nil {
			e.WritableRoots = roots
		}
		return nil
	})
}

// confineRoots keeps only roots that sit inside one of the device's own
// writable roots.
//
// Per-peer configuration may narrow the device's writable set and never
// widen it. That direction is what makes it safe to let a pairing record carry
// paths at all: a peer cannot name its way past --writable-dirs, even if the
// record is edited by hand or synced in from another machine.
func confineRoots(wanted, deviceRoots []string) ([]string, error) {
	if len(wanted) == 0 {
		return nil, nil
	}
	if len(deviceRoots) == 0 {
		return nil, fmt.Errorf("this device has no writable roots, so no per-peer writable root can be inside them")
	}
	resolved := make([]string, 0, len(deviceRoots))
	for _, r := range deviceRoots {
		abs, err := filepath.Abs(r)
		if err != nil {
			return nil, fmt.Errorf("resolve writable root: %w", err)
		}
		// Compare canonical paths, not the names the caller typed. A wanted
		// root that is a symlink to somewhere outside the device's writable
		// dirs would otherwise pass a lexical check and hand the peer the
		// link's target.
		resolved = append(resolved, canonicalPath(abs))
	}
	var kept []string
	for _, w := range wanted {
		w = strings.TrimSpace(w)
		if w == "" {
			return nil, fmt.Errorf("writable roots cannot contain blank paths")
		}
		abs, err := filepath.Abs(w)
		if err != nil {
			return nil, fmt.Errorf("resolve writable root: %w", err)
		}
		canonical := canonicalPath(abs)
		ok := false
		for _, r := range resolved {
			if pathInside(canonical, r) {
				ok = true
				// Keep the path the caller named. It is the one the fs
				// resolver will see, and it is proven to resolve inside a
				// device root.
				kept = append(kept, abs)
				break
			}
		}
		if !ok {
			return nil, fmt.Errorf("writable root %q is outside this device's writable dirs (%s); a peer can only be narrowed, never widened",
				abs, strings.Join(resolved, ", "))
		}
	}
	return kept, nil
}

// canonicalPath returns p with every symlink on its longest existing prefix
// evaluated. A path that does not exist yet is still checked against where it
// would land once created, which is what a lexical comparison misses.
func canonicalPath(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		return filepath.Clean(p)
	}
	var missing []string
	probe := abs
	for i := 0; i < 64; i++ {
		resolved, err := filepath.EvalSymlinks(probe)
		if err == nil {
			for j := len(missing) - 1; j >= 0; j-- {
				resolved = filepath.Join(resolved, missing[j])
			}
			return resolved
		}
		parent := filepath.Dir(probe)
		if parent == probe {
			return abs
		}
		missing = append(missing, filepath.Base(probe))
		probe = parent
	}
	return abs
}

// pathInside reports whether path is root or sits beneath it. Per-peer roots
// are compared the same way the fs resolver compares destinations, so a peer
// cannot use a shared prefix to escape: /srv/inbox-evil does not sit inside
// /srv/inbox. Case is decided per component by the filesystem that holds it.
func pathInside(path, root string) bool {
	return paths.Within(path, root)
}

// Remove unpairs peerID. The bool reports whether the device was paired. If the
// revocation cannot be written, the entry is restored and the error returned,
// so a caller never reports success for a change that would not survive a
// restart.
func (s *TrustStore) Remove(peerID string) (bool, error) {
	peerID = peerIDOf(peerID)
	s.mu.Lock()
	defer s.mu.Unlock()
	prev, ok := s.byID[peerID]
	if !ok {
		return false, nil
	}
	delete(s.byID, peerID)
	if err := s.saveLocked(); err != nil {
		s.byID[peerID] = prev
		return false, err
	}
	s.revokeLocked(peerID)
	return true, nil
}

// List returns paired devices.
func (s *TrustStore) List() []TrustEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.listLocked()
}

func (s *TrustStore) listLocked() []TrustEntry {
	out := make([]TrustEntry, 0, len(s.byID))
	for _, e := range s.byID {
		out = append(out, e)
	}
	slices.SortFunc(out, func(a, b TrustEntry) int { return cmp.Compare(a.PeerID, b.PeerID) })
	return out
}

// Get returns one paired device's entry.
func (s *TrustStore) Get(peerID string) (TrustEntry, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.byID[peerIDOf(peerID)]
	return e, ok
}

// Tier returns one paired device's tier. An unknown peer reads as TierNone, so
// an unpaired device is refused rather than defaulting to some capability.
func (s *TrustStore) Tier(peerID string) AccessTier {
	e, ok := s.Get(peerID)
	if !ok {
		return TierNone
	}
	if e.Tier == "" {
		return DefaultTier
	}
	return e.Tier
}

// CanRead reports whether a peer may read inside the shared dirs.
func (s *TrustStore) CanRead(peerID string) bool { return s.Tier(peerID).CanRead() }

// CanWrite reports whether a peer is at a tier that permits writes. It says
// nothing about whether this device allows writes at all: that is the daemon's
// own WritesEnabled gate, and both must be true for a write to land.
func (s *TrustStore) CanWrite(peerID string) bool { return s.Tier(peerID).CanWrite() }

// Trusted reports whether peerID is paired. It is the pairing gate, not an
// access grant: a paired device at TierNone is still paired.
func (s *TrustStore) Trusted(peerID string) bool {
	_, ok := s.Get(peerID)
	return ok
}
