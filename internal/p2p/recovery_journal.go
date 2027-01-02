package p2p

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/shx-dow/lantern-go/internal/paths"
	"github.com/shx-dow/lantern-go/internal/storage"
)

// Directory replacement is a two-rename operation: move the old tree aside,
// then move the staged tree into place. A process exit between those renames
// used to leave the destination absent with the old tree only recoverable by
// hand. Before the first rename the intended destination, the temporary names
// and the identities of both trees are persisted in this journal, privately,
// under the daemon state directory. Startup reconciles any unfinished record
// before writes are served.
const (
	recoveryJournalVersion = 1
	recoveryJournalDir     = "recovery"
	recoveryJournalFile    = "journal.json"

	replacementBackupPrefix = ".lantern-replaced-"
	replacementStagePrefix  = ".lantern-unpack-"
)

// treeIdentity identifies one directory tree across a rename and restart. The
// object ID is the filesystem's own identity for the directory itself; the
// digest covers every entry, its type, permissions and content. Both are
// checked before recovery restores, removes or keeps anything.
type treeIdentity struct {
	ObjectID string `json:"object_id"`
	Digest   string `json:"digest"`
	Entries  int    `json:"entries"`
	Bytes    int64  `json:"bytes"`
}

func (t treeIdentity) valid() bool {
	if t.ObjectID == "" || strings.TrimSpace(t.ObjectID) != t.ObjectID {
		return false
	}
	if len(t.Digest) != sha256.Size*2 {
		return false
	}
	if _, err := hex.DecodeString(t.Digest); err != nil {
		return false
	}
	return t.Entries >= 0 && t.Bytes >= 0
}

func (t treeIdentity) equal(other treeIdentity) bool {
	return t.ObjectID == other.ObjectID && t.Digest == other.Digest &&
		t.Entries == other.Entries && t.Bytes == other.Bytes
}

// recoveryEntry is one intended directory replacement. It is written before
// the original destination is moved aside and removed only after the outcome
// is complete and verified.
type recoveryEntry struct {
	ID        string       `json:"id"`
	CreatedAt time.Time    `json:"created_at"`
	Dest      string       `json:"dest"`
	Backup    string       `json:"backup"`
	Stage     string       `json:"stage"`
	Roots     []string     `json:"roots"`
	Original  treeIdentity `json:"original"`
	Staged    treeIdentity `json:"staged"`
}

type recoveryJournalState struct {
	Version int             `json:"version"`
	Entries []recoveryEntry `json:"entries"`
}

// RecoveryAction describes what reconciliation did for one recorded
// replacement, or why it preserved the candidates for an operator.
type RecoveryAction struct {
	ID          string   `json:"id,omitempty"`
	Destination string   `json:"destination"`
	Action      string   `json:"action"`
	Detail      string   `json:"detail,omitempty"`
	Preserved   []string `json:"preserved,omitempty"`
}

const (
	RecoveryRestoredOriginal = "restored-original"
	RecoveryKeptOriginal     = "kept-original"
	RecoveryKeptReplacement  = "kept-replacement"
	RecoveryUnresolved       = "unresolved"
)

func (a RecoveryAction) String() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s: %s", a.Action, a.Destination, a.Detail)
	if len(a.Preserved) > 0 {
		fmt.Fprintf(&b, "; preserved: %s", strings.Join(a.Preserved, ", "))
	}
	return b.String()
}

// RecoveryReport lists every action taken or left unresolved by Recover.
type RecoveryReport struct {
	Actions []RecoveryAction
}

func (r RecoveryReport) String() string {
	if len(r.Actions) == 0 {
		return "no interrupted directory replacements"
	}
	lines := make([]string, 0, len(r.Actions))
	for _, a := range r.Actions {
		lines = append(lines, a.String())
	}
	return strings.Join(lines, "\n")
}

// RecoveryJournal is the private persistent ledger of directory replacements
// in a daemon state directory.
type RecoveryJournal struct {
	mu      sync.Mutex
	path    string
	syncDir func(string) error
}

// OpenRecoveryJournal returns the journal for stateDir. It does not create the
// file until there is a replacement to record.
func OpenRecoveryJournal(stateDir string) (*RecoveryJournal, error) {
	if strings.TrimSpace(stateDir) == "" {
		return nil, errors.New("state directory is required for the recovery journal")
	}
	abs, err := filepath.Abs(stateDir)
	if err != nil {
		return nil, fmt.Errorf("resolve state directory: %w", err)
	}
	return &RecoveryJournal{
		path:    filepath.Join(abs, recoveryJournalDir, recoveryJournalFile),
		syncDir: storage.SyncDirectory,
	}, nil
}

