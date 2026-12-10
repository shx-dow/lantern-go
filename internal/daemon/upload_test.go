package daemon

import (
	"bytes"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/shx-dow/lantern-go/pkg/lantern"
)

func decodeJSON(t *testing.T, data []byte, dst any) {
	t.Helper()
	if err := json.Unmarshal(data, dst); err != nil {
		t.Fatalf("decode: %v: %s", err, data)
	}
}

func testUploadHandler(dir string) *Handler {
	return &Handler{uploadDir: dir}
}

// postUpload stores one file through the handler and returns the response.
func postUpload(t *testing.T, h *Handler, name, content string) uploadResponse {
	t.Helper()
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	fw, err := w.CreateFormFile("file", name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write([]byte(content)); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/v1/uploads", &body)
	req.Header.Set("Content-Type", w.FormDataContentType())
	rec := httptest.NewRecorder()
	h.postUploads(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("upload returned %d: %s", rec.Code, rec.Body.String())
	}
	var out uploadResponse
	decodeJSON(t, rec.Body.Bytes(), &out)
	return out
}

func TestPostUploads(t *testing.T) {
	dir := t.TempDir()
	h := testUploadHandler(dir)

	out := postUpload(t, h, "hello.txt", "hello uploads")
	if out.FileName != "hello.txt" || out.Size != int64(len("hello uploads")) {
		t.Fatalf("bad response: %+v", out)
	}
	data, err := os.ReadFile(out.Path)
	if err != nil || string(data) != "hello uploads" {
		t.Fatalf("stored file wrong: %v %q", err, data)
	}
	if !pathInside(out.Path, filepath.Join(dir, "uploads")) {
		t.Fatalf("stored outside uploads dir: %s", out.Path)
	}
}

func TestPostUploadsRejects(t *testing.T) {
	h := testUploadHandler(t.TempDir())

	// Missing file field.
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	_ = w.WriteField("note", "no file here")
	_ = w.Close()
	req := httptest.NewRequest(http.MethodPost, "/v1/uploads", &body)
	req.Header.Set("Content-Type", w.FormDataContentType())
	rec := httptest.NewRecorder()
	h.postUploads(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("got %d, want 400", rec.Code)
	}

	// Traversal filename is neutralized to its base name inside uploads/.
	trav := postUpload(t, h, "../evil.txt", "x")
	if trav.FileName != "evil.txt" {
		t.Fatalf("basename not enforced: %+v", trav)
	}
	if !pathInside(trav.Path, filepath.Join(h.uploadDir, "uploads")) {
		t.Fatalf("escaped uploads dir: %s", trav.Path)
	}
}

// Two uploads with the same filename must not share an identity: removing one
// cannot delete the other.
func TestPostUploadsGivesEachCopyItsOwnPath(t *testing.T) {
	dir := t.TempDir()
	h := testUploadHandler(dir)

	first := postUpload(t, h, "same.txt", "x")
	second := postUpload(t, h, "same.txt", "x")
	if first.Path == second.Path {
		t.Fatalf("two uploads share the path %s", first.Path)
	}
	if first.FileName != "same.txt" || second.FileName != "same.txt" {
		t.Errorf("the original filename was not kept: %q, %q", first.FileName, second.FileName)
	}

	// Releasing one upload removes its own directory, never its sibling.
	if !h.registry().claim(first.Path) {
		t.Fatal("the first upload was not registered")
	}
	h.registry().release(first.Path)
	if _, err := os.Stat(second.Path); err != nil {
		t.Fatalf("removing one upload removed the other: %v", err)
	}
}

// The registry is the ownership boundary: only a path this daemon stored can be
// claimed, so a request cannot name an arbitrary file and have it deleted.
func TestRegistryOnlyClaimsOwnUploads(t *testing.T) {
	dir := t.TempDir()
	h := testUploadHandler(dir)
	out := postUpload(t, h, "a.txt", "x")

	if !h.registry().claim(out.Path) {
		t.Fatal("a stored upload was not recognised")
	}
	h.registry().release(out.Path)

	if h.registry().claim(filepath.Join(dir, "a.txt")) {
		t.Error("a file outside the upload registry was claimed")
	}
	if h.registry().claim(filepath.Join(os.TempDir(), "uploads", "a.txt")) {
		t.Error("an unrelated file was claimed")
	}
}

// Two shares of the same upload keep it until both end; the second release is
// what removes it.
func TestRegistryKeepsAnUploadUntilEveryShareEnds(t *testing.T) {
	dir := t.TempDir()
	h := testUploadHandler(dir)
	out := postUpload(t, h, "shared.txt", "x")

	if !h.registry().claim(out.Path) {
		t.Fatal("the upload was not claimed")
	}
	if !h.registry().claim(out.Path) {
		t.Fatal("the upload was not claimed a second time")
	}
	h.registry().release(out.Path)
	if _, err := os.Stat(out.Path); err != nil {
		t.Fatalf("one share ending removed an upload another still needs: %v", err)
	}
	h.registry().release(out.Path)
	if _, err := os.Stat(out.Path); !os.IsNotExist(err) {
		t.Fatalf("the upload survived its last share: %v", err)
	}
}

// Recovery sweeps stale browser copies and preserves files of unknown origin.
func TestSweepUploadsRemovesOnlyStaleFiles(t *testing.T) {
	dir := t.TempDir()
	h := testUploadHandler(dir)
	stalePath := postUpload(t, h, "old.bin", "x").Path
	freshPath := postUpload(t, h, "fresh.bin", "x").Path
	unmanagedDir := filepath.Join(dir, "uploads", uploadPrefix+"manual")
	if err := os.Mkdir(unmanagedDir, 0o700); err != nil {
		t.Fatal(err)
	}
	unmanagedPath := filepath.Join(unmanagedDir, "keep.bin")
	if err := os.WriteFile(unmanagedPath, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-uploadRetention - time.Hour)
	for _, path := range []string{stalePath, unmanagedPath, unmanagedDir} {
		if err := os.Chtimes(path, old, old); err != nil {
			t.Fatal(err)
		}
	}

	testUploadHandler(dir).SweepUploads()

	if _, err := os.Stat(stalePath); !os.IsNotExist(err) {
		t.Errorf("a stale upload survived the sweep: %v", err)
	}
	for _, path := range []string{freshPath, unmanagedPath} {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("%s should have been preserved: %v", path, err)
		}
	}
}

