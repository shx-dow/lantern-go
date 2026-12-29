package lineread

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/shx-dow/lantern-go/internal/daemon"
	"github.com/shx-dow/lantern-go/internal/lanterntest"
	"github.com/shx-dow/lantern-go/pkg/lanternclient"
)

func TestPairedLineReads(t *testing.T) {
	root := t.TempDir()
	p := lanterntest.NewPair(t, root)
	mux := http.NewServeMux()
	daemon.NewHandler(daemon.New(p.Receiver.Lantern), p.Receiver.ID, nil, true, 0, "").Routes(mux)
	srv := httptest.NewServer(mux)
	defer srv.Close()
	c := lanternclient.New(srv.URL, "")
	long := strings.Repeat("x", block-1) + "é\n"
	for _, tc := range []struct {
		mode, value, data, want string
		offset                  int
	}{
		{"head", "1", "one\r\ntwo", "one\r\n", 0},
		{"lines", "2-3", "a\n\nb\nc", "\nb\n", 2},
		{"lines", "4-5", "a\nb", "", 3},
		{"tail", "1", "a\nb\n", "b\n", 2},
		{"tail", "2", "a\nb\nc", "b\nc", 2},
		{"tail", "8", "a\nb\n", "a\nb\n", 0},
		{"tail", "1", "", "", 0},
		{"head", "1", "", "", 0},
		{"head", "1", long + "b", long, 0},
		{"tail", "1", "a\n" + long, long, 2},
		{"tail", "1", strings.Repeat("x", maxScan+1) + "\nb", "b", maxScan + 2},
	} {
		t.Run(tc.mode+tc.value, func(t *testing.T) {
			if err := os.WriteFile(filepath.Join(root, "log"), []byte(tc.data), 0600); err != nil {
				t.Fatal(err)
			}
			sel, err := Parse(tc.mode, tc.value)
			if err != nil {
				t.Fatal(err)
			}
			r, err := Read(lanterntest.Ctx(t), c, p.Sender.ID, "log", sel)
			if err != nil {
				t.Fatal(err)
			}
			if r.Content != tc.want || r.Length != len(tc.want) || r.Offset != int64(tc.offset) || r.Total != int64(len(tc.data)) || r.EOF != (tc.offset+len(tc.want) == len(tc.data)) {
				t.Fatalf("offset %d length %d total %d eof %v", r.Offset, r.Length, r.Total, r.EOF)
			}
		})
	}
	p.Sender.Node.SetReadAccess(func(string) []string { return nil })
	for _, mode := range []string{"head", "tail"} {
		sel, _ := Parse(mode, "1")
		if _, err := Read(lanterntest.Ctx(t), c, p.Sender.ID, "log", sel); err == nil {
			t.Fatal("read after revocation")
		}
	}
}