// Path returns the journal file path.
func (j *RecoveryJournal) Path() string {
	if j == nil {
		return ""
	}
	return j.path
}

// RecoveryJournal returns the journal this node uses for directory
// replacements.
func (n *Node) RecoveryJournal() *RecoveryJournal {
	if n == nil {
		return nil
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.recoveryJournal
}

// SetRecoveryJournal replaces the journal this node uses. The daemon sets the
// journal opened from its state directory when it starts a node.
func (n *Node) SetRecoveryJournal(j *RecoveryJournal) {
	if n == nil {
		return
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	n.recoveryJournal = j
}

func (j *RecoveryJournal) loadLocked() (recoveryJournalState, error) {
	data, err := os.ReadFile(j.path)
	if errors.Is(err, os.ErrNotExist) {
		return recoveryJournalState{Version: recoveryJournalVersion, Entries: []recoveryEntry{}}, nil
	}
	if err != nil {
		return recoveryJournalState{}, fmt.Errorf("read recovery journal: %w", err)
	}
	var state recoveryJournalState
	if err := json.Unmarshal(data, &state); err != nil {
		return recoveryJournalState{}, fmt.Errorf("recovery journal %s is corrupt: %w", j.path, err)
	}
	if state.Version != recoveryJournalVersion {
		return recoveryJournalState{}, fmt.Errorf("recovery journal %s has unsupported version %d", j.path, state.Version)
	}
	if state.Entries == nil {
		state.Entries = []recoveryEntry{}
	}
	return state, nil
}

func (j *RecoveryJournal) saveLocked(state recoveryJournalState) error {
	if state.Entries == nil {
		state.Entries = []recoveryEntry{}
	}
	dir := filepath.Dir(j.path)
	if err := os.MkdirAll(dir, storage.PrivateDirPerm); err != nil {
		return fmt.Errorf("create recovery journal directory: %w", err)
	}
	if err := os.Chmod(dir, storage.PrivateDirPerm); err != nil {
		return fmt.Errorf("protect recovery journal directory: %w", err)
	}
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return fmt.Errorf("encode recovery journal: %w", err)
	}
	data = append(data, '\n')
	if err := storage.WritePrivateFile(j.path, data); err != nil {
		return fmt.Errorf("write recovery journal: %w", err)
	}
	// The file was synced before rename. Persist its name and the recovery
	// directory's entry before permitting a move on another filesystem.
	if err := j.syncDir(dir); err != nil {
		return fmt.Errorf("sync recovery journal directory: %w", err)
	}
	if err := j.syncDir(filepath.Dir(dir)); err != nil {
		return fmt.Errorf("sync recovery state directory: %w", err)
	}
	return nil
}

// record persists an intended replacement before the old tree is moved. It
// refuses to add a second unfinished record for the same destination or a path
// already named by another record.
func (j *RecoveryJournal) record(entry recoveryEntry) (string, error) {
	if entry.ID == "" {
		entry.ID = fmt.Sprintf("%d-%d-%d", time.Now().UTC().UnixNano(), os.Getpid(), recoveryIDSeq.Add(1))
	}
	if entry.CreatedAt.IsZero() {
		entry.CreatedAt = time.Now().UTC()
	}
	if err := validateRecoveryEntry(entry); err != nil {
		return "", fmt.Errorf("refusing to journal replacement: %w", err)
	}
	if err := validateRecoveryPaths(entry, nil); err != nil {
		return "", fmt.Errorf("refusing to journal replacement: %w", err)
	}

	j.mu.Lock()
	defer j.mu.Unlock()
	state, err := j.loadLocked()
	if err != nil {
		return "", err
	}
	for _, existing := range state.Entries {
		if sameRecoveryPath(existing.Dest, entry.Dest) {
			return "", fmt.Errorf("an unfinished replacement for %s is already recorded; run recovery before replacing it again", entry.Dest)
		}
		for _, oldPath := range []string{existing.Dest, existing.Backup, existing.Stage} {
			for _, newPath := range []string{entry.Dest, entry.Backup, entry.Stage} {
				if sameRecoveryPath(oldPath, newPath) {
					return "", fmt.Errorf("path %s is already named by an unfinished replacement record", newPath)
				}
			}
		}
	}
	state.Entries = append(state.Entries, entry)
	if err := j.saveLocked(state); err != nil {
		return "", err
	}
	return entry.ID, nil
}

func (j *RecoveryJournal) forget(id string) error {
	if j == nil || id == "" {
		return nil
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	state, err := j.loadLocked()
	if err != nil {
		return err
	}
	kept := state.Entries[:0]
	removed := false
	for _, entry := range state.Entries {
		if entry.ID == id {
			// Includes rollback, where the restored name must survive even
			// if the journal volume persists the removal immediately.
			if err := j.syncDir(filepath.Dir(entry.Dest)); err != nil {
				return fmt.Errorf("sync replacement parent before clearing journal: %w", err)
			}
			removed = true
			continue
		}
		kept = append(kept, entry)
	}
	if !removed {
		return nil
	}
	state.Entries = kept
	return j.saveLocked(state)
}

// Recover reconciles every unfinished replacement in the journal. allowedRoots,
// when non-empty, narrows the destinations that may still be acted on to the
// caller's currently configured roots; the roots recorded with each entry are
// always enforced as well. Verified completed replacements are kept, a
// verified original is restored when the destination is absent, and anything
// whose paths or identities do not agree is preserved and reported.
//
// Recovery is idempotent: a second call after a completed recovery finds no
// unfinished work, and a restart after any single step repeats safely.
func (j *RecoveryJournal) Recover(allowedRoots []string) (RecoveryReport, error) {
	if j == nil {
		return RecoveryReport{}, nil
	}
	replacementMu.Lock()
	defer replacementMu.Unlock()
	j.mu.Lock()
	defer j.mu.Unlock()

	state, err := j.loadLocked()
	if err != nil {
		return RecoveryReport{}, err
	}
	if len(state.Entries) == 0 {
		return RecoveryReport{}, nil
	}
	allowed, allowedErr := canonicalRecoveryRoots(allowedRoots)

	var report RecoveryReport
	remaining := make([]recoveryEntry, 0, len(state.Entries))
	changed := false
	var unresolved []string
	for _, entry := range state.Entries {
		action, keep, changedEntry := j.recoverEntryLocked(entry, allowed, allowedErr)
		report.Actions = append(report.Actions, action)
		if changedEntry {
			if err := j.syncDir(filepath.Dir(entry.Dest)); err != nil {
				return report, fmt.Errorf("sync recovered directory before clearing journal: %w", err)
			}
			changed = true
		}
		if keep {
			remaining = append(remaining, entry)
			unresolved = append(unresolved, action.String())
		}
	}
	if changed {
		state.Entries = remaining
		if err := j.saveLocked(state); err != nil {
			return report, fmt.Errorf("update recovery journal: %w", err)
		}
	}
	if len(unresolved) > 0 {
		return report, fmt.Errorf("%d interrupted directory replacement(s) need attention: %s",
			len(unresolved), strings.Join(unresolved, "; "))
	}
	return report, nil
}

func (j *RecoveryJournal) recoverEntryLocked(entry recoveryEntry, allowedRoots []string, allowedErr error) (RecoveryAction, bool, bool) {
	action := RecoveryAction{ID: entry.ID, Destination: entry.Dest, Action: RecoveryUnresolved}
	unresolved := func(detail string, preserved ...string) (RecoveryAction, bool, bool) {
		action.Action = RecoveryUnresolved
		action.Detail = detail
		action.Preserved = action.Preserved[:0]
		for _, p := range preserved {
			if p != "" {
				action.Preserved = append(action.Preserved, p)
			}
		}
		return action, true, false
	}

	if err := validateRecoveryEntry(entry); err != nil {
		return unresolved(fmt.Sprintf("journal record is invalid: %v", err), entry.Dest, entry.Backup, entry.Stage)
	}
	if allowedErr != nil {
		return unresolved(fmt.Sprintf("configured roots are invalid: %v", allowedErr),
			existingPreserved(entry.Dest), existingPreserved(entry.Backup), existingPreserved(entry.Stage))
	}
	if err := validateRecoveryPaths(entry, allowedRoots); err != nil {
		return unresolved(err.Error(),
			existingPreserved(entry.Dest), existingPreserved(entry.Backup), existingPreserved(entry.Stage))
	}

	detailInspect := func(errs ...error) string {
		var parts []string
		for _, err := range errs {
			if err != nil {
				parts = append(parts, err.Error())
			}
		}
		if len(parts) == 0 {
			return ""
		}
		return " (" + strings.Join(parts, "; ") + ")"
	}

	dest := inspectRecoveryPath(entry.Dest)
	backup := inspectRecoveryPath(entry.Backup)
	stage := inspectRecoveryPath(entry.Stage)
	if dest.err != nil || backup.err != nil || stage.err != nil {
		return unresolved("cannot inspect recovery paths"+detailInspect(dest.err, backup.err, stage.err),
			existingPreserved(entry.Dest), existingPreserved(entry.Backup), existingPreserved(entry.Stage))
	}

	destOriginal, destOriginalErr := matchRecoveryTree(entry.Dest, dest.exists, entry.Original)
	destStaged, destStagedErr := matchRecoveryTree(entry.Dest, dest.exists, entry.Staged)
	backupOriginal, backupOriginalErr := matchRecoveryTree(entry.Backup, backup.exists, entry.Original)
	stageStaged, stageStagedErr := matchRecoveryTree(entry.Stage, stage.exists, entry.Staged)

	// The replacement is complete when the destination is the staged tree
	// and the old tree is either already gone or still at the verified backup.
	if destStaged {
		switch {
		case !backup.exists && !stage.exists:
			action.Action = RecoveryKeptReplacement
			action.Detail = "destination already holds the verified staged tree"
			recoveryCheckpoint("replacement-kept")
			return action, false, true
		case backupOriginal && !stage.exists:
			if err := j.syncDir(filepath.Dir(entry.Dest)); err != nil {
				return unresolved(fmt.Sprintf("sync replacement before backup cleanup: %v", err), entry.Dest, entry.Backup)
			}
			if err := os.RemoveAll(entry.Backup); err != nil {
				return unresolved(fmt.Sprintf("completed replacement is at %s but the verified old tree %s could not be removed: %v",
					entry.Dest, entry.Backup, err), entry.Dest, entry.Backup)
			}
			action.Action = RecoveryKeptReplacement
			action.Detail = "kept the completed replacement and removed the verified old tree"
			recoveryCheckpoint("replacement-cleaned")
			return action, false, true
		default:
			return unresolved("destination is the staged tree but another candidate remains unverified"+
				detailInspect(backupOriginalErr, stageStagedErr),
				existingPreserved(entry.Dest), existingPreserved(entry.Backup), existingPreserved(entry.Stage))
		}
	}

	// The destination is still the verified original. A staging tree may be
	// left over from a crash before the first move or during a handled
	// rollback; only a verified staging tree is removed.
	if destOriginal {
		if backup.exists {
			return unresolved("destination still holds the original and a backup candidate also exists",
				existingPreserved(entry.Dest), existingPreserved(entry.Backup), existingPreserved(entry.Stage))
		}
		if stage.exists && !stageStaged {
			return unresolved("destination holds the original but the leftover staging path is not the verified staged tree"+
				detailInspect(stageStagedErr),
				existingPreserved(entry.Dest), existingPreserved(entry.Stage))
		}
		if stage.exists {
			if err := os.RemoveAll(entry.Stage); err != nil {
				return unresolved(fmt.Sprintf("destination holds the original but verified staging tree %s could not be removed: %v",
					entry.Stage, err), existingPreserved(entry.Dest), existingPreserved(entry.Stage))
			}
		}
		action.Action = RecoveryKeptOriginal
		if stage.exists {
			action.Detail = "original tree is in place; removed verified staging tree"
		} else {
			action.Detail = "original tree is in place"
		}
		recoveryCheckpoint("original-kept")
		return action, false, true
	}

	// The destination is absent. Restore only a backup whose identity and
	// content still match the recorded original, and only when the path is
	// vacant.
	if !dest.exists {
		if !backupOriginal {
			reason := "destination is absent and no verified original backup is available"
			if backup.exists && backupOriginalErr != nil {
				reason += detailInspect(backupOriginalErr)
			} else if backup.exists {
				reason += " (backup identity does not match the recorded original)"
			}
			return unresolved(reason,
				existingPreserved(entry.Backup), existingPreserved(entry.Stage))
		}
		if err := storage.PublishDirIfAbsent(entry.Backup, entry.Dest); err != nil {
			return unresolved(fmt.Sprintf("restore verified original to %s: %v", entry.Dest, err),
				existingPreserved(entry.Backup), existingPreserved(entry.Stage))
		}
		restored, restoredErr := matchRecoveryTree(entry.Dest, true, entry.Original)
		if !restored {
			return unresolved("restored original could not be verified at the destination"+
				detailInspect(restoredErr), entry.Dest, existingPreserved(entry.Stage))
		}
		if err := j.syncDir(filepath.Dir(entry.Dest)); err != nil {
			return unresolved(fmt.Sprintf("sync restored original: %v", err), entry.Dest, existingPreserved(entry.Stage))
		}
		recoveryCheckpoint("restored")
		if stage.exists {
			if !stageStaged {
				return unresolved("original was restored, but the leftover staging path is not the verified staged tree"+
					detailInspect(stageStagedErr), entry.Dest, existingPreserved(entry.Stage))
			}
			if err := os.RemoveAll(entry.Stage); err != nil {
				return unresolved(fmt.Sprintf("original was restored, but verified staging tree %s could not be removed: %v",
					entry.Stage, err), entry.Dest, existingPreserved(entry.Stage))
			}
		}
		action.Action = RecoveryRestoredOriginal
		action.Detail = "destination was absent; restored the verified original tree"
		return action, false, true
	}

	// The destination exists but matches neither recorded tree. Never guess,
	// overwrite, or delete any candidate.
	return unresolved("destination exists but matches neither the recorded original nor the staged tree"+
		detailInspect(destOriginalErr, destStagedErr),
		existingPreserved(entry.Dest), existingPreserved(entry.Backup), existingPreserved(entry.Stage))
}

// recoveryPathState is a non-following look at one journal path.
type recoveryPathState struct {
	exists bool
	err    error
}

func inspectRecoveryPath(path string) recoveryPathState {
	_, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return recoveryPathState{}
	}
	if err != nil {
		return recoveryPathState{err: err}
	}
	return recoveryPathState{exists: true}
}

func existingPreserved(path string) string {
	if _, err := os.Lstat(path); err == nil {
		return path
	}
	return ""
}

func matchRecoveryTree(path string, exists bool, want treeIdentity) (bool, error) {
	if !exists {
		return false, nil
	}
	got, err := identifyTree(path)
	if err != nil {
		return false, fmt.Errorf("%s: %w", path, err)
	}
	return got.equal(want), nil
}

func validateRecoveryEntry(entry recoveryEntry) error {
	if strings.TrimSpace(entry.ID) == "" {
		return errors.New("missing record id")
	}
	pathsToCheck := []struct {
		name string
		path string
	}{
		{"destination", entry.Dest},
		{"backup", entry.Backup},
		{"stage", entry.Stage},
	}
	for _, item := range pathsToCheck {
		if item.path == "" {
			return fmt.Errorf("missing %s path", item.name)
		}
		if !filepath.IsAbs(item.path) || filepath.Clean(item.path) != item.path {
			return fmt.Errorf("%s path %q is not a clean absolute path", item.name, item.path)
		}
	}
	parent := filepath.Dir(entry.Dest)
	if parent == entry.Dest {
		return errors.New("destination must not be a filesystem root")
	}
	if filepath.Base(entry.Dest) == "." || filepath.Base(entry.Dest) == ".." {
		return errors.New("destination must name a directory")
	}
	if filepath.Dir(entry.Backup) != parent || filepath.Dir(entry.Stage) != parent {
		return errors.New("destination, backup and stage must share one parent directory")
	}
	if !strings.HasPrefix(filepath.Base(entry.Backup), replacementBackupPrefix) {
		return fmt.Errorf("backup path %q is not a lantern replacement path", entry.Backup)
	}
	if !strings.HasPrefix(filepath.Base(entry.Stage), replacementStagePrefix) {
		return fmt.Errorf("stage path %q is not a lantern staging path", entry.Stage)
	}
	if entry.Dest == entry.Backup || entry.Dest == entry.Stage || entry.Backup == entry.Stage {
		return errors.New("destination, backup and stage paths must be distinct")
	}
	if len(entry.Roots) == 0 {
		return errors.New("record has no writable roots")
	}
	for _, root := range entry.Roots {
		if root == "" || !filepath.IsAbs(root) || filepath.Clean(root) != root {
			return fmt.Errorf("recorded root %q is not a clean absolute path", root)
		}
	}
	if !entry.Original.valid() || !entry.Staged.valid() {
		return errors.New("record is missing a tree identity")
	}
	if entry.Original.equal(entry.Staged) {
		return errors.New("original and staged tree identities are identical")
	}
	return nil
}

func validateRecoveryPaths(entry recoveryEntry, allowedRoots []string) error {
	parent := filepath.Dir(entry.Dest)
	fi, err := os.Lstat(parent)
	if err != nil {
		return fmt.Errorf("destination parent %s is unavailable: %w", parent, err)
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		return fmt.Errorf("destination parent %s is not a real directory", parent)
	}
	canonicalParent, err := filepath.EvalSymlinks(parent)
	if err != nil {
		return fmt.Errorf("resolve destination parent %s: %w", parent, err)
	}
	recorded, err := canonicalRecoveryRoots(entry.Roots)
	if err != nil {
		return fmt.Errorf("resolve recorded roots: %w", err)
	}
	if !withinAnyRoot(canonicalParent, recorded) {
		return fmt.Errorf("destination parent %s is outside the recorded writable roots", parent)
	}
	if len(allowedRoots) > 0 && !withinAnyRoot(canonicalParent, allowedRoots) {
		return fmt.Errorf("destination parent %s is outside the currently configured writable roots", parent)
	}
	return nil
}

func canonicalRecoveryRoots(roots []string) ([]string, error) {
	out := make([]string, 0, len(roots))
	for _, root := range roots {
		if strings.TrimSpace(root) == "" {
			continue
		}
		abs, err := filepath.Abs(root)
		if err != nil {
			return nil, fmt.Errorf("resolve root %q: %w", root, err)
		}
		if resolved, err := filepath.EvalSymlinks(abs); err == nil {
			abs = resolved
		}
		out = append(out, filepath.Clean(abs))
	}
	return out, nil
}

func withinAnyRoot(path string, roots []string) bool {
	for _, root := range roots {
		if paths.Within(path, root) {
			return true
		}
	}
	return false
}

// normalizeRecoveryRoots turns a write policy's roots into the clean absolute
// paths stored with a journal record.
func normalizeRecoveryRoots(roots []string) ([]string, error) {
	out := make([]string, 0, len(roots))
	seen := make(map[string]bool, len(roots))
	for _, root := range roots {
		if strings.TrimSpace(root) == "" {
			continue
		}
		abs, err := filepath.Abs(root)
		if err != nil {
			return nil, fmt.Errorf("resolve writable root %q: %w", root, err)
		}
		abs = filepath.Clean(abs)
		if seen[abs] {
			continue
		}
		seen[abs] = true
		out = append(out, abs)
	}
	if len(out) == 0 {
		return nil, errors.New("directory replacement needs at least one writable root")
	}
	return out, nil
}

// requireTreeIdentity verifies that path still holds the recorded tree.
func requireTreeIdentity(path string, want treeIdentity) error {
	got, err := identifyTree(path)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	if !got.equal(want) {
		return fmt.Errorf("%s no longer matches its recorded identity", path)
	}
	return nil
}

func sameRecoveryPath(a, b string) bool {
	if a == b {
		return true
	}
	if filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	return paths.Within(a, b) || paths.Within(b, a)
}

func checkRecoveryMember(f *os.File, before os.FileInfo) error {
	now, err := f.Stat()
	if err != nil {
		return err
	}
	if !os.SameFile(before, now) || before.Mode() != now.Mode() || before.Size() != now.Size() || !before.ModTime().Equal(now.ModTime()) {
		return errors.New("recovery member changed")
	}
	return nil
}

// identifyTree captures the persistent identity and complete content digest
// of the directory at root. Symlinks inside the tree are recorded as links and
// never followed.
func identifyTree(root string) (treeIdentity, error) {
	lfi, err := os.Lstat(root)
	if err != nil {
		return treeIdentity{}, err
	}
	if lfi.Mode()&os.ModeSymlink != 0 || !lfi.IsDir() {
		return treeIdentity{}, errors.New("not a real directory")
	}
	f, err := os.Open(root)
	if err != nil {
		return treeIdentity{}, err
	}
	defer f.Close()
	hfi, err := f.Stat()
	if err != nil {
		return treeIdentity{}, err
	}
	if !hfi.IsDir() || !os.SameFile(lfi, hfi) {
		return treeIdentity{}, errors.New("directory changed while it was inspected")
	}
	objectID, err := objectIDFromFile(f)
	if err != nil {
		return treeIdentity{}, fmt.Errorf("filesystem identity: %w", err)
	}
	digest, entries, bytes, err := treeDigest(root)
	if err != nil {
		return treeIdentity{}, err
	}
	return treeIdentity{ObjectID: objectID, Digest: digest, Entries: entries, Bytes: bytes}, nil
}

func treeDigest(root string) (string, int, int64, error) {
	h := sha256.New()
	entries := 0
	var total int64
	// Hash independent files concurrently but serialize the exact v1
	// digest stream in walk order. Bound both handles and queued metadata.
	type item struct {
		path string
		info os.FileInfo
		sum  []byte
		n    int64
		err  error
	}
	batch := make([]item, 0, 64)
	appendEntry := func(it item) error {
		path, fi := it.path, it.info
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		mode := fi.Mode()
		var kind byte = 'o'
		switch {
		case mode.IsDir():
			kind = 'd'
		case mode&os.ModeSymlink != 0:
			kind = 'l'
		case mode.IsRegular():
			kind = 'f'
		}
		writeDigestBytes(h, []byte{kind})
		writeDigestString(h, rel)
		var perm [4]byte
		binary.BigEndian.PutUint32(perm[:], uint32(mode.Perm()))
		if _, err := h.Write(perm[:]); err != nil {
			return err
		}
		if kind == 'f' || kind == 'l' {
			entries++
		} else if kind == 'd' && rel != "." {
			entries++
		}
		switch kind {
		case 'f':
			if it.err != nil {
				return it.err
			}
			n := it.n
			writeDigestBytes(h, it.sum)
			var size [8]byte
			binary.BigEndian.PutUint64(size[:], uint64(n))
			if _, err := h.Write(size[:]); err != nil {
				return err
			}
			total += n
		case 'l':
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			writeDigestString(h, target)
		case 'o':
			writeDigestString(h, mode.String())
		}
		return nil
	}
	flush := func() error {
		workers := min(len(batch), runtime.GOMAXPROCS(0), 8)
		var wg sync.WaitGroup
		for i := range workers {
			wg.Go(func() {
				var scratch []byte
				for j := i; j < len(batch); j += workers {
					it := &batch[j]
					if !it.info.Mode().IsRegular() {
						continue
					}
					f, e := os.Open(it.path)
					if e != nil {
						it.err = e
						return
					}
					if e = checkRecoveryMember(f, it.info); e != nil {
						it.err = errors.Join(e, f.Close())
						return
					}
					if scratch == nil {
						scratch = make([]byte, 64<<10)
					}
					h := sha256.New()
					it.n, it.err = io.CopyBuffer(h, struct{ io.Reader }{f}, scratch)
					it.err = errors.Join(it.err, checkRecoveryMember(f, it.info), f.Close())
					it.sum = h.Sum(nil)
				}
			})
		}
		wg.Wait()
		for _, it := range batch {
			if err := appendEntry(it); err != nil {
				return err
			}
		}
		batch = batch[:0]
		return nil
	}
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		// Force Windows to capture the file ID before queueing the path.
		if fi.Mode().IsRegular() && !os.SameFile(fi, fi) {
			return errors.New("recovery member identity unavailable")
		}
		batch = append(batch, item{path: path, info: fi})
		if len(batch) == cap(batch) {
			return flush()
		}
		return nil
	})
	if err == nil {
		err = flush()
	}
	if err != nil {
		return "", 0, 0, fmt.Errorf("hash directory tree %s: %w", root, err)
	}
	return hex.EncodeToString(h.Sum(nil)), entries, total, nil
}

func writeDigestString(h io.Writer, s string) {
	writeDigestBytes(h, []byte(s))
}

func writeDigestBytes(h io.Writer, b []byte) {
	var size [8]byte
	binary.BigEndian.PutUint64(size[:], uint64(len(b)))
	_, _ = h.Write(size[:])
	_, _ = h.Write(b)
}

// recoveryCheckpoint is a test hook for interrupting recovery itself between
// its durable steps. Nothing sets it in production.
var recoveryCheckpoint = func(string) {}

// recoveryIDSeq keeps record IDs unique even if two records are created within
// the same clock tick.
var recoveryIDSeq atomic.Uint64

// replacementMu serializes directory replacement publication and recovery in
// this process so two replacements cannot interleave their two renames.
var replacementMu sync.Mutex
