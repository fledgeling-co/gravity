// Package session is Gravity's durable record of a run (PRD SESS-1): a directory
// holding an append-only JSONL event log, with artifacts, file snapshots and the
// plan alongside. The log is the record; full-text search (SESS-4) and the
// working view are rebuilt from it.
//
// One writer holds a session at a time (SESS-5): Create and a writable Open take
// an exclusive lock; a second process attaches read-only instead of corrupting
// the log. The log and its meta carry a schema version (SESS-6): an older schema
// is migrated forward, a newer one is refused with SCHEMA_TOO_NEW rather than
// misread.
package session

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/fledgeling-co/gravity/internal/errs"
	"github.com/fledgeling-co/gravity/internal/redact"
)

// SchemaVersion is the current session-log schema (SESS-6, SESS-8).
// Schema v2 adds title, git_branch, archived, settled, and snoozed_until to meta.json.
const SchemaVersion = 2

// EventType names a kind of event on the log (LOOP-2 records observations here).
type EventType string

const (
	EventSessionStart EventType = "session_start"
	EventUserTurn     EventType = "user_turn"
	EventModelDelta   EventType = "model_delta"
	EventToolCall     EventType = "tool_call"
	EventToolResult   EventType = "tool_result"
	EventPlanUpdate   EventType = "plan_update"
	EventTopicUpdate  EventType = "topic_update"
	EventUsage        EventType = "usage"
	EventOutcome      EventType = "outcome"
	EventMigration    EventType = "migration"
	EventCompaction   EventType = "compaction"
	EventModelRetry   EventType = "model_retry" // one retry of a model call (MODEL-8)
)

// Event is one line of the JSONL log.
type Event struct {
	Seq  int            `json:"seq"`
	Type EventType      `json:"type"`
	Turn int            `json:"turn"`
	Time time.Time      `json:"ts"`
	Data map[string]any `json:"data,omitempty"`
}

// Meta is the durable per-session metadata stored in meta.json (SESS-6, SESS-8).
type Meta struct {
	ID           string    `json:"id"`
	Schema       int       `json:"schema"`
	Title        string    `json:"title,omitempty"`
	GitBranch    string    `json:"git_branch,omitempty"`
	Archived     bool      `json:"archived,omitempty"`
	Settled      bool      `json:"settled,omitempty"`
	SnoozedUntil time.Time `json:"snoozed_until,omitzero"`
}

// meta aliases Meta for internal callers.
type meta = Meta

// Session is an open session directory.
type Session struct {
	ID       string
	Dir      string
	ReadOnly bool
	// Redactor, when set, scrubs every string in an event before it is written
	// (SEC-2): API keys, the values of named environment variables, and the values
	// in the workspace's secret files (WS-6).
	Redactor Redactor

	mu   sync.Mutex
	meta Meta
	log  *os.File
	lock *os.File
	seq  int
	now  func() time.Time
}

// DefaultRoot is the sessions root: $XDG_STATE_HOME/gravity/sessions or
// ~/.local/state/gravity/sessions (SESS-1).
func DefaultRoot() string {
	if x := os.Getenv("XDG_STATE_HOME"); x != "" {
		return filepath.Join(x, "gravity", "sessions")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "state", "gravity", "sessions")
}

const (
	logName       = "events.jsonl"
	metaName      = "meta.json"
	lockName      = "lock"
	artifactsName = "artifacts"
)

