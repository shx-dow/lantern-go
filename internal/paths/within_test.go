package paths

import (
	"os"
	"path/filepath"
	"testing"
)

// A shared string prefix is not containment.
func TestWithinRejectsSharedPrefix(t *testing.T) {
	root := filepath.Join(string(os.PathSeparator), "srv", "inbox")
	cases := map[string]bool{
		root:                          true,
		filepath.Join(root, "a"):      true,
		filepath.Join(root, "a", "b"): true,
		root + "-evil":                false,
		root + "2":                    false,
		filepath.Dir(root):            false,
		"/":                           false,
		"":                            false,
	}
	for path, want := range cases {
		if got := within(path, root, func(_, _, _ string) bool { return false }); got != want {
			t.Errorf("within(%q, %q) = %v, want %v", path, root, got, want)
		}
	}
}

// The case rule is asked of the directory that holds each component. Here only
// the root directory folds case, so a differently cased sibling of the root
// must be refused even though the root's own contents would match.
func TestWithinUsesEachComponentsParent(t *testing.T) {
	root := filepath.Join(string(os.PathSeparator), "data", "Inbox")
	foldOnlyInbox := func(parent, _, _ string) bool {
		return filepath.Clean(parent) == root
	}

	if within(filepath.Join(root, "file"), root, foldOnlyInbox) != true {
		t.Error("a child of the root was refused")
	}
	// "inbox" is decided by /data, which is case-sensitive here.
	if within(filepath.Join(string(os.PathSeparator), "data", "inbox", "file"), root, foldOnlyInbox) {
		t.Error("a differently-cased sibling was accepted because the root itself folded case")
	}
	// A differently cased spelling of the root is decided by /data too.
	if within(filepath.Join(string(os.PathSeparator), "data", "inbox"), root, foldOnlyInbox) {
		t.Error("a differently-cased root was accepted on a case-sensitive parent")
	}
}

// When the parent folds case, a differently cased spelling names the same
// directory and must be accepted, including the root itself.
func TestWithinAcceptsDifferentlyCasedRootOnAFoldingParent(t *testing.T) {
	root := filepath.Join(string(os.PathSeparator), "data", "Inbox")
	foldAll := func(_, _, _ string) bool { return true }
	if !within(filepath.Join(string(os.PathSeparator), "DATA", "inbox", "file"), root, foldAll) {
		t.Error("a differently-cased path was refused on a folding filesystem")
	}
}

// On the host as it is, containment follows the actual filesystem. This is the
// case a GOOS check gets wrong on a case-sensitive macOS volume.
func TestWithinFollowsTheHostFilesystem(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "Inbox")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	sibling := filepath.Join(base, "inbox")

	got := Within(filepath.Join(sibling, "file"), root)
	if _, err := os.Stat(sibling); err == nil {
		if !got {
			t.Error("a case-insensitive filesystem should accept the differently-cased path")
		}
	} else if got {
		t.Error("a case-sensitive filesystem accepted a differently-cased sibling")
	}
	if !Within(filepath.Join(root, "file"), root) {
		t.Error("a path beneath the root was refused")
	}
}

func TestWithinRoots(t *testing.T) {
	if !Within("/anything/at/all", "/") {
		t.Error("every absolute path is inside the filesystem root")
	}
	if !Within("/srv/inbox", "/srv/inbox") {
		t.Error("a root is not inside itself")
	}
	if Within("/srv/inbox", "/srv/inbox/child") {
		t.Error("a parent was reported inside its child")
	}
}
