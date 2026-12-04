// Package lanterntest starts real Lantern devices for integration tests.
// The devices listen on all interfaces but disable public bootstrapping and
// mDNS. Tests connect them using known addresses or a local advertisement.
package lanterntest

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/shx-dow/lantern-go/internal/p2p"
	"github.com/shx-dow/lantern-go/pkg/lantern"
)

// DialTimeout bounds a test's whole life. It is generous enough that a loaded
// runner does not fail a healthy dial, and short enough that a test which does
// hang is reported rather than waited out.
//
// It is also handed to the swarm as the per-dial limit, because go-libp2p
// enforces its own — 5 seconds for a private address — and a longer caller
// context does not raise it. Without this, the context above would expire at
// 30 seconds while the dial underneath had already given up at 5.
const DialTimeout = 30 * time.Second

// Device is one Lantern node, brought up for a test.
type Device struct {
	// Lantern is the node itself. Send and receive take this directly, which is
	// what makes the CLI's own commands testable in process.
	Lantern *lantern.Lantern
	// Node is the same node's p2p layer, for a test that needs to change what
	// this device serves.
	Node *p2p.Node
	// ID is this device's peer ID: what the other device addresses.
	ID string
	// Addrs are the addresses this device listens on.
	Addrs []string
	// DataDir holds the identity key and whatever else this device persists.
	DataDir string
}

// Pair is two devices that already know how to reach each other.
type Pair struct {
	// Sender serves content; Receiver asks for it.
	Sender, Receiver *Device
}

// New brings up one device serving roots.
//
// It registers the list and filesystem handlers and grants read access to those
// roots for any peer, which is the shape a trusted device presents. Pairing
// tiers are a daemon concern and are deliberately not modelled here: a test
// that needs them should build on Pair and layer its own trust store on top,
// the way internal/daemon does.
func New(t *testing.T, roots ...string) *Device {
	t.Helper()

	dataDir := t.TempDir()
	ln, err := lantern.New(lantern.Config{
		Port: 0,
		// LAN-only. The default joins the public libp2p DHT, which for a test
		// means every device here competes with every other node on the planet
		// for the same routing table — slow, and the reason a transfer test
		// could fail under load and pass when run alone.
		Bootstrap: []string{"none"},
		// No LAN announcement either. Two devices in a test reach each other by
		// known address or by a bridged share code, so mDNS buys nothing here
		// and costs every other device on the network a packet.
		NoMDNS:  true,
		DataDir: dataDir,
		// The swarm's own per-dial limit, so a dial this fixture allows for
		// DialTimeout is not cut short at 5 seconds underneath.
		DialTimeout: DialTimeout,
	})
	if err != nil {
		t.Fatalf("bringing up a lantern device: %v", err)
	}
	// Registered here rather than left to NewPair: a direct caller of New gets
	// no cleanup otherwise, and a pair whose second device fails to start would
	// leave the first running until the test process exited.
	t.Cleanup(func() { _ = ln.Close() })

	node := ln.Node()
	if node == nil || node.Host == nil {
		t.Fatal("the device did not expose a host")
	}

	node.SetReadAccess(func(string) []string { return roots })
	node.RegisterListHandler()
	node.RegisterFSHandler()

	d := &Device{
		Lantern: ln,
		Node:    node,
		ID:      node.Host.ID().String(),
		DataDir: dataDir,
	}
	for _, a := range node.Host.Addrs() {
		d.Addrs = append(d.Addrs, a.String())
	}
	return d
}

// NewPair brings up two devices and teaches each the other's addresses, so
// either can dial the other with no discovery running.
func NewPair(t *testing.T, senderRoots ...string) Pair {
	t.Helper()

	sender := New(t, senderRoots...)
	receiver := New(t)

	// Known addresses are what resolvePeer consults, so a dial works on the
	// first attempt rather than after a discovery round.
	sender.Lantern.WithKnownAddrs(func(peerID string) []string {
		if peerID == receiver.ID {
			return receiver.Addrs
		}
		return nil
	})
	receiver.Lantern.WithKnownAddrs(func(peerID string) []string {
		if peerID == sender.ID {
			return sender.Addrs
		}
		return nil
	})

	return Pair{Sender: sender, Receiver: receiver}
}

// Ctx is a context bounded by DialTimeout, for calls that should finish on
// their own.
//
// A test that hangs instead of failing is the worst outcome available: it says
// nothing, and it holds the package's timeout before anyone learns what broke.
func Ctx(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), DialTimeout)
	t.Cleanup(cancel)
	return ctx
}

// BridgeDiscovery copies a local advertisement between the devices' separate
// data directories so a test can resolve the code without the DHT.
func (p Pair) BridgeDiscovery(t *testing.T, code string) {
	t.Helper()

	name := "lantern-" + code + ".peer"
	data, err := os.ReadFile(filepath.Join(p.Sender.DataDir, name))
	if err != nil {
		t.Fatalf("the sender advertised no local file for code %s: %v", code, err)
	}
	if err := os.WriteFile(filepath.Join(p.Receiver.DataDir, name), data, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(filepath.Join(p.Receiver.DataDir, name)) })
}
