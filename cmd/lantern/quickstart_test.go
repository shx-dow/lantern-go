package main

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/shx-dow/lantern-go/pkg/lanternclient"
)

func TestLandingQuickstart(t *testing.T) {
	page, err := os.ReadFile("../../web/src/Quickstart.jsx")
	if err != nil {
		t.Fatal(err)
	}
	_, steps, ok := strings.Cut(string(page), "function Quickstart()")
	if !ok {
		t.Fatal("missing landing quickstart")
	}
	steps, _, _ = strings.Cut(steps, "</section>")
	for _, step := range []string{
		"<code>notes.md</code>", "<Command>lantern setup</Command>",
		"<code>laptop</code>", "<code>~/Share</code>",
		"<Command>lantern setup</Command>",
		"Change shared folders", "lantern devices",
		"<Command>lantern pair</Command>",
		"<Command>lantern pair -</Command>",
		"<Command>lantern read laptop:notes.md --head 3</Command>",
		"<Command>lantern get laptop:notes.md</Command>",
	} {
		_, steps, ok = strings.Cut(steps, step)
		if !ok {
			t.Fatalf("missing or out-of-order quickstart step %q", step)
		}
	}

	for _, name := range []string{"laptop", "desktop"} {
		t.Run(name, func(t *testing.T) {
			f := newGuidedFixture(t)
			input := "desktop\n\n\n"
			roots := []string{}
			if name == "laptop" {
				input = "laptop\n~/Share\ny\n\n"
				roots = []string{filepath.Join(f.home, "Share")}
				if err := os.Mkdir(roots[0], 0700); err != nil {
					t.Fatal(err)
				}
			}
			f.probeFn = func(context.Context, string, string) (lanternclient.Status, error) {
				if !f.installed {
					return lanternclient.Status{}, syscall.ECONNREFUSED
				}
				return f.status(name, roots), nil
			}
			out := f.runOK(input)
			cfg := loadSetupConfig(t, f.configPath)
			if cfg.DeviceName != name || !slices.Equal(cfg.SharedDirs, roots) {
				t.Fatalf("unexpected configuration: %+v", cfg)
			}
			if name == "laptop" {
				requireContains(t, out, "Share these folders?", roots[0], "Run lantern pair")
			} else {
				requireContains(t, out, "Active shared folders: none", "Here, run lantern pair -")
			}
		})
	}
}
