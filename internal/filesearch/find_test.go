package filesearch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shx-dow/lantern-go/internal/daemon"
	"github.com/shx-dow/lantern-go/internal/lanterntest"
	"github.com/shx-dow/lantern-go/pkg/lanternclient"
)

func TestFindPairedDevices(t *testing.T) {
	root := filepath.Join(t.TempDir(), "projects")
	sub := filepath.Join(root, "nested")
	if err := os.MkdirAll(sub, 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(sub, "notes.pdf")
	if err := os.WriteFile(file, []byte("data"), 0600); err != nil {
		t.Fatal(err)
	}
	p := lanterntest.NewPair(t, root)
	mux := http.NewServeMux()
	daemon.NewHandler(daemon.New(p.Receiver.Lantern), p.Receiver.ID, nil, true, 0, "").Routes(mux)
	srv := httptest.NewServer(mux)
	defer srv.Close()
	c := lanternclient.New(srv.URL, "")
	o := Options{Device: p.Sender.ID, Pattern: "*.pdf", Limit: DefaultLimit}
	for _, dir := range []string{"", "projects", root, "./"} {
		o.Dir = dir
		got, err := Find(lanterntest.Ctx(t), c, o)
		if err != nil || got.Truncated || len(got.Files) != 1 || got.Files[0].Path != file || got.Files[0].Size != 4 {
			t.Errorf("dir %q: %+v, %v", dir, got, err)
		}
	}
	o.Dir = t.TempDir()
	if _, err := Find(lanterntest.Ctx(t), c, o); err == nil {
		t.Fatal("outside share accepted")
	}
	var calls atomic.Int32
	p.Sender.Node.SetReadAccess(func(string) []string {
		if calls.Add(1) == 1 {
			return []string{root}
		}
		return nil
	})
	o.Dir = ""
	if got, err := Find(lanterntest.Ctx(t), c, o); err == nil || len(got.Files) != 0 || calls.Load() < 2 {
		t.Fatalf("revoked access: %+v, %v, calls %d", got, err, calls.Load())
	}
}

type entry = lanternclient.FileEntry

func listingClient(t *testing.T, list func(string) []entry) *lanternclient.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/v1/peers/desktop/files" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
		}
		if err := json.NewEncoder(w).Encode(map[string]any{"files": list(r.URL.Query().Get("dir"))}); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(srv.Close)
	return lanternclient.New(srv.URL, "")
}

func TestFindFiltersAndLimit(t *testing.T) {
	const day = "2026-01-01T00:00:00Z"
	c := listingClient(t, func(dir string) []entry {
		switch dir {
		case "":
			return []entry{{Name: "C:\\work", IsDir: true}}
		case "C:\\work":
			return []entry{
				{Name: "a.log", Size: 0, ModTime: day}, {Name: "b.log", Size: 5, ModTime: day},
				{Name: "c.log", Size: 6, ModTime: day}, {Name: "d.LOG", ModTime: day},
				{Name: "e.log", ModTime: "2026-01-02T00:00:00Z"}, {Name: "f.log", ModTime: "2025-12-31T23:59:59Z"},
			}
		default:
			t.Errorf("unexpected directory %q", dir)
			return nil
		}
	})
	low, high := int64(0), int64(5)
	o := Options{Device: "desktop", Pattern: "?.log", MinBytes: &low, MaxBytes: &high, Since: "2026-01-01", Before: "2026-01-02", Limit: 50}
	got, err := Find(t.Context(), c, o)
	if err != nil || got.Truncated || len(got.Files) != 2 || got.Files[0].Path != "C:\\work\\a.log" || got.Files[1].Size != 5 {
		t.Fatalf("%+v %v", got, err)
	}
	o.Limit = 1
	if got, err := Find(t.Context(), c, o); err != nil || !got.Truncated || len(got.Files) != 1 {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestFindFullListingWarnsEvenWithoutMatches(t *testing.T) {
	c := listingClient(t, func(string) []entry {
		rows := make([]entry, listingCap)
		for i := range rows {
			rows[i].Name = fmt.Sprint(i)
		}
		return rows
	})
	got, err := Find(t.Context(), c, Options{Device: "desktop", Dir: "/work", Pattern: "*.pdf", Limit: 50})
	if err != nil || !got.Truncated || len(got.Files) != 0 {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestFindBudgets(t *testing.T) {
	for _, tc := range []struct {
		name        string
		count, want int
	}{
		{"directories", 2, maxListings}, {"entries", 500, 20},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			c := listingClient(t, func(dir string) []entry {
				calls.Add(1)
				rows := make([]entry, tc.count)
				rows[0] = entry{Name: "sub", IsDir: true}
				for i := 1; i < len(rows); i++ {
					rows[i].Name = fmt.Sprint(i)
				}
				return rows
			})
			got, err := Find(t.Context(), c, Options{Device: "desktop", Dir: "/work", Pattern: "*.pdf", Limit: 50})
			if err != nil || !got.Truncated || len(got.Files) != 0 || int(calls.Load()) != tc.want {
				t.Fatalf("%+v %v, calls %d", got, err, calls.Load())
			}
		})
	}
}

func TestFindInvalidOptionsAndDeadline(t *testing.T) {
	c := listingClient(t, func(string) []entry { t.Error("unexpected listing"); return nil })
	for _, edit := range []func(*Options){
		func(o *Options) { o.Dir = "../other" }, func(o *Options) { o.Pattern = "[" }, func(o *Options) { o.Limit = 201 },
		func(o *Options) { o.Before = "2026-02-30" }, func(o *Options) { o.Since = "2026-01-02"; o.Before = "2026-01-01" },
		func(o *Options) { a, b := int64(2), int64(1); o.MinBytes = &a; o.MaxBytes = &b },
	} {
		o := Options{Device: "desktop", Pattern: "*", Limit: 50}
		edit(&o)
		if _, err := Find(t.Context(), c, o); err == nil {
			t.Errorf("accepted %+v", o)
		}
	}
	ctx, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancel()
	if _, err := Find(ctx, c, Options{Device: "desktop", Pattern: "*", Limit: 50}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("deadline: %v", err)
	}
}
