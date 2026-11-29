package session

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/fledgeling-co/gravity/internal/errs"
)

// Fork copies a session's log (and saved conversation history, if present) up
// to and including atTurn into a new session (SESS-2, SESS-10). When atTurn <= 0,
// all turns are copied. The new session is an independent writer. Fork refuses
// to overwrite an existing session directory.
func Fork(root, srcID, dstID string, atTurn int) (*Session, error) {
	if err := validSessionID(srcID); err != nil {
		return nil, err
	}
	if err := validSessionID(dstID); err != nil {
		return nil, err
	}
	src, err := Open(root, srcID)
	if err != nil {
		return nil, err
	}
	defer src.Close()
	events, err := src.Events()
	if err != nil {
		return nil, err
	}

	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, err
	}
	dir := filepath.Join(root, dstID)
	if err := os.Mkdir(dir, 0o700); err != nil {
		if os.IsExist(err) {
			return nil, fmt.Errorf("session %q already exists: %w", dstID, os.ErrExist)
		}
		return nil, err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		_ = os.RemoveAll(dir)
		return nil, err
	}

	srcMeta := src.Meta()
	dstMeta := Meta{
		ID:        dstID,
		Schema:    SchemaVersion,
		GitBranch: srcMeta.GitBranch,
	}
	if srcMeta.Title != "" {
		dstMeta.Title = SanitizeWindowTitle(srcMeta.Title + " (fork)")
	}

	dst := &Session{ID: dstID, Dir: dir, meta: dstMeta, now: src.now}
	locked, err := dst.acquireLock()
	if err != nil {
		_ = os.RemoveAll(dir)
		return nil, err
	}
	if !locked {
		_ = os.RemoveAll(dir)
		return nil, errs.New(errs.ReasonSessionLocked, "fork target is locked", map[string]string{"session": dstID})
	}
	if err := writeMeta(dir, dstMeta); err != nil {
		_ = dst.Close()
		_ = os.RemoveAll(dir)
		return nil, err
	}
	if wd := strings.TrimSpace(src.WorkDir()); wd != "" {
		if err := dst.RecordWorkDir(wd); err != nil {
			_ = dst.Close()
			_ = os.RemoveAll(dir)
			return nil, err
		}
	}
	if err := dst.openLog(); err != nil {
		_ = dst.Close()
		_ = os.RemoveAll(dir)
		return nil, err
	}
	for _, ev := range events {
		if atTurn > 0 && ev.Turn > atTurn {
			continue
		}
		ev.Seq = 0 // re-sequenced on append
		if err := dst.Append(ev); err != nil {
			_ = dst.Close()
			_ = os.RemoveAll(dir)
			return nil, err
		}
	}
	// Preserve saved conversation history sliced to atTurn so resuming the fork
	// continues cleanly from that turn (SESS-10).
	if rawHist, ok := HistoryBytes(root, srcID); ok {
		sliced, serr := sliceHistoryToTurn(rawHist, atTurn)
		if serr == nil && len(sliced) > 0 {
			if err := dst.SaveHistory(sliced); err != nil {
				_ = dst.Close()
				_ = os.RemoveAll(dir)
				return nil, err
			}
		}
	}
	return dst, nil
}

// sliceHistoryToTurn slices a generateContent JSON history array so it keeps
// up through user prompt #atTurn (including all subsequent model calls and
// functionResponses belonging to that turn, preserving balanced tool-call
// pairs). When atTurn <= 0, raw is returned unchanged.
type historyPartProbe struct {
	FunctionResponse json.RawMessage `json:"functionResponse"`
}

func sliceHistoryToTurn(raw []byte, atTurn int) ([]byte, error) {
	if atTurn <= 0 {
		return raw, nil
	}
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, err
	}
	type contentProbe struct {
		Role  string             `json:"role"`
		Parts []historyPartProbe `json:"parts"`
	}
	userTurns := 0
	cut := len(items)
	for i, item := range items {
		var c contentProbe
		if err := json.Unmarshal(item, &c); err != nil {
			continue
		}
		if c.Role == "user" && !hasToolResponse(c.Parts) {
			userTurns++
			if userTurns > atTurn {
				cut = i
				break
			}
		}
	}
	return json.Marshal(items[:cut])
}

// hasToolResponse reports whether any part in a user-role Content carries a
// functionResponse. A tool-response turn carrying trailing steering or context
// text (e.g. [FunctionResponse, Text("<user_steering>")]) is still a tool
// response continuation and must never be split from its preceding FunctionCall
// (MODEL-2).
func hasToolResponse(parts []historyPartProbe) bool {
	for _, p := range parts {
		if len(p.FunctionResponse) > 0 && string(p.FunctionResponse) != "null" {
			return true
		}
	}
	return false
}

// Search scans the session log for events whose text contains the query (SESS-4).
// The JSONL log is the canonical record searched here.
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
	writeAnyText(&b, ev.Data)
	return b.String()
}

func writeAnyText(b *strings.Builder, v any) {
	switch t := v.(type) {
	case string:
		b.WriteByte(' ')
		b.WriteString(t)
	case map[string]any:
		for k, val := range t {
			b.WriteByte(' ')
			b.WriteString(k)
			writeAnyText(b, val)
		}
	case []any:
		for _, elem := range t {
			writeAnyText(b, elem)
		}
	}
}
