package daemon

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestLegacyAmbiguousAlias(t *testing.T) {
	a, b := newPeerID(t), newPeerID(t)
	for _, ids := range [][2]string{{a, b}, {b, a}} {
		dir := t.TempDir()
		s, err := NewTrustStore(dir)
		if err != nil {
			t.Fatal(err)
		}
		for i, name := range []string{"Laptop", "laptop"} {
			s.byID[ids[i]] = TrustEntry{PeerID: ids[i], Alias: name, Tier: TierRead}
		}
		if err := s.saveLocked(); err != nil {
			t.Fatal(err)
		}
		s, err = NewTrustStore(dir)
		if err != nil {
			t.Fatal(err)
		}
		d := New(nil)
		d.Trust = s
		h := NewHandler(d, "self", nil, true, 0, dir)
		for _, resolve := range []func(string) (string, error){h.resolveRef, h.resolveTrustRef} {
			for _, name := range []string{"Laptop", "laptop", " LAPTOP "} {
				if id, err := resolve(name); err == nil || !strings.Contains(err.Error(), "ambiguous") || id != "" {
					t.Fatalf("%q resolved to %q, %v", name, id, err)
				}
			}
			for _, id := range ids {
				if got, err := resolve(id); err != nil || got != id {
					t.Fatalf("ID resolved to %q, %v", got, err)
				}
			}
		}
		mux := http.NewServeMux()
		h.Routes(mux)
		before := s.List()
		for _, method := range []string{"PATCH", "DELETE"} {
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, httptest.NewRequest(method, "/v1/trust/Laptop", strings.NewReader(`{"tier":"read-write"}`)))
			if w.Code != 400 || !reflect.DeepEqual(before, s.List()) {
				t.Fatalf("%s: %d %s", method, w.Code, w.Body)
			}
		}
		if _, err := s.Patch(a, TrustPatch{Tier: new(string(TierNone))}, nil); err != nil {
			t.Fatal(err)
		}
		if _, err := s.SetAlias(a, "desktop"); err != nil {
			t.Fatal(err)
		}
		if got, err := h.resolveRef("Laptop"); err != nil || got != b {
			t.Fatalf("after rename: %q %v", got, err)
		}
	}
}

func TestAliasCannotRedirectUnpairedPeerID(t *testing.T) {
	d := pairingDaemon(t)
	id := newPeerID(t)
	if _, err := d.Trust.Add(TrustSpec{PeerID: newPeerID(t), Alias: id}); err != nil {
		t.Fatal(err)
	}
	h := NewHandler(d, "self", nil, true, 0, t.TempDir())
	if got, err := h.resolveRef(id); err != nil || got != id {
		t.Fatalf("transfer resolved to %q, %v", got, err)
	}
	if got, err := h.resolveTrustRef(id); err == nil || got != "" {
		t.Fatalf("trust resolved to %q, %v", got, err)
	}
}

func TestAliasCollisionIsAtomic(t *testing.T) {
	s := pairingDaemon(t).Trust
	for _, name := range []string{"Laptop", "Desktop"} {
		if _, err := s.Add(TrustSpec{PeerID: name, Alias: name}); err != nil {
			t.Fatal(err)
		}
	}
	before := s.List()
	alias, tier := " LAPTOP ", "read-write"
	if _, err := s.Add(TrustSpec{PeerID: "third", Alias: alias}); err == nil {
		t.Fatal("duplicate add succeeded")
	}
	if _, err := s.Patch("Desktop", TrustPatch{Alias: &alias, Tier: &tier}, nil); err == nil {
		t.Fatal("duplicate patch succeeded")
	}
	if _, err := s.SetAlias("Desktop", alias); err == nil {
		t.Fatal("duplicate rename succeeded")
	}
	if !reflect.DeepEqual(before, s.List()) {
		t.Fatal("collision changed trust")
	}
}

func TestPairingAliasCollisionOnBothSides(t *testing.T) {
	base := t.TempDir()
	a := newPairingDevice(t, base, "a", "Laptop")
	b := newPairingDevice(t, base, "b", "Laptop")
	for _, dev := range []*pairingDevice{a, b} {
		if _, err := dev.store.Add(TrustSpec{PeerID: newPeerID(t), Alias: "laptop"}); err != nil {
			t.Fatal(err)
		}
	}
	connect(t, b, a)
	inv, err := a.client.PairInvite(0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.client.PairRedeem(inv.Invitation); err != nil {
		t.Fatal(err)
	}
	for dev, id := range map[*pairingDevice]string{a: b.node, b: a.node} {
		if e, ok := dev.store.Get(id); !ok || e.Alias != "" || e.Tier != TierRead || len(dev.store.List()) != 2 {
			t.Fatalf("pairing: %+v, found %v", e, ok)
		}
	}
}
