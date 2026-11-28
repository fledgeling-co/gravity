package main

import (
	"os"
	"path/filepath"
	"sync"

	"github.com/fledgeling-co/gravity/internal/diag"
	"github.com/fledgeling-co/gravity/internal/redact"
)

// The structured diagnostic log (LOG-1): JSON lines for debugging Gravity itself,
// separate from the session event log, redacted by the logger (LOG-2), at the
// --verbosity level, to ~/.local/state/gravity/log/ by default (--log-file
// overrides), rotated by size.

// diagLog is the process-wide diagnostic logger; nil until initLogging runs, and
// the loop skips logging while it is nil.
var (
	diagLog        *diag.Logger
	currentLogFile string
)

// diagLogPath returns the active diagnostic log path for gty doctor --bundle (LOG-4).
func diagLogPath() string {
	if currentLogFile != "" {
		return currentLogFile
	}
	return defaultLogPath()
}

// defaultLogPath is the LOG-1 default, honouring XDG_STATE_HOME.
func defaultLogPath() string {
	base := os.Getenv("XDG_STATE_HOME")
	if base == "" {
		home, _ := os.UserHomeDir()
		base = filepath.Join(home, ".local", "state")
	}
	return filepath.Join(base, "gravity", "log", "gravity.log")
}

// initLogging builds the diagnostic log at verbosity and logFile (LOG-1). A level
// of "none", or any failure to open the file, leaves a discarding logger — a
// diagnostic log must never be what fails a run. It returns a close func.
func initLogging(verbosity, logFile string) (func(), error) {
	level, err := diag.ParseLevel(verbosity)
	if err != nil {
		return func() {}, err
	}
	if level == diag.LevelNone {
		diagLog = diag.New(nil, level, nil)
		return func() {}, nil
	}
	path := logFile
	if path == "" {
		path = defaultLogPath()
	}
	if mkErr := os.MkdirAll(filepath.Dir(path), 0o700); mkErr != nil {
		diagLog = diag.New(nil, level, nil)
		return func() {}, nil
	}
	w, openErr := newRotatingFile(path, 10<<20) // 10 MiB, rotated by size
	if openErr != nil {
		diagLog = diag.New(nil, level, nil)
		return func() {}, nil
	}
	cwd, _ := os.Getwd()
	currentLogFile = path
	diagLog = diag.New(w, level, nil)
	diagLog.SetRedactorFunc(func() *redact.Redactor { return redactorFor(cwd) }) // LOG-2 lazy: zero startup scan cost (PERF-1)
	return func() { _ = w.Close() }, nil
}

// rotatingFile is an append writer that rotates to <path>.1 when it would exceed
// max bytes, keeping one previous file (LOG-1).
type rotatingFile struct {
	mu   sync.Mutex
	path string
	max  int64
	f    *os.File
	size int64
}

func newRotatingFile(path string, max int64) (*rotatingFile, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	var size int64
	if fi, statErr := f.Stat(); statErr == nil {
		size = fi.Size()
	}
	return &rotatingFile{path: path, max: max, f: f, size: size}, nil
}

func (r *rotatingFile) Write(b []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.max > 0 && r.size+int64(len(b)) > r.max {
		_ = r.f.Close()
		_ = os.Rename(r.path, r.path+".1")
		f, err := os.OpenFile(r.path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if err != nil {
			return 0, err
		}
		r.f, r.size = f, 0
	}
	n, err := r.f.Write(b)
	r.size += int64(n)
	return n, err
}

func (r *rotatingFile) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.f.Close()
}
