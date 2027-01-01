package download

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/shx-dow/lantern-go/internal/filewire"
	"github.com/shx-dow/lantern-go/pkg/lanternclient"
)

func TestBinaryDownload(t *testing.T) {
	data := bytes.Repeat([]byte{42}, filewire.Block+1)
	for _, mode := range []string{"valid", "truncated", "wrong digest", "bad size", "corrupt"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			var wire bytes.Buffer
			if err := filewire.Send(&wire, bytes.NewReader(data), int64(len(data))); err != nil {
				t.Fatal(err)
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Accept") != filewire.MediaType {
					t.Error("no binary negotiation")
				}
				w.Header().Set("Content-Type", filewire.MediaType)
				w.Header().Set("Content-Length", strconv.Itoa(wire.Len()))
				w.Header().Set("Lantern-Size", strconv.Itoa(len(data)))
				w.Header().Set("Lantern-SHA256", fmt.Sprintf("%x", sha256.Sum256(data)))
				switch mode {
				case "truncated":
					wire.Truncate(wire.Len() - 1)
				case "wrong digest":
					w.Header().Set("Lantern-SHA256", fmt.Sprintf("%x", sha256.Sum256(nil)))
				case "bad size":
					w.Header().Set("Lantern-Size", "-1")
				case "corrupt":
					wire.Bytes()[32] ^= 1
				}
				_, _ = w.Write(wire.Bytes())
			}))
			defer server.Close()
			dest := filepath.Join(dir, "out")
			_, err := File(t.Context(), lanternclient.New(server.URL, ""), "peer", "src", dest)
			if mode == "valid" {
				got, e := os.ReadFile(dest)
				if err != nil || e != nil || !bytes.Equal(got, data) {
					t.Fatalf("download: %v read: %v", err, e)
				}
			} else if files, e := os.ReadDir(dir); err == nil || e != nil || len(files) != 0 {
				t.Fatalf("result %v, residuals %v", err, files)
			}
		})
	}
}
