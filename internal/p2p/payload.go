package p2p

import (
	"context"
	"errors"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/protocol"
)

var errLimitedPayload = errors.New("file transfers are disabled on limited connections")

// Check the selected connection even when the caller permits limited streams.
// Reset only this stream so coordination can continue on the same connection.
func rejectLimitedPayload(s network.Stream) bool {
	if !s.Conn().Stat().Limited {
		return false
	}
	_ = s.Reset()
	return true
}

func (n *Node) openPayloadStream(ctx context.Context, id peer.ID, proto protocol.ID) (network.Stream, error) {
	s, err := n.Host.NewStream(ctx, id, proto)
	if err != nil {
		return nil, err
	}
	if rejectLimitedPayload(s) {
		return nil, errLimitedPayload
	}
	return s, nil
}

// openPeerPayload uses an existing direct connection when possible. A
// connection can disappear between the check and stream creation, so retry
// setup with the caller's current addresses before sending any request.
func (n *Node) openPeerPayload(ctx context.Context, pi peer.AddrInfo, proto protocol.ID) (network.Stream, error) {
	if n.Host.Network().Connectedness(pi.ID) == network.Connected {
		s, err := n.openPayloadStream(network.WithNoDial(ctx, "reuse connected peer"), pi.ID, proto)
		if err == nil || ctx.Err() != nil || n.Host.Network().Connectedness(pi.ID) == network.Connected {
			return s, err
		}
	}
	if err := n.Host.Connect(ctx, pi); err != nil {
		return nil, err
	}
	return n.openPayloadStream(ctx, pi.ID, proto)
}
