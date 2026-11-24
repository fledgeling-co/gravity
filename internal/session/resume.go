package session

import (
	"os"
	"path/filepath"
	"sort"
	"syscall"
	"time"
)

// Resume detection (TUI-15). Sessions survive a resize and a terminal crash
// because the record is a durable on-disk log, not in-memory UI state; reopening
// gty in the same directory offers to resume the most recent session for that
// directory. This file records a session's working directory and finds the
// newest resumable one for a given directory.

const workdirName = "workdir"

// RecordWorkDir stores the absolute working directory a session runs in, so a
// later launch in the same directory can find it (TUI-15).
func (s *Session) RecordWorkDir(dir string) error {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(s.Dir, workdirName), []byte(abs), 0o600)
}

// WorkDir reads a session's recorded working directory, or "" if none.
func (s *Session) WorkDir() string {
	b, err := os.ReadFile(filepath.Join(s.Dir, workdirName))
	if err != nil {
		return ""
	}
	return string(b)
}

// ResumeCandidate is the newest resumable session for a directory (TUI-15).
type ResumeCandidate struct {
	ID       string
	Modified time.Time
}

// FindResumeCandidate returns the most recently active session whose recorded
// working directory is dir (TUI-15). It reports ok=false when none exists, so the
// caller offers to resume only when there is something to resume. A session
// currently locked by a live writer is skipped — it is not crash-recovery, it is
// another running Gravity.
func FindResumeCandidate(root, dir string) (ResumeCandidate, bool) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return ResumeCandidate{}, false
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return ResumeCandidate{}, false
	}
	var cands []ResumeCandidate
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		sdir := filepath.Join(root, e.Name())
		wd, err := os.ReadFile(filepath.Join(sdir, workdirName))
		if err != nil || string(wd) != abs {
			continue
		}
		if lockedByLiveWriter(sdir) {
			continue
		}
		fi, err := os.Stat(filepath.Join(sdir, logName))
		if err != nil {
			continue
		}
		cands = append(cands, ResumeCandidate{ID: e.Name(), Modified: fi.ModTime()})
	}
	if len(cands) == 0 {
		return ResumeCandidate{}, false
	}
	sort.Slice(cands, func(i, j int) bool { return cands[i].Modified.After(cands[j].Modified) })
	return cands[0], true
}

// lockedByLiveWriter reports whether a live writer holds the session's lock. It
// tries to take the lock non-blockingly; success means no live writer (so we
// release immediately), failure means one is running.
func lockedByLiveWriter(sdir string) bool {
	f, err := os.OpenFile(filepath.Join(sdir, lockName), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return false
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return err == syscall.EWOULDBLOCK // held by a live writer
	}
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	return false
}

const historyName = "history.json"

// SaveHistory writes the raw conversation bytes to the session dir at 0600, the
// same protection as the event log, so a later launch can replay it (TUI-15).
// The caller serialises the conversation; this stays type-agnostic to keep the
// session package below the model layer.
func (s *Session) SaveHistory(data []byte) error {
	return os.WriteFile(filepath.Join(s.Dir, historyName), data, 0o600)
}

// HistoryBytes reads the saved conversation for a session id under root without
// attaching to it (TUI-15), for the resume offer.
func HistoryBytes(root, id string) ([]byte, bool) {
	data, err := os.ReadFile(filepath.Join(root, id, historyName))
	if err != nil {
		return nil, false
	}
	return data, true
}
