package paths

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// Within reports whether path is root itself or sits beneath it.
//
// Differently spelled components must resolve to the same directory entry.
// Callers resolve symlinks before comparing paths when required.
func Within(path, root string) bool {
	return within(path, root, sameEntry)
}

func within(path, root string, sameEntry func(parent, a, b string) bool) bool {
	// Callers resolve relative paths before asking. On Windows two paths
	// rooted on the current drive can also be compared without resolving it.
	if !rooted(path) || !rooted(root) {
		return false
	}
	path = filepath.Clean(path)
	root = filepath.Clean(root)

	pv := filepath.VolumeName(path)
	rv := filepath.VolumeName(root)
	if !volumeEqual(pv, rv) {
		return false
	}
	pcomps := splitComponents(strings.TrimPrefix(path[len(pv):], string(os.PathSeparator)))
	rcomps := splitComponents(strings.TrimPrefix(root[len(rv):], string(os.PathSeparator)))
	if len(pcomps) < len(rcomps) {
		return false
	}

	prefix := pv + string(os.PathSeparator)
	for i, rc := range rcomps {
		if pcomps[i] != rc && !sameEntry(prefix, pcomps[i], rc) {
			return false
		}
		// Build the prefix from the root's spelling. It names the directory
		// whose case rule decides the next component, whether or not the
		// caller's path spells it the same way.
		prefix = filepath.Join(prefix, rc)
	}
	return true
}

func splitComponents(rel string) []string {
	if rel == "" || rel == "." {
		return nil
	}
	return strings.Split(rel, string(os.PathSeparator))
}

func rooted(path string) bool {
	return filepath.IsAbs(path) || (runtime.GOOS == "windows" && filepath.VolumeName(path) == "" &&
		len(path) > 0 && os.IsPathSeparator(path[0]))
}

func sameEntry(parent, a, b string) bool {
	first, err := os.Lstat(filepath.Join(parent, a))
	if err != nil || !first.IsDir() {
		return false
	}
	second, err := os.Lstat(filepath.Join(parent, b))
	return err == nil && second.IsDir() && os.SameFile(first, second)
}

// volumeEqual compares volume names. Windows volume and UNC share names are
// case-insensitive; on Unix a volume name is empty, so this is an exact match.
func volumeEqual(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}
