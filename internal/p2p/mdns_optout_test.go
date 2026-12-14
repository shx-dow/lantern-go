package p2p

import (
	"errors"
	"testing"

	"github.com/libp2p/go-libp2p/p2p/discovery/mdns"
)

// WithoutMDNS must actually skip the announcement.
//
// The assertion is on whether the announcement starter was called, not on
// whether an announcement could be observed. Those are different questions: a
// runner where mDNS fails to start announces nothing either way, so a test
// watching the network passes there only by skipping, and a test watching a
// field the starter sets fails there for a reason that has nothing to do with
// the option. Neither is a test of WithoutMDNS.
//
// Nothing in this package runs in parallel, so replacing a package-level
// function for the duration of a test is safe here. If that ever changes, this
// is the test that breaks.
func TestWithoutMDNSStopsTheAnnouncement(t *testing.T) {
	calls := countMDNSStarts(t)

	newMDNSTestNode(t, WithoutMDNS(), ListenOnLoopback())
	if calls() != 0 {
		t.Errorf("the announcement starter ran %d times for a node that opted out", calls())
	}
}

// The default is unchanged: production announces exactly as it did before the
// option existed, and a test that only checked the opt-out would not notice if
// that had been broken.
func TestANodeAnnouncesByDefault(t *testing.T) {
	calls := countMDNSStarts(t)

	newMDNSTestNode(t, ListenOnLoopback())
	if calls() != 1 {
		t.Errorf("the announcement starter ran %d times for a default node, want 1", calls())
	}
}

// The option is about one node, not the process. If it applied globally, a
// suite would silently lose the discovery it depends on.
func TestWithoutMDNSAppliesToOneNodeOnly(t *testing.T) {
	calls := countMDNSStarts(t)

	newMDNSTestNode(t, WithoutMDNS(), ListenOnLoopback())
	newMDNSTestNode(t, ListenOnLoopback())
	if calls() != 1 {
		t.Errorf("the announcement starter ran %d times for one opting out and one not, want 1", calls())
	}
}

func newMDNSTestNode(t *testing.T, opts ...NodeOption) {
	t.Helper()
	n, err := NewNode(0, []string{"none"}, nil, t.TempDir(), opts...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := n.Close(); err != nil {
			t.Error(err)
		}
	})
}

// countMDNSStarts replaces the announcement starter for the duration of the
// test and returns a counter of how many nodes it was asked to announce.
func countMDNSStarts(t *testing.T) func() int {
	t.Helper()
	service := &fakeMDNS{}
	stubMDNS(t, service)
	return func() int { return service.starts }
}

type fakeMDNS struct {
	starts, closes     int
	startErr, closeErr error
}

func (s *fakeMDNS) Start() error { s.starts++; return s.startErr }
func (s *fakeMDNS) Close() error { s.closes++; return s.closeErr }

func stubMDNS(t *testing.T, service mdns.Service) {
	t.Helper()
	real := newMDNSService
	newMDNSService = func(*Node) mdns.Service { return service }
	t.Cleanup(func() { newMDNSService = real })
}

func TestMDNSLifecycle(t *testing.T) {
	for _, startErr := range []error{nil, errors.New("startup failed")} {
		service := &fakeMDNS{startErr: startErr, closeErr: errors.New("shutdown failed")}
		stubMDNS(t, service)
		n, err := NewNode(0, []string{"none"}, nil, t.TempDir(), ListenOnLoopback())
		if err != nil {
			t.Fatal(err)
		}
		if service.starts != 1 || (service.closes == 1) != (startErr != nil) {
			t.Errorf("after startup with error %v: %+v", startErr, service)
		}
		for range 2 {
			err := n.Close()
			if startErr == nil && !errors.Is(err, service.closeErr) || startErr != nil && err != nil {
				t.Errorf("Close after startup with error %v returned %v", startErr, err)
			}
		}
		if service.closes != 1 {
			t.Errorf("service closed %d times", service.closes)
		}
	}
}
