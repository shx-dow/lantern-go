package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestVerifyRejectsOversizedFixture(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "tree")
	if err := create(dir, "a", false); err != nil {
		t.Fatal(err)
	}
	const name = "role-a.txt"
	data := append(fixture("a", false)[name], 0)
	if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := verify(dir, "a", false); err == nil || !strings.Contains(err.Error(), "oversized file: "+name) {
		t.Fatalf("expected oversized file error, got %v", err)
	}
}
