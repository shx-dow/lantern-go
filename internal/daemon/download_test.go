package daemon

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/shx-dow/lantern-go/pkg/lanternclient"
)

func TestNegotiatedDownload(t *testing.T) {
	root := t.TempDir()
	p := tierPair(t, root, nil, false)
	defer p.cleanup()
	h := &Handler{daemon: New(p.client)}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/peers/{id}/read", h.getRemoteRead)
	srv := httptest.NewServer(mux)
	defer srv.Close()
	c := lanternclient.New(srv.URL, "")
	path := filepath.Join(root, "download.bin")
	for _, data := range [][]byte{nil, []byte("hello"), bytes.Repeat([]byte{0xff}, (8<<20)+1)} {
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		var got bytes.Buffer
		n, legacy, err := c.StartDownload(pushCtx(t), p.server, path, &got)
		if err != nil || legacy != nil || n != int64(len(data)) || !bytes.Equal(got.Bytes(), data) {
			t.Fatalf("size %d legacy %t: %v", n, legacy != nil, err)
		}
		chunk, err := c.ReadContext(pushCtx(t), p.server, path, 0, 4)
		if err != nil || !bytes.Equal(chunk.Data, data[:min(4, len(data))]) {
			t.Fatalf("JSON read: %v", err)
		}
	}
	p.setTier(t, TierNone)
	if _, _, err := c.StartDownload(pushCtx(t), p.server, path, &bytes.Buffer{}); err == nil {
		t.Fatal("read despite revoked access")
	}
}
