// Package diag is Gravity's structured diagnostic log (LOG-1): JSON lines for
// debugging Gravity itself, separate from the session event log. Every line is
// scrubbed by the same redactor as the session log and traces (LOG-2, SEC-2), so
// a credential never reaches the log. The verbosity level (CLI-2) filters what is
// written; `none` disables it.
package diag

import (
	"encoding/json"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/fledgeling-co/gravity/internal/redact"
)

// Level is a diagnostic verbosity (CLI-2).
type Level int

const (
	LevelDebug Level = iota
	LevelInfo
	LevelWarning
	LevelError
	LevelNone
)

// ParseLevel parses a --verbosity value.
func ParseLevel(s string) (Level, error) {
	switch s {
	case "debug":
		return LevelDebug, nil
	case "info":
		return LevelInfo, nil
	case "warning":
		return LevelWarning, nil
	case "error":
		return LevelError, nil
	case "none":
		return LevelNone, nil
	default:
		return LevelInfo, fmt.Errorf("unknown verbosity %q (want debug|info|warning|error|none)", s)
	}
}

func (l Level) String() string {
	switch l {
	case LevelDebug:
		return "debug"
	case LevelInfo:
		return "info"
	case LevelWarning:
		return "warning"
	case LevelError:
		return "error"
	default:
		return "none"
	}
}

// Logger writes redacted JSON-line diagnostics at or above its level.
type Logger struct {
	mu        sync.Mutex
	redInitMu sync.Mutex
	w         io.Writer
	level     Level
	red       *redact.Redactor
	redFn     func() *redact.Redactor
	now       func() time.Time
}

// New builds a logger. A nil redactor uses the defaults; a nil writer discards.
func New(w io.Writer, level Level, red *redact.Redactor) *Logger {
	if red == nil {
		red = redact.New()
	}
	if w == nil {
		w = io.Discard
	}
	return &Logger{w: w, level: level, red: red, now: time.Now}
}

// SetRedactor installs a constructed redactor directly and clears any pending
// lazy redactor builder, avoiding re-entrant initialization if logging occurs
// immediately after construction.
func (l *Logger) SetRedactor(r *redact.Redactor) {
	if r == nil {
		return
	}
	l.mu.Lock()
	l.red = r
	l.redFn = nil
	l.mu.Unlock()
}

// SetRedactorFunc installs a lazy redactor builder invoked on the first emitted
// log line, so CLI commands and TUI first-frame render pay zero secret-scan
// startup cost while every emitted log line still gets the full workspace
// redactor (LOG-2, PERF-1).
func (l *Logger) SetRedactorFunc(fn func() *redact.Redactor) {
	l.mu.Lock()
	l.redFn = fn
	l.mu.Unlock()
}

// SetNow overrides the clock (for tests).
func (l *Logger) SetNow(f func() time.Time) { l.now = f }

// Level returns the configured level.
func (l *Logger) Level() Level { return l.level }

func (l *Logger) log(level Level, msg string, fields map[string]string) {
	if l.level == LevelNone || level < l.level {
		return
	}
	l.mu.Lock()
	needsInit := l.redFn != nil
	l.mu.Unlock()
	if needsInit {
		l.redInitMu.Lock()
		l.mu.Lock()
		fn := l.redFn
		l.mu.Unlock()
		if fn != nil {
			r := fn()
			l.mu.Lock()
			if r != nil {
				l.red = r
			}
			l.redFn = nil
			l.mu.Unlock()
		}
		l.redInitMu.Unlock()
	}
	l.mu.Lock()
	red := l.red
	l.mu.Unlock()
	rec := make(map[string]string, len(fields)+3)
	for k, v := range fields {
		rec[k] = red.Redact(v)
	}
	rec["ts"] = l.now().UTC().Format(time.RFC3339Nano)
	rec["level"] = level.String()
	rec["msg"] = red.Redact(msg)

	b, err := json.Marshal(rec)
	if err != nil {
		return
	}
	b = append(b, '\n')
	l.mu.Lock()
	defer l.mu.Unlock()
	_, _ = l.w.Write(b)
}

// Debug, Info, Warn, Error write at their level. fields may be nil.
func (l *Logger) Debug(msg string, fields map[string]string) { l.log(LevelDebug, msg, fields) }
func (l *Logger) Info(msg string, fields map[string]string)  { l.log(LevelInfo, msg, fields) }
func (l *Logger) Warn(msg string, fields map[string]string)  { l.log(LevelWarning, msg, fields) }
func (l *Logger) Error(msg string, fields map[string]string) { l.log(LevelError, msg, fields) }
