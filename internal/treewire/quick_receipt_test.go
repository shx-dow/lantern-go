package treewire

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestQuickReceipt(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"c", "a", "b"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	p, err := Build(t.Context(), root, 1000)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	collect := func(fi os.FileInfo) { names = append(names, fi.Name()) }
	if got := p.QuickDigest(root, 0, collect); got == "" || got != p.QuickDigest(root, 0, nil) || !slices.Equal(names, []string{"a", "b", "c"}) {
		t.Fatalf("digest %q, receipt %v", got, names)
	}
	if err := os.WriteFile(filepath.Join(dir, "b"), []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	names = nil
	if got := p.QuickDigest(root, 0, collect); got != "" || len(names) != 0 {
		t.Fatalf("partial receipt %v, digest %q", names, got)
	}
}
