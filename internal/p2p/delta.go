package p2p

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"

	"github.com/shx-dow/lantern-go/internal/change"
	"github.com/shx-dow/lantern-go/internal/delta"
	"github.com/shx-dow/lantern-go/internal/protocol"
)

func useDelta(size int64) bool {
	return size >= delta.MinSize && os.Getenv("LANTERN_DELTA") != "off"
}

// Windows Lstat defers fetching the file ID until SameFile. Resolve it
// before proceeding to policy and digest checks, while the name still
// refers to the candidate. A failed identity lookup disables the shortcut.
func repeatCandidate(info os.FileInfo) os.FileInfo {
	if info != nil && info.Mode().IsRegular() && os.SameFile(info, info) {
		return info
	}
	return nil
}

// Only a sender with read access to this exact destination can learn that
// its digest already matches. Never trust cache metadata for this decision.
func (n *Node) confirmSame(s io.Writer, remote string, req FSRequest, path string, existing os.FileInfo, pol *WritePolicy) bool {
	roots := n.rootsFor(remote)
	// resolveWritePath already resolved the parent and refused leaf
	// symlinks. Open beneath a currently authorized read root and require
	// the exact regular file observed by the write policy before hashing.
	if !existing.Mode().IsRegular() {
		return false
	}
	f, err := openRooted(roots, path)
	if err != nil {
		return false
	}
	defer func() {
		if f != nil {
			f.Close()
		}
	}()
	before, err := f.Stat()
	if err != nil || !before.Mode().IsRegular() || !os.SameFile(existing, before) || before.Size() != req.ContentLen {
		return false
	}
	var state string
	if pol.Journal != nil {
		state = filepath.Dir(filepath.Dir(pol.Journal.Path()))
	}
	digest, err := change.UploadDigest(state, f.File, func() (string, error) {
		h := sha256.New()
		if _, err := io.CopyN(h, f, req.ContentLen); err != nil {
			return "", err
		}
		return hex.EncodeToString(h.Sum(nil)), nil
	})
	if err != nil || digest != req.SHA256 {
		return false
	}
	confirmed := false
	err = pol.publish(func() error {
		after, err := os.Lstat(path)
		confirmed = err == nil && after.Mode().IsRegular() && os.SameFile(before, after) && before.Size() == after.Size() && before.ModTime().Equal(after.ModTime())
		return err
	})
	if err != nil || !confirmed {
		return false
	}
	// Release the Windows handle before the peer can start another overwrite.
	f.Close()
	f = nil
	var ack bytes.Buffer
	if protocol.WriteMetadata(&ack, stamped(FSResponse{Ready: true, Delta: true, Same: true})) == nil {
		if protocol.WriteMetadata(&ack, stamped(FSResponse{Entry: entryFor(before), Bytes: req.ContentLen, EOF: true, SHA256: req.SHA256})) == nil {
			_ = protocol.WriteFull(s, ack.Bytes())
		}
	}
	return true
}
