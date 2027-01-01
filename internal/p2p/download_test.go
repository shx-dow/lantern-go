package p2p

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/shx-dow/lantern-go/internal/filewire"
	"github.com/shx-dow/lantern-go/internal/protocol"
)

func TestDownloadFS(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "payload")
	data := bytes.Repeat([]byte("0123456789"), 1000000)
	writeFile(t, path, string(data))
	node, pi := fsPair(t, root)
	var got bytes.Buffer
	consume := func(n int64, d string, r io.Reader) error { return filewire.Receive(&got, r, n, d) }
	if err := node.DownloadFS(fsCtx(t), pi, path, consume); err != nil || !bytes.Equal(got.Bytes(), data) {
		t.Fatalf("received %d: %v", got.Len(), err)
	}
	outside := filepath.Join(t.TempDir(), "private")
	writeFile(t, outside, "secret")
	if err := node.DownloadFS(fsCtx(t), pi, outside, consume); err == nil || errors.Is(err, ErrDownloadUnsupported) {
		t.Fatalf("root confinement: %v", err)
	}
}

func TestDownloadLegacyPeer(t *testing.T) {
	provider, client := fsHost(t), fsHost(t)
	provider.Host.SetStreamHandler(FSProtocolID, func(s network.Stream) {
		defer s.Close()
		var req FSRequest
		if protocol.ReadMetadata(s, &req) == nil {
			_ = protocol.WriteMetadata(s, fail("unknown op \"download-v1\""))
		}
	})
	pi := peer.AddrInfo{ID: provider.Host.ID(), Addrs: provider.Host.Addrs()}
	if err := client.DownloadFS(fsCtx(t), pi, "file", nil); !errors.Is(err, ErrDownloadUnsupported) {
		t.Fatalf("fallback: %v", err)
	}
}

func TestSnappyUpload(t *testing.T) {
	root := t.TempDir()
	client, pi := fsPairWith(t, root, writePolicy(root, 0))
	data := bytes.Repeat([]byte("an ordinary log line\n"), 50000)
	for _, mode := range []string{"off", "auto"} {
		t.Setenv("LANTERN_COMPRESSION", mode)
		dst := filepath.Join(root, mode)
		if _, _, err := client.WriteFS(fsCtx(t), pi, dst, data, false); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(dst)
		if err != nil || !bytes.Equal(got, data) {
			t.Fatal(err, len(got))
		}
	}
}