// A share may outlive the retention window. Its source must not be swept while
// the transfer is still running.
func TestSweepUploadsKeepsAClaimedUpload(t *testing.T) {
	dir := t.TempDir()
	h := testUploadHandler(dir)
	out := postUpload(t, h, "live.bin", "x")
	if !h.registry().claim(out.Path) {
		t.Fatal("the upload was not registered")
	}

	// Age both the registry entry and the directory, so either the registry or
	// the on-disk pass could remove it if ownership were ignored.
	old := time.Now().Add(-uploadRetention - time.Hour)
	h.registry().mu.Lock()
	for _, entry := range h.registry().byPath {
		entry.created = old
	}
	h.registry().mu.Unlock()
	if err := os.Chtimes(filepath.Dir(out.Path), old, old); err != nil {
		t.Fatal(err)
	}

	h.SweepUploads()

	if _, err := os.Stat(out.Path); err != nil {
		t.Fatalf("the sweep removed the source of a running share: %v", err)
	}
}

// An unclaimed upload past retention is removed by the registry pass.
func TestSweepUploadsRemovesAnUnclaimedUpload(t *testing.T) {
	dir := t.TempDir()
	h := testUploadHandler(dir)
	out := postUpload(t, h, "done.bin", "x")

	old := time.Now().Add(-uploadRetention - time.Hour)
	h.registry().mu.Lock()
	for _, entry := range h.registry().byPath {
		entry.created = old
	}
	h.registry().mu.Unlock()

	h.SweepUploads()

	if _, err := os.Stat(out.Path); !os.IsNotExist(err) {
		t.Fatalf("an unclaimed upload past retention survived the sweep: %v", err)
	}
}

