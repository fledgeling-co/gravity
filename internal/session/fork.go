package session

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/fledgeling-co/gravity/internal/errs"
)

// Fork copies a session's log up to and including atTurn into a new session
// (SESS-2). The new session is an independent writer.
func Fork(root, srcID, dstID string, atTurn int) (*Session, error) {
	src, err := Open(root, srcID)
	if err != nil {
		return nil, err
	}
	defer src.Close()
	events, err := src.Events()
	if err != nil {
		return nil, err
	}

	dir := filepath.Join(root, dstID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return nil, err
	}
	if err := writeMeta(dir, meta{ID: dstID, Schema: SchemaVersion}); err != nil {
		return nil, err
	}
	dst := &Session{ID: dstID, Dir: dir, now: src.now}
	locked, err := dst.acquireLock()
	if err != nil {
		return nil, err
	}
	if !locked {
		return nil, errs.New(errs.ReasonSessionLocked, "fork target is locked", map[string]string{"session": dstID})
	}
	if err := dst.openLog(); err != nil {
		return nil, err
	}
	for _, ev := range events {
		if ev.Turn > atTurn {
			continue
		}
		ev.Seq = 0 // re-sequenced on append
		if err := dst.Append(ev); err != nil {
			return nil, err
		}
	}
	return dst, nil
}

// Search scans the session log for events whose text contains the query (SESS-4).
// The SQLite FTS index is a rebuildable accelerator over this; the JSONL log is
// the record searched here.
func (s *Session) Search(query string) ([]Event, error) {
	events, err := s.Events()
	if err != nil {
		return nil, err
	}
	q := strings.ToLower(query)
	var out []Event
	for _, ev := range events {
		if strings.Contains(strings.ToLower(eventText(ev)), q) {
			out = append(out, ev)
		}
	}
	return out, nil
}

func eventText(ev Event) string {
	var b strings.Builder
	b.WriteString(string(ev.Type))
	for k, v := range ev.Data {
		b.WriteByte(' ')
		b.WriteString(k)
		b.WriteByte(' ')
		if s, ok := v.(string); ok {
			b.WriteString(s)
		}
	}
	return b.String()
}
