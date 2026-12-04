package daemon

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/shx-dow/lantern-go/internal/paths"
	"github.com/shx-dow/lantern-go/internal/storage"
)

// maxUploadSize caps one browser upload at 1 GiB.
const maxUploadSize = 1 << 30

// uploadRetention is the point at which a sweep may remove an upload that no
// share is using. A copy is normally removed as soon as its share ends; this
// bounds a workflow interrupted between the upload and the share request, or
// one left behind by a previous process. Sweeping every fifteen minutes means
// removal follows within a quarter hour of this window rather than exactly at
// it.
const uploadRetention = 24 * time.Hour

// uploadSweepInterval is how often a running daemon sweeps. It bounds how long
// an unreferenced upload can outlive uploadRetention; fifteen minutes keeps
// that within a quarter hour of the stated day.
const uploadSweepInterval = 15 * time.Minute

const uploadPrefix = "upload-"
const uploadPayloadDir = "payload"
const uploadOwnerFile = ".lantern-upload"

// uploadsDir is where browser uploads are stored.
func (h *Handler) uploadsDir() string {
	base := h.uploadDir
	if base == "" {
		base = os.TempDir()
	}
	if abs, err := filepath.Abs(base); err == nil {
		base = abs
	}
	return filepath.Join(base, "uploads")
}

// uploadKey normalises a path to the key the registry uses, so the path the
// browser sends back matches the one this daemon recorded. Symlinks are
// resolved first: a link outside uploads/ that points at an upload must not be
// able to reach the file without claiming it.
func uploadKey(p string) string {
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		p = resolved
	}
	if abs, err := filepath.Abs(p); err == nil {
		return filepath.Clean(abs)
	}
	return filepath.Clean(p)
}

// uploadEntry is one upload this daemon created. refs counts the shares that
// still need it; an unclaimed entry (refs 0) is a candidate for the sweep.
// sweeping marks an entry whose directory is being removed: it stays visible
// to recovery until the deletion finishes, so a concurrent pass cannot
// re-register a directory that is about to disappear.
type uploadEntry struct {
	path     string
	dir      string
	refs     int
	created  time.Time
	sweeping bool
}

// uploadRegistry is the authoritative list of browser uploads. Cleanup works
// from this list rather than from a path in a request, so a caller cannot name
// a file outside the upload directories and have it deleted. Removing the
// unique per-upload directory means removing one upload can never delete a
// replacement that reused the same file name.
type uploadRegistry struct {
	mu           sync.Mutex
	byPath       map[string]*uploadEntry
	recoveryOnce sync.Once
}

func newUploadRegistry() *uploadRegistry {
	return &uploadRegistry{byPath: make(map[string]*uploadEntry)}
}

func (r *uploadRegistry) add(path, dir string, created time.Time) {
	key := uploadKey(path)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.byPath[key] = &uploadEntry{path: key, dir: dir, created: created}
}

// claim reserves path for a share. It reports false when path is not one of
// this daemon's uploads, or when the upload is already being removed. A
// claimed entry is never swept, so a share can outlive the retention window
// without losing its source.
func (r *uploadRegistry) claim(path string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	entry, ok := r.byPath[uploadKey(path)]
	if !ok || entry.sweeping {
		return false
	}
	entry.refs++
	return true
}

// release drops one share's claim. The upload is removed when the last claim
// goes; a second release for the same path finds nothing and does nothing, so
// cleanup runs at most once.
func (r *uploadRegistry) release(path string) {
	key := uploadKey(path)
	r.mu.Lock()
	entry, ok := r.byPath[key]
	if !ok || entry.sweeping {
		r.mu.Unlock()
		return
	}
	entry.refs--
	if entry.refs > 0 {
		r.mu.Unlock()
		return
	}
	// Mark it before deleting so a concurrent recovery pass sees that the
	// directory is still owned, and does not re-register it mid-removal.
	entry.sweeping = true
	r.mu.Unlock()
	if err := os.RemoveAll(entry.dir); err != nil {
		// Put it back unclaimed so the sweep retries rather than leaving the
		// copy behind with nothing pointing at it.
		r.restore(entry)
		return
	}
	r.remove(entry)
}

// restore re-registers an entry whose directory could not be removed, unless a
// new upload has since taken the same path.
func (r *uploadRegistry) restore(entry *uploadEntry) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if current, ok := r.byPath[entry.path]; ok && current == entry {
		entry.sweeping = false
		entry.refs = 0
	}
}

// remove drops an entry after its directory was deleted.
func (r *uploadRegistry) remove(entry *uploadEntry) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if current, ok := r.byPath[entry.path]; ok && current == entry {
		delete(r.byPath, entry.path)
	}
}

// stale marks and returns unclaimed uploads older than cutoff. An entry stays
// in the map while its directory is being removed, so recovery cannot mistake
// it for a leftover and re-register it.
func (r *uploadRegistry) stale(cutoff time.Time) []*uploadEntry {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []*uploadEntry
	for _, entry := range r.byPath {
		if entry.sweeping || entry.refs != 0 || !entry.created.Before(cutoff) {
			continue
		}
		entry.sweeping = true
		out = append(out, entry)
	}
	return out
}

