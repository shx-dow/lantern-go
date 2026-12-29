package main

import (
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestLandingQuickstart(t *testing.T) {
	page, err := os.ReadFile("../../web/main.jsx")
	if err != nil {
		t.Fatal(err)
	}
	const laptop = `lantern setup --device-name laptop --shared-dirs "$HOME/Share"`
	_, steps, ok := strings.Cut(string(page), "function Quickstart()")
	if !ok {
		t.Fatal("missing landing quickstart")
	}
	steps, _, _ = strings.Cut(steps, "</section>")
	for _, step := range []string{
		"<Command>" + laptop + "</Command>",
		"$HOME/Share/notes.md",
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

	// Use the CLI's config-only mode to check the advertised flags, the laptop
	// device name used by the later get command, and directory creation without
	// registering a service on the test host.
	home := t.TempDir()
	path := filepath.Join(home, "lanternd.json")
	args := strings.Fields(laptop)[2:]
	for i, arg := range args {
		args[i] = filepath.FromSlash(strings.ReplaceAll(strings.Trim(arg, `"`), "$HOME", home))
	}
	args = append(args, "--config-only", "--config", path)
	if err := runSetupContext(t.Context(), args, strings.NewReader(""), io.Discard); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(home, "Share")
	cfg := loadSetupConfig(t, path)
	if got := cfg.SharedDirs; !slices.Equal(got, []string{root}) {
		t.Fatalf("shared directories = %v, want [%s]", got, root)
	}
	if cfg.DeviceName != "laptop" {
		t.Fatalf("device name = %q, want laptop", cfg.DeviceName)
	}
	if err := os.WriteFile(filepath.Join(root, "notes.md"), []byte("hello"), 0600); err != nil {
		t.Fatal(err)
	}
}
