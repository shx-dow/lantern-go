package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func cli(args ...string) (int, string) {
	var out, errOut bytes.Buffer
	return run(args, &out, &errOut), errOut.String()
}

func expect(t *testing.T, want int, args ...string) string {
	t.Helper()
	code, stderr := cli(args...)
	if code != want {
		t.Fatalf("run(%q) = %d, want %d: %s", args, code, want, stderr)
	}
	return stderr
}

func argsFor(cmd, role string, long bool, dir string) []string {
	if long {
		return []string{cmd, "-role", role, "-long", dir}
	}
	return []string{cmd, "-role", role, dir}
}

func mustCreate(t *testing.T, role string, long bool, dir string) {
	expect(t, 0, argsFor("create", role, long, dir)...)
}

func TestRoundTripRolesAndLongProbe(t *testing.T) {
	cases := []struct {
		role, other string
		long        bool
	}{
		{"a", "b", false}, {"a", "b", true}, {"b", "a", false}, {"b", "a", true},
	}
	for _, tc := range cases {
		dir := filepath.Join(t.TempDir(), "fixture")
		mustCreate(t, tc.role, tc.long, dir)
		expect(t, 0, argsFor("verify", tc.role, tc.long, dir)...)
		expect(t, 1, argsFor("verify", tc.other, tc.long, dir)...)
		expect(t, 1, argsFor("verify", tc.role, !tc.long, dir)...)
		if tc.long {
			if len(longRel()) <= 260 {
				t.Fatalf("long probe relative path length = %d, want > 260", len(longRel()))
			}
			if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(longRel()))); err != nil {
				t.Fatalf("long probe missing: %v", err)
			}
		}
	}
}

func TestFixtureContents(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "fixture")
	mustCreate(t, "a", false, dir)
	checks := map[string]string{
		"folder with spaces/hello world.txt": "spaces in directory and file, role=a\n",
		"入れ子/日本語のメモ.txt":                     "日本語のフィクスチャ role=a\n",
		"nested/deeper/leaf.txt":             "nested role=a\n",
	}
	for rel, want := range checks {
		got, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
		if err != nil || string(got) != want {
			t.Errorf("%s = %q, %v; want %q", rel, got, err, want)
		}
	}
	blob, err := os.ReadFile(filepath.Join(dir, "binary", "all-bytes.bin"))
	if err != nil || len(blob) != 1024 {
		t.Fatalf("binary fixture = %d bytes, %v; want 1024", len(blob), err)
	}
	for i, b := range blob {
		if want := byte(i + int('a')*31); b != want {
			t.Fatalf("binary fixture byte %d = %d, want %d", i, b, want)
		}
	}
}

func TestVerifyDetectsChanges(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(dir string) error
	}{
		{"modified", func(d string) error { return os.WriteFile(filepath.Join(d, "role-a.txt"), []byte("changed"), 0o644) }},
		{"missing", func(d string) error { return os.Remove(filepath.Join(d, "nested", "deeper", "leaf.txt")) }},
		{"extra file", func(d string) error { return os.WriteFile(filepath.Join(d, "extra.txt"), []byte("x"), 0o644) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "fixture")
			mustCreate(t, "a", false, dir)
			if err := tc.mutate(dir); err != nil {
				t.Fatal(err)
			}
			expect(t, 1, argsFor("verify", "a", false, dir)...)
		})
	}
}

func TestCreateRefusesExistingTarget(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "existing")
	file := filepath.Join(t.TempDir(), "user.txt")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(dir, "keep.txt")
	for p, data := range map[string]string{sentinel: "user data", file: "precious"} {
		if err := os.WriteFile(p, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, target := range []string{dir, file} {
		expect(t, 1, argsFor("create", "a", false, target)...)
	}
	if got, err := os.ReadFile(sentinel); err != nil || string(got) != "user data" {
		t.Fatalf("sentinel changed: %q, %v", got, err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 || entries[0].Name() != "keep.txt" {
		t.Fatalf("existing directory modified: %v, %v", entries, err)
	}
	if got, err := os.ReadFile(file); err != nil || string(got) != "precious" {
		t.Fatalf("existing file changed: %q, %v", got, err)
	}
}

func TestCLIUsage(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "never")
	cases := [][]string{nil, {"bogus"}, {"create", "-role", "a"}, {"create", "-role", "c", dir}, {"verify", "-role", "a", dir, "extra"}, {"create", "-role", "a", "-nope", dir}}
	for _, args := range cases {
		if stderr := expect(t, 2, args...); stderr == "" {
			t.Errorf("run(%q) returned no diagnostic", args)
		}
	}
	if _, err := os.Lstat(dir); !os.IsNotExist(err) {
		t.Fatalf("usage failure touched target: %v", err)
	}
}