// validSessionID rejects empty, dot-prefixed, path-traversal, or control-char
// session IDs so session operations can never escape the sessions root.
func validSessionID(id string) error {
	if id == "" || len(id) > 128 {
		return fmt.Errorf("invalid session id %q", id)
	}
	if id == "." || id == ".." || strings.HasPrefix(id, ".") {
		return fmt.Errorf("invalid session id %q", id)
	}
	if strings.ContainsAny(id, `/\`) || filepath.Base(id) != id {
		return fmt.Errorf("invalid session id %q", id)
	}
	for _, r := range id {
		if r < 0x20 || (r >= 0x7f && r <= 0x9f) {
			return fmt.Errorf("invalid session id %q", id)
		}
	}
	return nil
}

// Create makes a new session directory and takes the writer lock (SESS-5).
// It refuses to overwrite an existing session directory.
func Create(root, id string) (*Session, error) {
	if err := validSessionID(id); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, err
	}
	dir := filepath.Join(root, id)
	if err := os.Mkdir(dir, 0o700); err != nil {
		if os.IsExist(err) {
			return nil, fmt.Errorf("session %q already exists: %w", id, os.ErrExist)
		}
		return nil, err
	}
	// Tighten the mode regardless of process umask: the event log holds prompts
	// and tool output and must stay user-only (SEC-1).
	if err := os.Chmod(dir, 0o700); err != nil {
		_ = os.RemoveAll(dir)
		return nil, err
	}
	m := Meta{ID: id, Schema: SchemaVersion}
	s := &Session{ID: id, Dir: dir, meta: m, now: time.Now}
	locked, err := s.acquireLock()
	if err != nil {
		_ = os.RemoveAll(dir)
		return nil, err
	}
	if !locked {
		_ = os.RemoveAll(dir)
		return nil, errs.New(errs.ReasonSessionLocked, "another process holds this session",
			map[string]string{"session": id})
	}
	if err := writeMeta(dir, m); err != nil {
		_ = s.Close()
		_ = os.RemoveAll(dir)
		return nil, err
	}
	if err := s.openLog(); err != nil {
		_ = s.Close()
		_ = os.RemoveAll(dir)
		return nil, err
	}
	if err := s.Append(Event{Type: EventSessionStart, Data: map[string]any{"schema": SchemaVersion}}); err != nil {
		_ = s.Close()
		_ = os.RemoveAll(dir)
		return nil, err
	}
	return s, nil
}

// Open attaches to an existing session. It takes the lock before any mutation,
// migrates an older schema forward (when writable), repairs any crash-torn
// trailing JSONL fragment before opening O_APPEND, and refuses a newer schema
// (SESS-5/6). If the writer lock is held, it attaches read-only.
func Open(root, id string) (*Session, error) {
	if err := validSessionID(id); err != nil {
		return nil, err
	}
	dir := filepath.Join(root, id)
	m, err := readMeta(dir)
	if err != nil {
		return nil, err
	}
	if m.Schema > SchemaVersion {
		return nil, errs.New(errs.ReasonSchemaTooNew,
			fmt.Sprintf("session %s was written by schema %d; this build understands %d", id, m.Schema, SchemaVersion),
			map[string]string{"session": id, "found": strconv.Itoa(m.Schema), "supported": strconv.Itoa(SchemaVersion)})
	}
	s := &Session{ID: id, Dir: dir, meta: m, now: time.Now}
	locked, err := s.acquireLock()
	if err != nil {
		return nil, err
	}
	s.ReadOnly = !locked
	if !s.ReadOnly {
		migratedFrom := 0
		if m.Schema < SchemaVersion {
			migratedFrom = m.Schema
			if err := applyMigrations(dir, m.Schema, SchemaVersion, migrations); err != nil {
				_ = s.Close()
				return nil, err
			}
			if updated, rerr := readMeta(dir); rerr == nil {
				m = updated
			}
			m.ID = id
			m.Schema = SchemaVersion
			if err := writeMeta(dir, m); err != nil {
				_ = s.Close()
				return nil, err
			}
			s.meta = m
		}
		// Truncate any crash-torn trailing JSONL line before O_APPEND writes so the
		// next event is never glued onto a partial fragment and seq stays contiguous.
		if err := s.repairTornTail(); err != nil {
			_ = s.Close()
			return nil, err
		}
		if err := s.openLog(); err != nil {
			_ = s.Close()
			return nil, err
		}
		s.seq = s.countEvents()
		if migratedFrom > 0 {
			if err := s.Append(Event{
				Type: EventMigration,
				Data: map[string]any{"from": migratedFrom, "to": SchemaVersion},
			}); err != nil {
				_ = s.Close()
				return nil, err
			}
		}
	} else {
		s.seq = s.countEvents()
	}
	return s, nil
}

// Meta returns a snapshot of the session's metadata (SESS-8).
func (s *Session) Meta() Meta {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.meta
}

// Title returns the session's persisted title, or "" if unset (SESS-8).
func (s *Session) Title() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.meta.Title
}

// GitBranch returns the session's persisted git branch, or "" if unset (SESS-8).
func (s *Session) GitBranch() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.meta.GitBranch
}

// Archived reports whether the session is archived (SESS-8, SESS-10).
func (s *Session) Archived() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.meta.Archived
}

// Settled reports whether the session is marked settled (SESS-8).
func (s *Session) Settled() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.meta.Settled
}

// SnoozedUntil returns the session's snooze deadline, or zero when unsnoozed (SESS-8).
func (s *Session) SnoozedUntil() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.meta.SnoozedUntil
}

// SetTitle atomically updates the session title in meta.json after sanitizing
// control/ANSI sequences and scrubbing secrets (SESS-8, SEC-2, SEC-3).
func (s *Session) SetTitle(title string) error {
	return s.updateMeta(func(m *Meta) {
		m.Title = SanitizeWindowTitle(scrubText(s.Redactor, title))
	})
}

// Rename is an alias for SetTitle (SESS-8).
func (s *Session) Rename(title string) error {
	return s.SetTitle(title)
}

// EnsureAutoTitle derives and persists a title from firstPrompt when the session
// does not already have one (SESS-8).
func (s *Session) EnsureAutoTitle(firstPrompt string) error {
	s.mu.Lock()
	hasTitle := s.meta.Title != ""
	s.mu.Unlock()
	if hasTitle {
		return nil
	}
	auto := AutoTitle(scrubText(s.Redactor, firstPrompt))
	if auto == "" {
		return nil
	}
	return s.SetTitle(auto)
}

// SetGitBranch atomically updates the session's recorded git branch in meta.json (SESS-8).
func (s *Session) SetGitBranch(branch string) error {
	return s.updateMeta(func(m *Meta) {
		m.GitBranch = SanitizeWindowTitle(scrubText(s.Redactor, branch))
	})
}

// SetArchived atomically updates the session's archived flag in meta.json (SESS-8, SESS-10).
func (s *Session) SetArchived(archived bool) error {
	return s.updateMeta(func(m *Meta) {
		m.Archived = archived
	})
}

// SetSettled atomically updates the session's settled flag in meta.json (SESS-8).
func (s *Session) SetSettled(settled bool) error {
	return s.updateMeta(func(m *Meta) {
		m.Settled = settled
	})
}

// SetSnoozed atomically updates the session's snooze deadline in meta.json (SESS-8).
// A zero time clears the snooze.
func (s *Session) SetSnoozed(until time.Time) error {
	return s.updateMeta(func(m *Meta) {
		if until.IsZero() {
			m.SnoozedUntil = time.Time{}
		} else {
			m.SnoozedUntil = until.UTC()
		}
	})
}

func (s *Session) updateMeta(fn func(*Meta)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ReadOnly {
		return errs.New(errs.ReasonSessionReadOnly, "this session is attached read-only",
			map[string]string{"session": s.ID})
	}
	next := s.meta
	next.ID = s.ID
	if next.Schema < SchemaVersion {
		next.Schema = SchemaVersion
	}
	fn(&next)
	if err := writeMeta(s.Dir, next); err != nil {
		return err
	}
	s.meta = next
	return nil
}

// Rename opens the named session as writer, updates its title atomically, and closes it (SESS-8).
func Rename(root, id, title string) error {
	s, err := Open(root, id)
	if err != nil {
		return err
	}
	defer s.Close()
	if s.ReadOnly {
		return errs.New(errs.ReasonSessionLocked, "another process holds this session",
			map[string]string{"session": id})
	}
	return s.SetTitle(title)
}

// SetArchived opens the named session as writer, updates its archived state atomically, and closes it (SESS-10).
func SetArchived(root, id string, archived bool) error {
	s, err := Open(root, id)
	if err != nil {
		return err
	}
	defer s.Close()
	if s.ReadOnly {
		return errs.New(errs.ReasonSessionLocked, "another process holds this session",
			map[string]string{"session": id})
	}
	return s.SetArchived(archived)
}

// SetSettled opens the named session as writer, updates its settled state atomically, and closes it (SESS-8).
func SetSettled(root, id string, settled bool) error {
	s, err := Open(root, id)
	if err != nil {
		return err
	}
	defer s.Close()
	if s.ReadOnly {
		return errs.New(errs.ReasonSessionLocked, "another process holds this session",
			map[string]string{"session": id})
	}
	return s.SetSettled(settled)
}

// SetSnoozed opens the named session as writer, updates its snooze deadline atomically, and closes it (SESS-8).
func SetSnoozed(root, id string, until time.Time) error {
	s, err := Open(root, id)
	if err != nil {
		return err
	}
	defer s.Close()
	if s.ReadOnly {
		return errs.New(errs.ReasonSessionLocked, "another process holds this session",
			map[string]string{"session": id})
	}
	return s.SetSnoozed(until)
}

// Delete removes a session directory after verifying id safety, refusing symlinks,
// and confirming no live writer holds its flock (SESS-10, SESS-5).
func Delete(root, id string) error {
	if err := validSessionID(id); err != nil {
		return err
	}
	dir := filepath.Join(root, id)
	fi, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		return fmt.Errorf("session %q is not a valid session directory", id)
	}
	lockFile, err := os.OpenFile(filepath.Join(dir, lockName), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	if err := syscall.Flock(int(lockFile.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = lockFile.Close()
		if err == syscall.EWOULDBLOCK {
			return errs.New(errs.ReasonSessionLocked, "cannot delete a session held by a live writer",
				map[string]string{"session": id})
		}
		return err
	}
	defer func() {
		_ = syscall.Flock(int(lockFile.Fd()), syscall.LOCK_UN)
		_ = lockFile.Close()
	}()
	return os.RemoveAll(dir)
}

func (s *Session) acquireLock() (bool, error) {
	f, err := os.OpenFile(filepath.Join(s.Dir, lockName), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return false, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if err == syscall.EWOULDBLOCK {
			return false, nil
		}
		return false, err
	}
	s.lock = f
	return true, nil
}

func (s *Session) openLog() error {
	f, err := os.OpenFile(filepath.Join(s.Dir, logName), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	s.log = f
	return nil
}

// Append writes one event to the log (SESS-5: only a writer may append).
func (s *Session) Append(ev Event) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ReadOnly || s.log == nil {
		return errs.New(errs.ReasonSessionReadOnly, "this session is attached read-only",
			map[string]string{"session": s.ID})
	}
	// SEC-2: always scrub default secret shapes (plus any configured Redactor)
	// before an event reaches disk.
	ev.Data = redactMap(layeredRedactor{extra: s.Redactor}, ev.Data)
	s.seq++
	ev.Seq = s.seq
	if ev.Time.IsZero() {
		ev.Time = s.now().UTC()
	}
	b, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	if _, err := s.log.Write(append(b, '\n')); err != nil {
		return err
	}
	return nil
}

// Events reads the whole log in order (SESS-2 resume rebuilds the view from it).
// A crash-torn incomplete trailing line at EOF is tolerated so earlier valid
// events remain recoverable; corruption before the last line still returns an error.
func (s *Session) Events() ([]Event, error) {
	return readEventsFile(filepath.Join(s.Dir, logName))
}

func readEventsFile(path string) ([]Event, error) {
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	defer f.Close()
	var lines [][]byte
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	for sc.Scan() {
		raw := sc.Bytes()
		if len(raw) == 0 {
			continue
		}
		cp := make([]byte, len(raw))
		copy(cp, raw)
		lines = append(lines, cp)
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	out := make([]Event, 0, len(lines))
	for i, line := range lines {
		var ev Event
		if err := json.Unmarshal(line, &ev); err != nil {
			if i == len(lines)-1 {
				break // recover valid prefix when a crash tore the final line
			}
			return nil, err
		}
		out = append(out, ev)
	}
	return out, nil
}

// repairTornTail truncates a crash-torn incomplete trailing JSONL fragment
// under the writer lock so subsequent O_APPEND writes start on a clean line.
func (s *Session) repairTornTail() error {
	p := filepath.Join(s.Dir, logName)
	data, err := os.ReadFile(p)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if len(data) == 0 {
		return nil
	}
	var validEnd int
	pos := 0
	for pos < len(data) {
		nl := pos
		for nl < len(data) && data[nl] != '\n' {
			nl++
		}
		hasNL := nl < len(data)
		line := data[pos:nl]
		if len(line) == 0 {
			if hasNL {
				validEnd = nl + 1
				pos = nl + 1
				continue
			}
			break
		}
		var ev Event
		if json.Unmarshal(line, &ev) != nil {
			// Only truncate if this bad fragment is the trailing line.
			if !hasNL || nl+1 >= len(data) {
				return os.Truncate(p, int64(validEnd))
			}
			return nil
		}
		if hasNL {
			validEnd = nl + 1
			pos = nl + 1
		} else {
			// Valid JSON missing trailing newline: append one so O_APPEND stays clean.
			f, oerr := os.OpenFile(p, os.O_WRONLY|os.O_APPEND, 0o600)
			if oerr != nil {
				return oerr
			}
			_, werr := f.Write([]byte{'\n'})
			cerr := f.Close()
			if werr != nil {
				return werr
			}
			return cerr
		}
	}
	return nil
}

func (s *Session) countEvents() int {
	evs, _ := s.Events()
	n := 0
	for _, e := range evs {
		if e.Seq > n {
			n = e.Seq
		}
	}
	return n
}

// Close releases the log and the lock.
func (s *Session) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var err error
	if s.log != nil {
		err = s.log.Close()
		s.log = nil
	}
	if s.lock != nil {
		syscall.Flock(int(s.lock.Fd()), syscall.LOCK_UN)
		s.lock.Close()
		s.lock = nil
	}
	return err
}

func writeMeta(dir string, m Meta) error {
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(dir, metaName), b, 0o600)
}

// writeFileAtomic writes data to a sibling temp file, fsyncs it, and renames it
// into place so a crash mid-write never leaves a truncated file.
func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() { _ = os.Remove(tmpName) }
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		cleanup()
		return err
	}
	return nil
}

func readMeta(dir string) (Meta, error) {
	var m Meta
	b, err := os.ReadFile(filepath.Join(dir, metaName))
	if err != nil {
		return m, err
	}
	return m, json.Unmarshal(b, &m)
}

// Redactor scrubs secret values from text (SEC-2, WS-6).
type Redactor interface{ Redact(string) string }

// scrubText always applies default secret-pattern redaction on top of any
// session-specific literal redactor so default secret shapes never leak.
func scrubText(r Redactor, s string) string {
	if s == "" {
		return ""
	}
	if r != nil {
		s = r.Redact(s)
	}
	return redact.Redact(s)
}

type layeredRedactor struct {
	extra Redactor
}

func (l layeredRedactor) Redact(s string) string {
	return scrubText(l.extra, s)
}

func redactMap(r Redactor, m map[string]any) map[string]any {
	if m == nil {
		return nil
	}
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = redactAny(r, v)
	}
	return out
}

func redactAny(r Redactor, v any) any {
	out, _ := redactAnyTracked(r, v)
	return out
}

func redactAnyTracked(r Redactor, v any) (any, bool) {
	switch t := v.(type) {
	case string:
		red := r.Redact(t)
		return red, red != t
	case map[string]any:
		if t == nil {
			return t, false
		}
		out := make(map[string]any, len(t))
		changed := false
		for k, val := range t {
			rv, c := redactAnyTracked(r, val)
			out[k] = rv
			if c {
				changed = true
			}
		}
		return out, changed
	case map[string]string:
		if t == nil {
			return t, false
		}
		out := make(map[string]string, len(t))
		changed := false
		for k, val := range t {
			rv := r.Redact(val)
			out[k] = rv
			if rv != val {
				changed = true
			}
		}
		return out, changed
	case []any:
		if t == nil {
			return t, false
		}
		out := make([]any, len(t))
		changed := false
		for i, x := range t {
			rv, c := redactAnyTracked(r, x)
			out[i] = rv
			if c {
				changed = true
			}
		}
		return out, changed
	case []string:
		if t == nil {
			return t, false
		}
		out := make([]string, len(t))
		changed := false
		for i, x := range t {
			rv := r.Redact(x)
			out[i] = rv
			if rv != x {
				changed = true
			}
		}
		return out, changed
	}
	return v, false
}
