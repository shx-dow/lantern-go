package treewire

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"github.com/shx-dow/lantern-go/internal/change"
	"io/fs"
	"os"
)

// QuickDigest is exactly the existing wire digest for a flat tree of
// single-piece files. An empty result selects the ordinary streaming path.
func (p *Plan) QuickDigest(root *os.Root, perm os.FileMode, receipt func(os.FileInfo)) string {
	if p.size > 20<<20 || len(p.entries) > batchFiles || len(p.entries) == 0 {
		return ""
	}
	names, err := fs.ReadDir(root.FS(), ".")
	if err != nil || len(names) != len(p.entries) {
		return ""
	}
	group := make([]piece, len(names))
	verified := make([]os.FileInfo, len(names))
	indices := make(map[string]int, len(names))
	for i, e := range p.entries {
		if e.size < 0 || e.size > batchBytes || !names[i].Type().IsRegular() || e.name != names[i].Name() {
			return ""
		}
		indices[e.name] = i
		group[i] = piece{entry: e, frame: make([]byte, sha256.Size)}
	}
	if parallel(group, func(part piece) error {
		f, e := root.Open(part.name)
		if e != nil {
			return e
		}
		defer f.Close()
		info, e := f.Stat()
		if e != nil || !info.Mode().IsRegular() || info.Size() != part.size || info.ModTime().UnixNano() != part.modified || (perm != 0 && perm != info.Mode().Perm()) {
			return errors.New("different member")
		}
		sum, e := change.TreeHash(f, part.size)
		if e != nil {
			return e
		}
		after, e := root.Lstat(part.name)
		if e != nil || !after.Mode().IsRegular() || !os.SameFile(info, after) || info.Size() != after.Size() || !info.ModTime().Equal(after.ModTime()) {
			return errors.New("member changed")
		}
		verified[indices[part.name]] = after
		copy(part.frame, sum[:])
		return nil
	}) != nil {
		return ""
	}
	if receipt != nil {
		for _, fi := range verified {
			receipt(fi)
		}
	}
	h := sha256.New()
	header := sha256.Sum256(p.manifest)
	h.Write(header[:])
	for _, part := range group {
		h.Write(part.frame)
	}
	return hex.EncodeToString(h.Sum(nil))
}
