package p2p

import (
	"github.com/shx-dow/lantern-go/internal/treewire"
	"golang.org/x/sys/windows"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"unsafe"
)

func TestGroupCommit(t *testing.T) {
	parent := t.TempDir()
	dest, stage := filepath.Join(parent, "dest"), filepath.Join(parent, "stage")
	for _, dir := range []string{dest, stage} {
		if e := os.Mkdir(dir, 0700); e != nil {
			t.Fatal(e)
		}
	}
	for _, n := range []string{"a", "b", "other"} {
		writeFile(t, filepath.Join(dest, n), "old")
	}
	before, _ := os.Stat(dest)
	edits := []treewire.Edit{{Name: "a", Data: []byte("new")}, {Name: "b", Data: []byte("new")}}
	if e := os.Mkdir(filepath.Join(dest, "blocked"), 0700); e != nil {
		t.Fatal(e)
	}
	bad := append([]treewire.Edit(nil), edits...)
	bad[1].Name = "blocked"
	ok, err := publishEdits(dest, stage, before, bad, 0600, func() error { return nil })
	if ok {
		t.Fatalf("committed with blocked second rename: %v", err)
	}
	for _, name := range []string{"a", "b"} {
		if got, e := os.ReadFile(filepath.Join(dest, name)); e != nil || string(got) != "old" {
			t.Fatal("partial transaction", name, e)
		}
	}
	t.Log("rollback", err)
	ok, err = publishEdits(dest, stage, before, edits, 0600, func() error { return nil })
	if !ok {
		t.Skip("filesystem fallback", err)
	}
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a", "b"} {
		if got, e := os.ReadFile(filepath.Join(dest, name)); e != nil || string(got) != "new" {
			t.Fatal("missing edit", name, e)
		}
	}
}

// Terminate after the first transactional rename, bypassing defers and
// rollback. The OS must not expose that partial edit to the parent.
func TestTransactionExit(t *testing.T) {
	if base := os.Getenv("LANTERN_TEST_TX_CHILD"); base != "" {
		tx, _, _ := beginTx.Call(0, 0, 0, 0, 0, 0, 0)
		if windows.Handle(tx) == windows.InvalidHandle {
			os.Exit(88)
		}
		src, _ := windows.UTF16PtrFromString(filepath.Join(base, "pending"))
		dst, _ := windows.UTF16PtrFromString(filepath.Join(base, "published"))
		ok, _, _ := moveTx.Call(uintptr(unsafe.Pointer(src)), uintptr(unsafe.Pointer(dst)), 0, 0, windows.MOVEFILE_REPLACE_EXISTING, tx)
		if ok == 0 {
			os.Exit(88)
		}
		os.Exit(87)
	}
	if beginTx.Find() != nil || moveTx.Find() != nil {
		t.Skip("transactions unavailable")
	}
	base := t.TempDir()
	writeFile(t, filepath.Join(base, "pending"), "new")
	writeFile(t, filepath.Join(base, "published"), "old")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "-test.run=^TestTransactionExit$")
	cmd.Env = append(os.Environ(), "LANTERN_TEST_TX_CHILD="+base)
	if err := cmd.Run(); err == nil || cmd.ProcessState == nil {
		t.Fatal("missing child exit", err)
	}
	if cmd.ProcessState.ExitCode() == 88 {
		t.Skip("unsupported filesystem")
	}
	if cmd.ProcessState.ExitCode() != 87 {
		t.Fatal(cmd.ProcessState)
	}
	got, err := os.ReadFile(filepath.Join(base, "published"))
	if err != nil || string(got) != "old" {
		t.Fatal("partial publication", err)
	}
}
