package p2p

import (
	"errors"
	"os"
	"path/filepath"
	"unsafe"

	"github.com/shx-dow/lantern-go/internal/protocol"
	"github.com/shx-dow/lantern-go/internal/treewire"
	"golang.org/x/sys/windows"
)

var (
	ktm      = windows.NewLazySystemDLL("KtmW32.dll")
	beginTx  = ktm.NewProc("CreateTransaction")
	commitTx = ktm.NewProc("CommitTransaction")
	abortTx  = ktm.NewProc("RollbackTransaction")
	moveTx   = windows.NewLazySystemDLL("kernel32.dll").NewProc("MoveFileTransactedW")
)

// Pin the two directories against rename, reject reparse points and
// verify the object that was inspected before constructing Win32 paths.
func pinEditDir(path string, expected os.FileInfo) (*os.File, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(p, windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(h), path)
	info, err := f.Stat()
	if err != nil || !info.IsDir() || !os.SameFile(info, expected) {
		f.Close()
		return nil, errors.New("changed directory")
	}
	return f, nil
}

// Use one filesystem transaction only where all renames can participate.
// An unsupported filesystem falls back before publication. An ambiguous
// commit is terminal and must never trigger a second publication.
func publishEdits(dest, stage string, before os.FileInfo, edits []treewire.Edit, perm os.FileMode, validate func() error) (bool, error) {
	if beginTx.Find() != nil || commitTx.Find() != nil || abortTx.Find() != nil || moveTx.Find() != nil {
		return false, nil
	}
	dir, err := pinEditDir(dest, before)
	if err != nil {
		return false, err
	}
	defer dir.Close()
	info, err := os.Lstat(stage)
	if err != nil {
		return false, err
	}
	tmp, err := pinEditDir(stage, info)
	if err != nil {
		return false, err
	}
	defer tmp.Close()
	var sources []string
	defer func() {
		for _, path := range sources {
			_ = os.Remove(path)
		}
	}()
	for _, edit := range edits {
		if filepath.Base(edit.Name) != edit.Name || !filepath.IsLocal(edit.Name) {
			return false, errors.New("invalid edit path")
		}
		f, e := os.CreateTemp(stage, ".patch-*")
		if e != nil {
			return false, e
		}
		sources = append(sources, f.Name())
		if e = protocol.WriteFull(f, edit.Data); e == nil {
			e = f.Chmod(perm)
		}
		if e == nil {
			e = f.Sync()
		}
		if e = errors.Join(e, f.Close()); e != nil {
			return false, e
		}
	}
	tx, _, _ := beginTx.Call(0, 0, 0, 0, 0, 0, 0)
	if windows.Handle(tx) == windows.InvalidHandle {
		return false, nil
	}
	defer windows.CloseHandle(windows.Handle(tx))
	if err := validate(); err != nil {
		return false, err
	}
	for i, edit := range edits {
		src, _ := windows.UTF16PtrFromString(sources[i])
		dst, _ := windows.UTF16PtrFromString(filepath.Join(dest, edit.Name))
		ok, _, e := moveTx.Call(uintptr(unsafe.Pointer(src)), uintptr(unsafe.Pointer(dst)), 0, 0, windows.MOVEFILE_REPLACE_EXISTING, tx)
		if ok == 0 {
			if rolled, _, re := abortTx.Call(tx); rolled == 0 {
				return true, errors.Join(e, re)
			}
			return false, e
		}
	}
	if ok, _, e := commitTx.Call(tx); ok == 0 {
		return true, e
	}
	return true, nil
}
