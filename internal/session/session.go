// Package session is Gravity's durable record of a run (PRD SESS-1): a directory
// holding an append-only JSONL event log, with artifacts, file snapshots and the
// plan alongside. The log is the record; a SQLite FTS index (SESS-4) and the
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
	"sync"
	"syscall"
	"time"

	"github.com/fledgeling-co/gravity/internal/errs"
)

// SchemaVersion is the current session-log schema (SESS-6).
const SchemaVersion = 1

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

type meta struct {
	ID     string `json:"id"`
	Schema int    `json:"schema"`
}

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
	logName  = "events.jsonl"
	metaName = "meta.json"
	lockName = "lock"
)

// Create makes a new session directory and takes the writer lock (SESS-5).
func Create(root, id string) (*Session, error) {
	dir := filepath.Join(root, id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	// Tighten the mode in case the directory already existed with looser perms:
	// the event log holds prompts and tool output and must stay user-only (SEC-1).
	if err := os.Chmod(dir, 0o700); err != nil {
		return nil, err
	}
	s := &Session{ID: id, Dir: dir, now: time.Now}
	locked, err := s.acquireLock()
	if err != nil {
		return nil, err
	}
	if !locked {
		return nil, errs.New(errs.ReasonSessionLocked, "another process holds this session",
			map[string]string{"session": id})
	}
	if err := writeMeta(dir, meta{ID: id, Schema: SchemaVersion}); err != nil {
		_ = s.Close()
		return nil, err
	}
	if err := s.openLog(); err != nil {
		_ = s.Close()
		return nil, err
	}
	if err := s.Append(Event{Type: EventSessionStart, Data: map[string]any{"schema": SchemaVersion}}); err != nil {
		_ = s.Close()
		return nil, err
	}
	return s, nil
}

// Open attaches to an existing session. It takes the lock before any mutation,
// migrates an older schema forward (when writable), repairs any crash-torn
// trailing JSONL fragment before opening O_APPEND, and refuses a newer schema
// (SESS-5/6). If the writer lock is held, it attaches read-only.
func Open(root, id string) (*Session, error) {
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
	s := &Session{ID: id, Dir: dir, now: time.Now}
	locked, err := s.acquireLock()
	if err != nil {
		return nil, err
	}
	s.ReadOnly = !locked
	if !s.ReadOnly {
		if m.Schema < SchemaVersion {
			if err := applyMigrations(dir, m.Schema, SchemaVersion, migrations); err != nil {
				_ = s.Close()
				return nil, err
			}
			if err := writeMeta(dir, meta{ID: id, Schema: SchemaVersion}); err != nil {
				_ = s.Close()
				return nil, err
			}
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
	}
	s.seq = s.countEvents()
	return s, nil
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
	if s.Redactor != nil { // SEC-2: no secret value reaches the session log
		ev.Data = redactMap(s.Redactor, ev.Data)
	}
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
	f, err := os.Open(filepath.Join(s.Dir, logName))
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

func writeMeta(dir string, m meta) error {
	b, _ := json.MarshalIndent(m, "", "  ")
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

func readMeta(dir string) (meta, error) {
	var m meta
	b, err := os.ReadFile(filepath.Join(dir, metaName))
	if err != nil {
		return m, err
	}
	return m, json.Unmarshal(b, &m)
}

// Redactor scrubs secret values from text (SEC-2, WS-6).
type Redactor interface{ Redact(string) string }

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
	switch t := v.(type) {
	case string:
		return r.Redact(t)
	case map[string]any:
		return redactMap(r, t)
	case []any:
		out := make([]any, len(t))
		for i, x := range t {
			out[i] = redactAny(r, x)
		}
		return out
	}
	return v
}