// isManagedUpload reports whether path resolves to a browser upload layout.
// Such a file is only safe to share while the registry still owns
// it; an unregistered path there may be the one a sweep is deleting. Symlinks
// are resolved on both sides so a link that aliases an upload is still
// recognised as one.
func (h *Handler) isManagedUpload(path string) bool {
	payload := filepath.Dir(uploadKey(path))
	dir := filepath.Dir(payload)
	root := uploadKey(h.uploadsDir())
	return filepath.Base(payload) == uploadPayloadDir &&
		strings.HasPrefix(filepath.Base(dir), uploadPrefix) &&
		paths.Within(filepath.Dir(dir), root) && paths.Within(root, filepath.Dir(dir))
}

// recoverUploads runs before this handler stores any uploads. Only directories
// with the layout created by postUploads are registered for removal.
func (h *Handler) recoverUploads(registry *uploadRegistry) {
	dir := h.uploadsDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), uploadPrefix) {
			continue
		}
		full := filepath.Join(dir, entry.Name())
		children, err := os.ReadDir(full)
		if err != nil || len(children) != 2 ||
			children[0].Name() != uploadOwnerFile || !children[0].Type().IsRegular() ||
			children[1].Name() != uploadPayloadDir || !children[1].IsDir() {
			continue
		}
		payload := filepath.Join(full, uploadPayloadDir)
		files, err := os.ReadDir(payload)
		if err != nil || len(files) != 1 || !files[0].Type().IsRegular() {
			continue
		}
		info, err := files[0].Info()
		if err == nil {
			registry.add(filepath.Join(payload, files[0].Name()), full, info.ModTime())
		}
	}
}

// SweepUploads removes registered, unclaimed uploads past retention. In a
// configured upload directory, recovery runs once before an upload is stored.
// The shared OS temp directory only allows cleanup of this process's uploads.
func (h *Handler) SweepUploads() {
	registry := h.registry()
	if h.uploadDir != "" {
		registry.recoveryOnce.Do(func() { h.recoverUploads(registry) })
	}
	cutoff := time.Now().Add(-uploadRetention)
	for _, entry := range registry.stale(cutoff) {
		if err := os.RemoveAll(entry.dir); err != nil {
			registry.restore(entry)
			continue
		}
		registry.remove(entry)
	}
}

// StartUploadSweeper runs SweepUploads on a timer until ctx is done, so the
// retention bound holds even when the daemon is idle and no upload arrives.
func (h *Handler) StartUploadSweeper(ctx context.Context) {
	go func() {
		ticker := time.NewTicker(uploadSweepInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				h.SweepUploads()
			}
		}
	}()
}

// uploadResponse describes a stored upload ready to be shared.
type uploadResponse struct {
	Path     string `json:"path"`
	FileName string `json:"file_name"`
	Size     int64  `json:"size"`
}

// postUploads stores one multipart `file` under the daemon data dir so the
// browser drop zone can share files without knowing daemon-side paths.
// The caller then shares the returned path via POST /v1/shares.
func (h *Handler) postUploads(w http.ResponseWriter, r *http.Request) {
	dir := h.uploadsDir()
	if err := os.MkdirAll(dir, 0700); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	h.SweepUploads()

	r.Body = http.MaxBytesReader(w, r.Body, maxUploadSize)
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Errorf("parse upload (max 1 GiB): %w", err))
		return
	}
	src, hdr, err := r.FormFile("file")
	if err != nil {
		writeError(w, http.StatusBadRequest, fmt.Errorf("field 'file' is required"))
		return
	}
	defer src.Close()

	name := filepath.Base(hdr.Filename)
	if err := storage.CheckFileName(name); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}

	// One directory per upload keeps the original name (so the share
	// advertises a clean filename) while making the stored path unique. Two
	// uploads of the same name can never share an identity, so removing one
	// cannot delete the other.
	uploadDir, err := os.MkdirTemp(dir, uploadPrefix)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	payload := filepath.Join(uploadDir, uploadPayloadDir)
	if err := os.Mkdir(payload, 0700); err != nil {
		_ = os.RemoveAll(uploadDir)
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if err := os.WriteFile(filepath.Join(uploadDir, uploadOwnerFile), nil, 0600); err != nil {
		_ = os.RemoveAll(uploadDir)
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	dstPath := filepath.Join(payload, name)
	dst, err := os.OpenFile(dstPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		_ = os.RemoveAll(uploadDir)
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	n, err := io.Copy(dst, src)
	cerr := dst.Close()
	if err != nil {
		_ = os.RemoveAll(uploadDir)
		writeError(w, http.StatusBadRequest, fmt.Errorf("store upload: %w", err))
		return
	}
	if cerr != nil {
		_ = os.RemoveAll(uploadDir)
		writeError(w, http.StatusInternalServerError, cerr)
		return
	}

	h.registry().add(dstPath, uploadDir, time.Now())
	writeJSON(w, http.StatusCreated, uploadResponse{Path: dstPath, FileName: name, Size: n})
}
