package daemonapp

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"
)

func TestRelayAssistanceFlag(t *testing.T) {
	for _, tc := range []struct{ relay, want string }{
		{"", "requires at least one --relay"},
		{"bad", "invalid relay"},
		{"/ip4/127.0.0.1/tcp/1234/p2p/QmQCU2EcMqAqQPR2i9bChDtGNJchTbq5TbXJJ16u19uLTa", "loopback-only"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			dir := t.TempDir()
			err := RunWithLocalPeers(ctx, []string{"--config", dir + "/config.json", "--data-dir", dir, "--addr", "127.0.0.1:0", "--relay-assist", "--relay", tc.relay}, io.Discard)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want %q, got %v", tc.want, err)
			}
		})
	}
}
