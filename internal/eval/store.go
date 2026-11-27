package eval

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
)

// DefaultStorePath returns the default JSONL eval run log path, honouring
// XDG_STATE_HOME (CLI-8, EVAL-1).
func DefaultStorePath() string {
	base := os.Getenv("XDG_STATE_HOME")
	if base == "" {
		home, _ := os.UserHomeDir()
		base = filepath.Join(home, ".local", "state")
	}
	return filepath.Join(base, "gravity", "evals", "runs.jsonl")
}

// FileStore is a durable JSONL-backed eval.Store (EVAL-1). Each Save appends
// one JSON record at 0600 permissions so partial runs survive crashes.
type FileStore struct {
	mu   sync.Mutex
	path string
}

// NewFileStore returns a FileStore persisted at path.
func NewFileStore(path string) *FileStore {
	return &FileStore{path: path}
}

// Save appends r as a single JSON line.
func (s *FileStore) Save(r Run) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	line, err := json.Marshal(r)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(s.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := f.Write(append(line, '\n')); err != nil {
		return err
	}
	return nil
}

// All returns every recorded run in append order. Missing file yields nil.
func (s *FileStore) All() []Run {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := os.Open(s.path)
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []Run
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 4<<20)
	for sc.Scan() {
		var r Run
		if json.Unmarshal(sc.Bytes(), &r) == nil {
			out = append(out, r)
		}
	}
	return out
}

// BySuite returns all recorded runs belonging to suite (or all runs if suite == "").
func (s *FileStore) BySuite(suite string) []Run {
	all := s.All()
	if suite == "" {
		return all
	}
	var out []Run
	for _, r := range all {
		if r.Suite == suite {
			out = append(out, r)
		}
	}
	return out
}
