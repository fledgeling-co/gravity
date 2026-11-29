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
	"sync"

	"github.com/fledgeling-co/gravity/internal/errs"
	"github.com/fledgeling-co/gravity/internal/workspace"
)

func hashContent(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// Tracker records which files were read this session and their hash at read time
// (EDIT-1, EDIT-2).
type Tracker struct {
	mu      sync.Mutex        // reads run concurrently (LOOP-2), and each notes what it read
	hashes  map[string]string // canonical path → content hash
	aliases map[string]string // raw/cleaned path spelling → canonical path
}

// NewTracker returns an empty tracker.
func NewTracker() *Tracker {
	return &Tracker{hashes: map[string]string{}, aliases: map[string]string{}}
}

// Record notes a file's content as the last-read state.
func (t *Tracker) Record(path string, content []byte) {
	h := hashContent(content)
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.hashes == nil {
		t.hashes = map[string]string{}
	}
	t.hashes[path] = h
	if t.aliases != nil {
		if canon, ok := t.aliases[filepath.Clean(path)]; ok {
			t.hashes[canon] = h
		}
	}
}

// recordCanonical records content keyed by its canonical path while remembering
// rawPath as an alias so callers querying Tracker with the relative path still
// observe the same entry.
func (t *Tracker) recordCanonical(real, rawPath string, content []byte) {
	h := hashContent(content)
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.hashes == nil {
		t.hashes = map[string]string{}
	}
	if t.aliases == nil {
		t.aliases = map[string]string{}
	}
	t.hashes[real] = h
	if rawPath != "" && rawPath != real {
		t.aliases[rawPath] = real
		if cleaned := filepath.Clean(rawPath); cleaned != real {
			t.aliases[cleaned] = real
		}
	}
}

func (t *Tracker) lookupLocked(path string) (string, bool) {
	if h, ok := t.hashes[path]; ok {
		return h, true
	}
	if t.aliases != nil {
		if canon, ok := t.aliases[path]; ok {
			if h, ok2 := t.hashes[canon]; ok2 {
				return h, true
			}
		}
		if canon, ok := t.aliases[filepath.Clean(path)]; ok {
			if h, ok2 := t.hashes[canon]; ok2 {
				return h, true
			}
		}
	}
	return "", false
}

// WasRead reports whether the file was read this session.
func (t *Tracker) WasRead(path string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	_, ok := t.lookupLocked(path)
	return ok
}

// Matches reports whether content still equals what was last read.
func (t *Tracker) Matches(path string, content []byte) bool {
	t.mu.Lock()
	h, ok := t.lookupLocked(path)
	t.mu.Unlock()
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

// ApplyEditsRepair applies edits climbing EDIT-6's repair ladder per edit. It
// returns the rung that resolved each edit, in order, so the tool result can say
// what happened. An edit that matches more than once (ambiguous) or not at all
// (RepairNone) fails, exactly as the strict path does.
func ApplyEditsRepair(content string, edits []Edit) (string, []Repair, error) {
	rungs := make([]Repair, 0, len(edits))
	for i, e := range edits {
		if e.Target == "" {
			return "", rungs, errs.New(errs.ReasonEditTargetNotUnique, "an edit has an empty target",
				map[string]string{"edit": strconv.Itoa(i)})
		}
		if e.AllowMultiple {
			if strings.Count(content, e.Target) == 0 {
				return "", rungs, errs.New(errs.ReasonEditTargetNotUnique, "edit target not found",
					map[string]string{"edit": strconv.Itoa(i), "count": "0"})
			}
			content = strings.ReplaceAll(content, e.Target, e.Replacement)
			rungs = append(rungs, RepairExact)
			continue
		}
		if n := strings.Count(content, e.Target); n > 1 {
			return "", rungs, errs.New(errs.ReasonEditTargetNotUnique, "edit target matched more than once",
				map[string]string{"edit": strconv.Itoa(i), "count": strconv.Itoa(n)})
		}
		start, end, rung := locate(content, e.Target)
		if rung == RepairNone {
			return "", rungs, errs.New(errs.ReasonEditTargetNotUnique, "edit target not found, even after repair",
				map[string]string{"edit": strconv.Itoa(i), "count": "0"})
		}
		content = content[:start] + e.Replacement + content[end:]
		rungs = append(rungs, rung)
	}
	return content, rungs, nil
}

// Engine applies edits to files under a workspace, with the read/stale/atomic
// guarantees of §10.
type Engine struct {
	ws      *workspace.Workspace
	MultiWS *workspace.MultiWorkspace // optional multi-dir roots (`--add-dir` / `/add-dir`, WS-7)
	tracker *Tracker
	// AutoRevertOnSyntaxError is EDIT-9: when true, an edit that introduces a
	// syntax error is rolled back to the pre-edit content and reported, rather
	// than left for the model to fix. Off by default.
	AutoRevertOnSyntaxError bool
	// Hist records a pre-edit snapshot of each file so /rewind can restore it
	// (EDIT-10); nil disables recording. Turn tags each snapshot with the current
	// conversation turn.
	Hist *History
	Turn int
}

func (e *Engine) resolve(path string) (string, error) {
	if e.MultiWS != nil {
		return e.MultiWS.Resolve(path)
	}
	return e.ws.Resolve(path)
}

func (e *Engine) statRegular(path string) (string, os.FileInfo, error) {
	if e.MultiWS != nil {
		return e.MultiWS.StatRegular(path)
	}
	return e.ws.StatRegular(path)
}

// NewEngine builds an engine.
func NewEngine(ws *workspace.Workspace, t *Tracker) *Engine {
	if t == nil {
		t = NewTracker()
	}
	return &Engine{ws: ws, tracker: t}
}

// ApplyResult reports how a gated apply resolved (EDIT-6, EDIT-7, EDIT-9).
type ApplyResult struct {
	Rungs    []Repair     // the repair rung used per edit, in order
	Syntax   SyntaxResult // the post-edit syntax-gate finding
	Reverted bool         // the write was rolled back (EDIT-9)
}

// ApplyGated applies edits with the repair ladder (EDIT-6) and runs the syntax
// gate (EDIT-7) on the result, optionally reverting (EDIT-9). It keeps EDIT-1/2/4
// exactly as Apply does. A newly-introduced syntax error does not fail the call
// unless AutoRevertOnSyntaxError is set; either way it is reported in the result,
// so the model sees the error location in the same tool result.
func (e *Engine) ApplyGated(path string, edits []Edit) (ApplyResult, error) {
	real, fi, err := e.statRegular(path)
	if err != nil {
		return ApplyResult{}, err
	}
	if fi.Size() > e.ws.Max() {
		return ApplyResult{}, errs.New(errs.ReasonFileTooLarge, "file too large to edit whole: "+path,
			map[string]string{"path": path})
	}
	if !e.tracker.WasRead(real) {
		return ApplyResult{}, errs.New(errs.ReasonEditReadBeforeWrite, "file was not read this session: "+path,
			map[string]string{"path": path})
	}
	cur, err := os.ReadFile(real)
	if err != nil {
		return ApplyResult{}, err
	}
	if !e.tracker.Matches(real, cur) {
		return ApplyResult{}, errs.New(errs.ReasonEditStaleRead, "file changed since it was read: "+path,
			map[string]string{"path": path})
	}
	// WS-4: match against the decoded text with LF line endings, then write it
	// back in the file's own encoding and line ending, so an edit never rewrites
	// a CRLF or UTF-16 file wholesale.
	text, enc, ending := workspace.Normalize(cur)
	next, rungs, err := ApplyEditsRepair(text, edits)
	if err != nil {
		return ApplyResult{Rungs: rungs}, err
	}
	syn := CheckSyntax(path, []byte(text), []byte(next))
	if syn.NewlyBroken && e.AutoRevertOnSyntaxError {
		// leave the file as it was; report the break and the revert
		return ApplyResult{Rungs: rungs, Syntax: syn, Reverted: true}, nil
	}
	out := workspace.Restore(next, enc, ending)
	if err := atomicWrite(real, out); err != nil {
		return ApplyResult{Rungs: rungs, Syntax: syn}, err
	}
	e.tracker.recordCanonical(real, path, out)
	if e.Hist != nil {
		e.Hist.Record(real, e.Turn, cur, true) // snapshot pre-edit state after write succeeds (EDIT-10)
		e.Hist.NoteWrite(real, out)
	}
	return ApplyResult{Rungs: rungs, Syntax: syn}, nil
}

// Read reads a file and records it so later edits are allowed (EDIT-1). It
// refuses a non-regular or over-ceiling file, which cannot be edited whole.
func (e *Engine) Read(path string) ([]byte, error) {
	real, fi, err := e.statRegular(path)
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
	e.tracker.recordCanonical(real, path, b)
	return b, nil
}

// Apply applies edits to a file, enforcing EDIT-1/2/3/4.
func (e *Engine) Apply(path string, edits []Edit) error {
	real, fi, err := e.statRegular(path)
	if err != nil {
		return err
	}
	if fi.Size() > e.ws.Max() {
		return errs.New(errs.ReasonFileTooLarge, "file too large to edit whole: "+path,
			map[string]string{"path": path})
	}
	if !e.tracker.WasRead(real) {
		return errs.New(errs.ReasonEditReadBeforeWrite, "file was not read this session: "+path,
			map[string]string{"path": path})
	}
	cur, err := os.ReadFile(real)
	if err != nil {
		return err
	}
	if !e.tracker.Matches(real, cur) {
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
	e.tracker.recordCanonical(real, path, []byte(next)) // the written content is the new known state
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

// Write creates a file or replaces one that was read this session (EDIT-1 for a
// replace; a new file is allowed). The write is atomic (EDIT-4). A replace of an
// existing file requires it to have been read and unchanged since (EDIT-1/2), the
// same guard Apply uses, so write_to_file cannot clobber an unseen or
// externally-changed file.
func (e *Engine) Write(path string, content []byte) error {
	real, err := e.resolve(path)
	if err != nil {
		return err
	}
	existed := false
	var pre []byte
	if fi, statErr := os.Stat(real); statErr == nil {
		if fi.IsDir() {
			return errs.New(errs.ReasonEditTargetNotUnique, "path is a directory: "+path,
				map[string]string{"path": path})
		}
		if !fi.Mode().IsRegular() {
			return errs.New(errs.ReasonEditTargetNotUnique, "path is not a regular file: "+path,
				map[string]string{"path": path})
		}
		if fi.Size() > e.ws.Max() {
			return errs.New(errs.ReasonFileTooLarge, "file too large to replace whole: "+path,
				map[string]string{"path": path})
		}
		if !e.tracker.WasRead(real) {
			return errs.New(errs.ReasonEditReadBeforeWrite, "file exists but was not read this session: "+path,
				map[string]string{"path": path})
		}
		cur, readErr := os.ReadFile(real)
		if readErr != nil {
			return readErr
		}
		if !e.tracker.Matches(real, cur) {
			return errs.New(errs.ReasonEditStaleRead, "file changed since it was read: "+path,
				map[string]string{"path": path})
		}
		existed, pre = true, cur
		// WS-4: an existing file keeps its encoding and line ending.
		_, enc, ending := workspace.Normalize(cur)
		content = workspace.Restore(strings.ReplaceAll(string(content), "\r\n", "\n"), enc, ending)
	} else if !os.IsNotExist(statErr) {
		return statErr
	}
	if err := atomicWrite(real, content); err != nil {
		return err
	}
	e.tracker.recordCanonical(real, path, content)
	if e.Hist != nil {
		e.Hist.Record(real, e.Turn, pre, existed) // snapshot pre-edit state after write succeeds (EDIT-10)
		e.Hist.NoteWrite(real, content)
	}
	return nil
}

// NoteRead records that path was read this session with the given content, so a
// later edit of it is allowed (EDIT-1) and a stale read is detected (EDIT-2).
// view_file uses this to share the edit engine's read-tracking: a file the model
// viewed is editable, and one changed on disk since is caught.
func (e *Engine) NoteRead(path string, content []byte) {
	if real, err := e.resolve(path); err == nil {
		e.tracker.recordCanonical(real, path, content)
		return
	}
	e.tracker.Record(path, content)
}
