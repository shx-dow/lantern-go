package p2p

import (
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/network"
	ma "github.com/multiformats/go-multiaddr"
	manet "github.com/multiformats/go-multiaddr/net"
)

// The swarm caches expanded addresses for a minute. Only mDNS needs a
// fresh expansion immediately after a network change.
type mdnsHost struct{ host.Host }
type mdnsNetwork struct{ network.Network }

func (h mdnsHost) Network() network.Network { return mdnsNetwork{h.Host.Network()} }
func (n mdnsNetwork) InterfaceListenAddresses() ([]ma.Multiaddr, error) {
	return manet.ResolveUnspecifiedAddresses(n.ListenAddresses(), nil)
}

type mdnsRefresh struct {
	addresses []string
	next      time.Time
}

func (n *Node) startMDNS() {
	var state mdnsRefresh
	check := func() {
		addrs, err := (mdnsHost{n.Host}).Network().InterfaceListenAddresses()
		if err != nil && n.mdnsService != nil {
			return
		}
		keys := make([]string, len(addrs))
		for i, a := range addrs {
			keys[i] = a.String()
		}
		slices.Sort(keys)
		state.update(n, time.Now(), keys)
	}
	check()
	n.mdnsDone = make(chan struct{})
	go func() {
		defer close(n.mdnsDone)
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-n.ctx.Done():
				return
			case <-ticker.C:
				check()
			}
		}
	}()
}

// A registration snapshots the listener addresses. Browsers also suppress
// duplicate sightings beyond SeenAddressTTL. Renew both before expiry.
func (s *mdnsRefresh) update(n *Node, now time.Time, addresses []string) {
	if now.Before(s.next) && slices.Equal(s.addresses, addresses) {
		return
	}
	s.addresses = addresses
	if n.mdnsService != nil {
		if err := n.mdnsService.Close(); err != nil {
			fmt.Printf("mDNS warning: %v\n", err)
		}
		n.mdnsService = nil
	}
	service := newMDNSService(n)
	if err := service.Start(); err != nil {
		fmt.Printf("mDNS warning: %v\n", errors.Join(err, service.Close()))
		s.next = now.Add(30 * time.Second)
		return
	}
	n.mdnsService = service
	s.next = now.Add(SeenAddressTTL / 2)
}
