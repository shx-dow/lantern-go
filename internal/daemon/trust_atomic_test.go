package daemon

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const atomicPeerID = "12D3KooWAtomicPatch00000000000000000000000000000000"

// A PATCH names several fields, and a later invalid one used to leave the
// earlier ones applied: the caller was told the change failed while the peer
// had gained a tier. Validation now happens before anything is written.
func TestPatchTrustValidatesTheWholeRequestFirst(t *testing.T) {
	deviceRoot := t.TempDir()
	outside := t.TempDir()

	store, err := NewTrustStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Add(TrustSpec{PeerID: atomicPeerID, Alias: "laptop"}); err != nil {
		t.Fatal(err)
	}
	d := New(nil)
	d.Trust = store
	d.WritableRoots = []string{deviceRoot}
	h := NewHandler(d, "self", nil, true, 0, t.TempDir())

	body := fmt.Sprintf(`{"tier":"read-write","writable_roots":[%q]}`, outside)
	req := httptest.NewRequest(http.MethodPatch, "/v1/trust/"+atomicPeerID, strings.NewReader(body))
	req.SetPathValue("id", atomicPeerID)
	rec := httptest.NewRecorder()
	h.patchTrust(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body: %s", rec.Code, rec.Body.String())
	}
	got, ok := store.Get(atomicPeerID)
	if !ok {
		t.Fatal("the pairing disappeared")
	}
	if got.Tier != TierRead {
		t.Errorf("tier = %q after a rejected request, want %q: the first field was applied before the second was validated", got.Tier, TierRead)
	}
	if len(got.WritableRoots) != 0 {
		t.Errorf("writable roots = %v after a rejected request, want none", got.WritableRoots)
	}
}

// A PATCH must be able to clear an alias, and must refuse an empty tier
// instead of silently treating it as "read".
func TestPatchTrustDistinguishesEmptyFromOmitted(t *testing.T) {
	h := newTrustHandler(t, TrustEntry{PeerID: atomicPeerID, Alias: "laptop"})

	patch := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPatch, "/v1/trust/"+atomicPeerID, strings.NewReader(body))
		req.SetPathValue("id", atomicPeerID)
		rec := httptest.NewRecorder()
		h.patchTrust(rec, req)
		return rec
	}

	if rec := patch(`{"alias":""}`); rec.Code != http.StatusOK {
		t.Fatalf("clearing the alias returned %d: %s", rec.Code, rec.Body.String())
	}
	if got, _ := h.daemon.Trust.Get(atomicPeerID); got.Alias != "" {
		t.Errorf("alias = %q after an explicit clear, want empty", got.Alias)
	}

	if rec := patch(`{"tier":""}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("an empty tier returned %d, want 400: %s", rec.Code, rec.Body.String())
	}
	if got, _ := h.daemon.Trust.Get(atomicPeerID); got.Tier != TierRead {
		t.Errorf("tier = %q after a refused empty tier, want %q", got.Tier, TierRead)
	}
}

// A save failure must leave the running daemon on the old policy. Reporting an
// error while keeping the new grant in memory makes a failed change active
// until the next restart.
func TestPatchTrustSaveFailureRollsBack(t *testing.T) {
	h := newTrustHandler(t, TrustEntry{PeerID: atomicPeerID, Alias: "laptop"})
	h.daemon.Trust.save = func() error { return errors.New("disk full") }

	req := httptest.NewRequest(http.MethodPatch, "/v1/trust/"+atomicPeerID,
		strings.NewReader(`{"tier":"read-write","alias":"nas"}`))
	req.SetPathValue("id", atomicPeerID)
	rec := httptest.NewRecorder()
	h.patchTrust(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500; body: %s", rec.Code, rec.Body.String())
	}
	got, ok := h.daemon.Trust.Get(atomicPeerID)
	if !ok {
		t.Fatal("the pairing disappeared")
	}
	if got.Tier != TierRead {
		t.Errorf("tier = %q after a failed save, want %q", got.Tier, TierRead)
	}
	if got.Alias != "laptop" {
		t.Errorf("alias = %q after a failed save, want %q", got.Alias, "laptop")
	}
	if h.daemon.Trust.CanWrite(atomicPeerID) {
		t.Error("a peer that could not be saved gained write access in memory")
	}
}

// Adding a pairing that cannot be written must not leave a device trusted in
// memory either, for the same reason: it would work until the next restart.
func TestAddSaveFailureLeavesNoPairing(t *testing.T) {
	store, err := NewTrustStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	store.save = func() error { return errors.New("disk full") }

	_, err = store.Add(TrustSpec{PeerID: atomicPeerID, Alias: "laptop"})
	if err == nil {
		t.Fatal("Add reported success for a pairing that was not written")
	}
	if !errors.Is(err, ErrNotPersisted) {
		t.Errorf("error = %v, want it to identify a persistence failure", err)
	}
	if store.Trusted(atomicPeerID) {
		t.Error("a pairing that was not written is trusted in memory")
	}
}

// Case folding belongs to the filesystem, not to the check. On a
// case-sensitive host, /srv/Inbox is a different directory from /srv/inbox and
// must not be accepted as inside the granted root.
// Containment follows the filesystem's own case rules. Assuming every macOS
// volume folds case accepts a differently-cased sibling on a case-sensitive
// volume, which is the exact case this test would have skipped before.
func TestPathInsideUsesFilesystemCaseRules(t *testing.T) {
	root := filepath.Join(t.TempDir(), "Inbox")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	sibling := filepath.Join(filepath.Dir(root), "inbox")

	if _, err := os.Stat(sibling); err == nil {
		if !pathInside(filepath.Join(sibling, "file"), root) {
			t.Error("a case-insensitive filesystem should accept the differently-cased path")
		}
	} else if pathInside(filepath.Join(sibling, "file"), root) {
		t.Error("a case-sensitive filesystem accepted a differently-cased sibling as inside the root")
	}
	if !pathInside(filepath.Join(root, "file"), root) {
		t.Error("a path beneath the root was refused")
	}
}

func TestPatchRejectsBlankWritableRoots(t *testing.T) {
	root := t.TempDir()
	roots := []string{root}
	store, err := NewTrustStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Add(TrustSpec{PeerID: atomicPeerID, WritableRoots: roots, DeviceRoots: roots}); err != nil {
		t.Fatal(err)
	}
	for _, bad := range [][]string{{"", "  "}, {root, " "}} {
		if _, err := store.Patch(atomicPeerID, TrustPatch{WritableRoots: bad}, roots); err == nil {
			t.Fatalf("accepted %q", bad)
		}
		got, ok := store.Get(atomicPeerID)
		if !ok || len(got.WritableRoots) != 1 || got.WritableRoots[0] != root {
			t.Fatalf("restriction changed: %+v", got)
		}
	}
	got, err := store.Patch(atomicPeerID, TrustPatch{WritableRoots: []string{}}, roots)
	if err != nil || len(got.WritableRoots) != 0 {
		t.Fatalf("explicit clear: %+v, %v", got, err)
	}
}
