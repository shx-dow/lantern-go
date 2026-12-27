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
