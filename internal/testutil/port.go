package testutil

import (
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"testing"
)

// DualStackSupport reports which IPv6 loopback transports this host offers.
type DualStackSupport struct {
	IPv6TCP bool
	IPv6UDP bool
}

func DetectDualStackSupport() (s DualStackSupport) {
	ln, err := net.Listen("tcp6", "[::1]:0")
	s.IPv6TCP = err == nil
	if s.IPv6TCP {
		_ = ln.Close()
	}
	pc, err := net.ListenPacket("udp6", "[::1]:0")
	s.IPv6UDP = err == nil
	if s.IPv6UDP {
		_ = pc.Close()
	}
	return s
}

// FreeLoopbackPort returns a port free for TCP and UDP on IPv4 loopback and,
// when available, on IPv6 loopback too.
func FreeLoopbackPort(t testing.TB, avoid ...int) int {
	t.Helper()
	skip := make(map[int]bool, len(avoid))
	for _, port := range avoid {
		skip[port] = true
	}
	support := DetectDualStackSupport()
	// Windows can allocate consecutive TCP ports inside a UDP exclusion
	// range larger than the entire retry budget. Sample the dynamic range
	// independently and hold each successful bind until all probes finish.
	for range 64 {
		port := 49152 + rand.IntN(1<<14)
		if skip[port] {
			continue
		}
		var held []io.Closer
		add := func(c io.Closer, err error) bool {
			if err != nil {
				return false
			}
			held = append(held, c)
			return true
		}
		addr := fmt.Sprintf("127.0.0.1:%d", port)
		ok := add(net.Listen("tcp4", addr)) && add(net.ListenPacket("udp4", addr))
		if ok && support.IPv6TCP {
			ok = add(net.Listen("tcp6", fmt.Sprintf("[::1]:%d", port)))
		}
		if ok && support.IPv6UDP {
			ok = add(net.ListenPacket("udp6", fmt.Sprintf("[::1]:%d", port)))
		}
		for _, c := range held {
			_ = c.Close()
		}
		if ok {
			return port
		}
	}
	t.Fatal("could not find a free loopback port for TCP and UDP on all available address families")
	return 0
}
