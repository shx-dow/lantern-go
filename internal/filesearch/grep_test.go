package filesearch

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

func TestGrepPaired(t *testing.T) {
	root := t.TempDir()
	sub := filepath.Join(root, "sub")
	if err := os.Mkdir(sub, 0700); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string]string{
		"app.log":    "zero\r\nTODO.* TODO.*\r\ntodo.* here\nTODOxyz\nTODO.*",
		"binary.log": "TODO.*\x00",
		"long.txt":   "TODO.*" + strings.Repeat("x", maxMatchBytes) + "\nTODO.*",
		"other.txt":  "TODO.*",
		"big.txt":    "TODO.*\n" + strings.Repeat("x", maxPerFile-11) + "TODO.*\n",
	} {
		if err := os.WriteFile(filepath.Join(sub, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	p := lanterntest.NewPair(t, root)
	mux := http.NewServeMux()
	daemon.NewHandler(daemon.New(p.Receiver.Lantern), p.Receiver.ID, nil, true, 0, "").Routes(mux)
	srv := httptest.NewServer(mux)
	defer srv.Close()
	c := lanternclient.New(srv.URL, "")
	o := GrepOptions{Device: p.Sender.ID, Query: "TODO.*", Glob: "*.log", Limit: 50}
	got, err := Grep(t.Context(), c, o)
	if err != nil || got.Truncated || got.BinarySkipped != 1 || len(got.Matches) != 2 || got.Matches[0] != (Match{filepath.Join(sub, "app.log"), 2, "TODO.* TODO.*"}) || got.Matches[1].Line != 5 {
		t.Fatalf("%+v %v", got, err)
	}
	o.Dir = sub
	o.IgnoreCase = true
	o.Limit = 2
	got, err = Grep(t.Context(), c, o)
	if err != nil || !got.Truncated || len(got.Matches) != 2 || got.Matches[1].Line != 3 {
		t.Fatalf("%+v %v", got, err)
	}
	o.Glob = "big.txt"
	got, err = Grep(t.Context(), c, o)
	if err != nil || !got.Truncated || len(got.Matches) != 1 || got.Matches[0].Line != 1 {
		t.Fatalf("%+v %v", got, err)
	}
	o.Glob = "long.txt"
	got, err = Grep(t.Context(), c, o)
	if err != nil || !got.Truncated || len(got.Matches) != 1 || got.Matches[0].Line != 2 {
		t.Fatalf("oversized line: %d matches, truncated %v, err %v", len(got.Matches), got.Truncated, err)
	}
	p.Sender.Node.SetReadAccess(func(string) []string { return nil })
	if _, err := Grep(t.Context(), c, o); err == nil {
		t.Fatal("search after revocation succeeded")
	}
}

func TestGrepRejectsInvalidInput(t *testing.T) {
	c := listingClient(t, func(string) []entry { t.Error("unexpected listing"); return nil })
	for _, q := range []string{"", "a\nb", "a\x00b", strings.Repeat("a", 1025)} {
		if _, err := Grep(t.Context(), c, GrepOptions{Device: "desktop", Glob: "*", Query: q, Limit: 1}); err == nil {
			t.Fatal("accepted invalid query")
		}
	}
}
