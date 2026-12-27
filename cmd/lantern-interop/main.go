// Command lantern-interop creates and verifies deterministic synthetic trees for Lantern checks.
package main

import (
	"crypto/sha256"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
)

const usageLine = "usage: lantern-interop create|verify -role a|b [-long] DIR"

func fixture(role string, long bool) map[string][]byte {
	files := map[string][]byte{
		"role-" + role + ".txt":              []byte("lantern-interop fixture role=" + role + "\n"),
		"folder with spaces/hello world.txt": []byte("spaces in directory and file, role=" + role + "\n"),
		"入れ子/日本語のメモ.txt":                     []byte("日本語のフィクスチャ role=" + role + "\n"),
		"nested/deeper/leaf.txt":             []byte("nested role=" + role + "\n"),
		"binary/all-bytes.bin":               binaryBlob(role),
	}
	if long {
		files[longRel()] = []byte("long path probe role=" + role + "\n")
	}
	return files
}

func binaryBlob(role string) []byte {
	b := make([]byte, 1024)
	for i := range b {
		b[i] = byte(i + int(role[0])*31)
	}
	return b
}

func longRel() string {
	parts := make([]string, 12, 13)
	for i := range parts {
		parts[i] = fmt.Sprintf("long-path-segment-%02d", i)
	}
	return strings.Join(append(parts, "long path probe.txt"), "/")
}

func create(dir, role string, long bool) (err error) {
	if err = os.Mkdir(dir, 0o755); err != nil {
		return fmt.Errorf("refusing target %q: %w", dir, err)
	}
	defer func() {
		if err != nil {
			_ = os.RemoveAll(dir)
		}
	}()
	for rel, data := range fixture(role, long) {
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err = os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			return err
		}
		if err = os.WriteFile(full, data, 0o644); err != nil {
			return err
		}
	}
	return nil
}

func verify(dir, role string, long bool) error {
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	} else if !info.IsDir() {
		return fmt.Errorf("%s: not a directory", dir)
	}
	files := fixture(role, long)
	dirs := make(map[string]bool)
	for rel := range files {
		for d := path.Dir(rel); d != "."; d = path.Dir(d) {
			dirs[d] = true
		}
	}
	found := 0
	err = filepath.WalkDir(dir, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil || rel == "." {
			return err
		}
		rel = filepath.ToSlash(rel)
		if e.IsDir() {
			if !dirs[rel] {
				return fmt.Errorf("unexpected directory: %s", rel)
			}
			return nil
		}
		want, ok := files[rel]
		if !ok || !e.Type().IsRegular() {
			return fmt.Errorf("unexpected or non-regular file: %s", rel)
		}
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		defer f.Close()
		got, err := io.ReadAll(io.LimitReader(f, int64(len(want))+1))
		if err != nil {
			return err
		}
		if len(got) > len(want) {
			return fmt.Errorf("oversized file: %s", rel)
		}
		if sha256.Sum256(got) != sha256.Sum256(want) {
			return fmt.Errorf("sha256 mismatch: %s", rel)
		}
		found++
		return nil
	})
	if err != nil {
		return err
	}
	if found != len(files) {
		return fmt.Errorf("missing files: found %d of %d", found, len(files))
	}
	return nil
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || (args[0] != "create" && args[0] != "verify") {
		fmt.Fprintln(stderr, usageLine)
		return 2
	}
	cmd := args[0]
	flags := flag.NewFlagSet("lantern-interop "+cmd, flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() { fmt.Fprintln(stderr, usageLine); flags.PrintDefaults() }
	role := flags.String("role", "", "fixture role: a or b")
	long := flags.Bool("long", false, "include the long-path probe")
	if err := flags.Parse(args[1:]); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if (*role != "a" && *role != "b") || flags.NArg() != 1 || flags.Arg(0) == "" {
		fmt.Fprintf(stderr, "lantern-interop: -role a|b and exactly one DIR are required\n%s\n", usageLine)
		return 2
	}
	dir := flags.Arg(0)
	var err error
	if cmd == "create" {
		err = create(dir, *role, *long)
	} else {
		err = verify(dir, *role, *long)
	}
	if err != nil {
		fmt.Fprintf(stderr, "lantern-interop: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "%s role %s fixture: %s\n", cmd, *role, dir)
	return 0
}
func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}
