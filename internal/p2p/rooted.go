package p2p

// Read-side filesystem access through os.Root.
//
// A path a peer asks for is first resolved and proved to sit inside a shared
// root. Opening it afterwards by that absolute path leaves a window: a
// component can be swapped for a symlink between the check and the open, and
// the kernel then follows it wherever it points. os.Root closes the window,
// because the kernel resolves every component beneath the root itself and
// refuses a symlink that leaves it.
//
// The guarantee has a price: os.Root refuses an absolute symlink even when it
// points back inside the tree, which the resolved-path open accepted. A shared
// tree that relies on those has to use relative links instead.

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// canonicalRoot returns r the way resolveWithinRoots compares a resolved path
// against it: absolute, with symlinks evaluated. A root that cannot be
// resolved falls back to its absolute form, as the containment check does.
func canonicalRoot(r string) (string, error) {
	abs, err := filepath.Abs(r)
	if err != nil {
		return "", fmt.Errorf("resolve root %s: %w", r, err)
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return resolved, nil
	}
	return abs, nil
}

// openContainingRoot opens the shared root containing resolved, which the caller has
// already proved is inside one of roots, and returns the path of resolved
// beneath that root.
func openContainingRoot(roots []string, resolved string) (*os.Root, string, error) {
	for _, r := range roots {
		canon, err := canonicalRoot(r)
		if err != nil || !pathWithin(resolved, canon) {
			continue
		}
		root, err := os.OpenRoot(canon)
		if err != nil {
			return nil, "", fmt.Errorf("open shared dir %s: %w", canon, err)
		}
		rel, err := filepath.Rel(canon, resolved)
		if err != nil {
			_ = root.Close()
			continue
		}
		// rel is "." when the peer asked for the shared root itself, which is a
		// valid directory to list and a valid thing to be told is a directory.
		return root, rel, nil
	}
	return nil, "", fmt.Errorf("path %q is outside shared dirs", resolved)
}

// rootedFile is a file opened through the shared root that contains it. The
// root has to stay open for as long as the file does.
type rootedFile struct {
	*os.File
	root *os.Root
}

// Close closes the file and the root it was opened through.
func (f *rootedFile) Close() error {
	return errors.Join(f.File.Close(), f.root.Close())
}

// openRooted opens resolved through its shared root instead of by absolute
// path, so a component replaced by a symlink after the containment check cannot
// lead outside the shared tree.
func openRooted(roots []string, resolved string) (*rootedFile, error) {
	root, rel, err := openContainingRoot(roots, resolved)
	if err != nil {
		return nil, err
	}
	f, err := root.Open(rel)
	if err != nil {
		_ = root.Close()
		return nil, err
	}
	return &rootedFile{File: f, root: root}, nil
}

// statRooted stats resolved through its shared root. The FileInfo is a
// snapshot, so the root handle is closed before returning.
func statRooted(roots []string, resolved string) (os.FileInfo, error) {
	root, rel, err := openContainingRoot(roots, resolved)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return root.Stat(rel)
}

// readDirRooted lists resolved through its shared root and reports each
// entry's own metadata, not that of a symlink target. The names and the
// metadata are both read beneath the root, so a swapped component cannot
// redirect either.
func readDirRooted(roots []string, resolved string) ([]os.FileInfo, error) {
	root, rel, err := openContainingRoot(roots, resolved)
	if err != nil {
		return nil, err
	}
	defer root.Close()

	dir, err := root.Open(rel)
	if err != nil {
		return nil, err
	}
	names, err := dir.Readdirnames(maxListEntries + 1)
	_ = dir.Close()
	if err != nil && err != io.EOF {
		return nil, err
	}
	out := make([]os.FileInfo, 0, len(names))
	for _, name := range names {
		fi, err := root.Lstat(filepath.Join(rel, name))
		if err != nil {
			// An entry that vanished between the read and the stat is skipped,
			// as the previous listing did.
			continue
		}
		out = append(out, fi)
	}
	return out, nil
}
