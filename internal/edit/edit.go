// Package edit is Gravity's transactional edit engine (PRD §10). An edit fails
// on a file not read this session (EDIT-1), on a file that changed since it was
// read (EDIT-2), and on a target that is not an exact unique match unless
// AllowMultiple is set (EDIT-3). A successful edit is written atomically —
// temp file, fsync, rename (EDIT-4).
package edit

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/lprhodes/gravity/internal/errs"
	"github.com/lprhodes/gravity/internal/workspace"
)

func hashContent(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// Tracker records which files were read this session and their hash at read time
// (EDIT-1, EDIT-2).
type Tracker struct {
	hashes map[string]string
}

// NewTracker returns an empty tracker.
func NewTracker() *Tracker { return &Tracker{hashes: map[string]string{}} }

// Record notes a file's content as the last-read state.
func (t *Tracker) Record(path string, content []byte) { t.hashes[path] = hashContent(content) }

// WasRead reports whether the file was read this session.
func (t *Tracker) WasRead(path string) bool { _, ok := t.hashes[path]; return ok }

// Matches reports whether content still equals what was last read.
func (t *Tracker) Matches(path string, content []byte) bool {
	h, ok := t.hashes[path]
	return ok && h == hashContent(content)
}

// Edit is one replacement in the `edit` dialect (EDIT-3, EDIT-5).
type Edit struct {
	Target        string
	Replacement   string
	AllowMultiple bool
}

// ApplyEdits applies edits to content in order, enforcing exact unique match
// (EDIT-3). A target that is missing, or matches more than once without
// AllowMultiple, fails with EDIT_TARGET_NOT_UNIQUE and the count.
func ApplyEdits(content string, edits []Edit) (string, error) {
	for i, e := range edits {
		if e.Target == "" {
			return "", errs.New(errs.ReasonEditTargetNotUnique, "an edit has an empty target",
				map[string]string{"edit": strconv.Itoa(i)})
		}
		n := strings.Count(content, e.Target)
		if n == 0 {
			return "", errs.New(errs.ReasonEditTargetNotUnique, "edit target not found",
				map[string]string{"edit": strconv.Itoa(i), "count": "0"})
		}
		if n > 1 && !e.AllowMultiple {
			return "", errs.New(errs.ReasonEditTargetNotUnique, "edit target matched more than once",
				map[string]string{"edit": strconv.Itoa(i), "count": strconv.Itoa(n)})
		}
		if e.AllowMultiple {
			content = strings.ReplaceAll(content, e.Target, e.Replacement)
		} else {
			content = strings.Replace(content, e.Target, e.Replacement, 1)
		}
	}
	return content, nil
}

// Engine applies edits to files under a workspace, with the read/stale/atomic
// guarantees of §10.
type Engine struct {
	ws      *workspace.Workspace
	tracker *Tracker
}

// NewEngine builds an engine.
func NewEngine(ws *workspace.Workspace, t *Tracker) *Engine {
	if t == nil {
		t = NewTracker()
	}
	return &Engine{ws: ws, tracker: t}
}

// Read reads a file and records it so later edits are allowed (EDIT-1). It
// refuses a non-regular or over-ceiling file, which cannot be edited whole.
func (e *Engine) Read(path string) ([]byte, error) {
	real, fi, err := e.ws.StatRegular(path)
	if err != nil {
		return nil, err
	}
	if fi.Size() > e.ws.Max() {
		return nil, errs.New(errs.ReasonFileTooLarge, "file too large to read whole: "+path,
			map[string]string{"path": path})
	}
	b, err := os.ReadFile(real)
	if err != nil {
		return nil, err
	}
	e.tracker.Record(path, b)
	return b, nil
}

// Apply applies edits to a file, enforcing EDIT-1/2/3/4.
func (e *Engine) Apply(path string, edits []Edit) error {
	real, fi, err := e.ws.StatRegular(path)
	if err != nil {
		return err
	}
	if fi.Size() > e.ws.Max() {
		return errs.New(errs.ReasonFileTooLarge, "file too large to edit whole: "+path,
			map[string]string{"path": path})
	}
	if !e.tracker.WasRead(path) {
		return errs.New(errs.ReasonEditReadBeforeWrite, "file was not read this session: "+path,
			map[string]string{"path": path})
	}
	cur, err := os.ReadFile(real)
	if err != nil {
		return err
	}
	if !e.tracker.Matches(path, cur) {
		return errs.New(errs.ReasonEditStaleRead, "file changed since it was read: "+path,
			map[string]string{"path": path})
	}
	next, err := ApplyEdits(string(cur), edits)
	if err != nil {
		return err
	}
	if err := atomicWrite(real, []byte(next)); err != nil {
		return err
	}
	e.tracker.Record(path, []byte(next)) // the written content is the new known state
	return nil
}

// atomicWrite writes data to path atomically (EDIT-4): a temp file in the same
// directory, fsync, then rename, preserving the existing mode.
func atomicWrite(path string, data []byte) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, ".gty-*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if fi, err := os.Stat(path); err == nil {
		os.Chmod(tmp, fi.Mode().Perm())
	}
	return os.Rename(tmp, path)
}