// A browser upload whose share is revoked must not stay behind. This runs the
// whole path — upload, share, revoke — against a real node, so the registry and
// the daemon's terminal handling are exercised together.
func TestBrowserUploadIsRemovedWhenItsShareIsRevoked(t *testing.T) {
	ln, err := lantern.New(lantern.Config{
		LoopbackOnly: true,
		Port:         0,
		DataDir:      t.TempDir(),
		Bootstrap:    []string{"none"},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	h := NewHandler(New(ln), ln.Node().Host.ID().String(), nil, true, 0, t.TempDir())
	up := postUpload(t, h, "secret.txt", "x")

	body := fmt.Sprintf(`{"path":%q}`, up.Path)
	req := httptest.NewRequest(http.MethodPost, "/v1/shares", strings.NewReader(body))
	rec := httptest.NewRecorder()
	h.postShares(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("share returned %d: %s", rec.Code, rec.Body.String())
	}
	var snap Record
	decodeJSON(t, rec.Body.Bytes(), &snap)
	if _, err := os.Stat(up.Path); err != nil {
		t.Fatalf("the upload disappeared while its share was running: %v", err)
	}

	if !h.daemon.Cancel(snap.ID) {
		t.Fatal("the share could not be revoked")
	}
	if _, err := os.Stat(filepath.Dir(up.Path)); !os.IsNotExist(err) {
		t.Fatalf("the upload directory survived the revoked share: %v", err)
	}
}

// A swept upload is no longer owned. Sharing it would race the deletion, so
// the request is refused rather than handing out a file that may vanish.
func TestPostSharesRefusesASweptUpload(t *testing.T) {
	dir := t.TempDir()
	h := NewHandler(New(nil), "self", nil, true, 0, dir)
	up := postUpload(t, h, "gone.txt", "x")

	// Mark ownership as being removed, as a sweep does when it decides the
	// upload is stale, without deleting the directory yet.
	h.registry().stale(time.Now().Add(time.Hour))
	if _, err := os.Stat(up.Path); err != nil {
		t.Fatalf("test setup removed the file: %v", err)
	}

	body := fmt.Sprintf(`{"path":%q}`, up.Path)
	req := httptest.NewRequest(http.MethodPost, "/v1/shares", strings.NewReader(body))
	rec := httptest.NewRecorder()
	h.postShares(rec, req)

	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409; body: %s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(up.Path); err != nil {
		t.Fatalf("the refused share deleted the upload: %v", err)
	}
}

// A restart loses the in-memory registry. Recovery re-registers surviving
// uploads so a share of one is still recognised as owned, and its cleanup
// still runs when the share ends.
func TestRecoveredUploadCanBeClaimed(t *testing.T) {
	dir := t.TempDir()
	h := NewHandler(New(nil), "self", nil, true, 0, dir)
	up := postUpload(t, h, "kept.txt", "x")

	restarted := NewHandler(New(nil), "self", nil, true, 0, dir)
	restarted.SweepUploads()
	if !restarted.registry().claim(up.Path) {
		t.Fatal("an upload that survived a restart was not recovered")
	}
	restarted.registry().release(up.Path)
	if _, err := os.Stat(filepath.Dir(up.Path)); !os.IsNotExist(err) {
		t.Fatalf("the recovered upload survived its release: %v", err)
	}
}

// A path that is not a registered upload is never swept or claimed, even when
// it looks like one, so a crafted share request cannot delete a user's file.
func TestSweepDoesNotTouchUnregisteredPaths(t *testing.T) {
	dir := t.TempDir()
	h := testUploadHandler(dir)
	outside := filepath.Join(dir, "outside.bin")
	if err := os.WriteFile(outside, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-uploadRetention - time.Hour)
	if err := os.Chtimes(outside, old, old); err != nil {
		t.Fatal(err)
	}

	h.SweepUploads()

	if _, err := os.Stat(outside); err != nil {
		t.Fatalf("the sweep removed a file it did not own: %v", err)
	}
}

// When the share request itself fails, the upload it was made for has no
// purpose and should not wait for the retention sweep.
func TestPostSharesRemovesUploadWhenSharingFails(t *testing.T) {
	dir := t.TempDir()
	h := NewHandler(New(nil), "self", nil, true, 0, dir)
	up := postUpload(t, h, "a.txt", "x")

	body := fmt.Sprintf(`{"path":%q}`, up.Path)
	req := httptest.NewRequest(http.MethodPost, "/v1/shares", strings.NewReader(body))
	rec := httptest.NewRecorder()
	h.postShares(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body: %s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(up.Path); !os.IsNotExist(err) {
		t.Fatalf("the upload survived a failed share: %v", err)
	}
}

// A share request for a path the registry does not know is left alone. The
// daemon may refuse the share, but it must not delete the file.
func TestPostSharesDoesNotDeleteAnUnregisteredFile(t *testing.T) {
	dir := t.TempDir()
	h := NewHandler(New(nil), "self", nil, true, 0, dir)
	path := filepath.Join(dir, "mine.txt")
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	body := fmt.Sprintf(`{"path":%q}`, path)
	req := httptest.NewRequest(http.MethodPost, "/v1/shares", strings.NewReader(body))
	rec := httptest.NewRecorder()
	h.postShares(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body: %s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("a share request deleted a file the daemon did not upload: %v", err)
	}
}

// A symlink outside uploads/ that points at an upload is the same file. It
// must claim the upload, so the share protects it from the sweep, and releasing
// the share must still remove the stored copy.
func TestPostSharesClaimsASymlinkAlias(t *testing.T) {
	ln, err := lantern.New(lantern.Config{
		LoopbackOnly: true,
		Port:         0,
		DataDir:      t.TempDir(),
		Bootstrap:    []string{"none"},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	h := NewHandler(New(ln), ln.Node().Host.ID().String(), nil, true, 0, t.TempDir())
	up := postUpload(t, h, "alias.txt", "x")

	link := filepath.Join(t.TempDir(), "alias.txt")
	if err := os.Symlink(up.Path, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	body := fmt.Sprintf(`{"path":%q}`, link)
	req := httptest.NewRequest(http.MethodPost, "/v1/shares", strings.NewReader(body))
	rec := httptest.NewRecorder()
	h.postShares(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("share through a symlink returned %d: %s", rec.Code, rec.Body.String())
	}
	var snap Record
	decodeJSON(t, rec.Body.Bytes(), &snap)
	if _, err := os.Stat(up.Path); err != nil {
		t.Fatalf("the aliased upload disappeared while its share was running: %v", err)
	}
	if !h.daemon.Cancel(snap.ID) {
		t.Fatal("the share could not be revoked")
	}
	if _, err := os.Stat(filepath.Dir(up.Path)); !os.IsNotExist(err) {
		t.Fatalf("the aliased upload survived its release: %v", err)
	}
}
