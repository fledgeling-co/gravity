package session

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/fledgeling-co/gravity/internal/errs"
)

// Resume detection (TUI-15). Sessions survive a resize and a terminal crash
// because the record is a durable on-disk log, not in-memory UI state; reopening
// gty in the same directory offers to resume the most recent session for that
// directory. This file records a session's working directory and finds the
// newest resumable one for a given directory.

const workdirName = "workdir"

func canonicalDir(dir string) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		return real, nil
	}
	return abs, nil
}

// RecordWorkDir stores the symlink-resolved working directory a session runs in,
// so a later launch in the same directory (even via symlink like /tmp vs /private/tmp)
// finds it (TUI-15). Requires writer ownership. When the session has no recorded
// git branch yet, RecordWorkDir also populates git_branch from `.git/HEAD`.
func (s *Session) RecordWorkDir(dir string) error {
	if s.ReadOnly {
		return errs.New(errs.ReasonSessionReadOnly, "this session is attached read-only",
			map[string]string{"session": s.ID})
	}
	abs, err := canonicalDir(dir)
	if err != nil {
		return err
	}
	if err := writeFileAtomic(filepath.Join(s.Dir, workdirName), []byte(abs), 0o600); err != nil {
		return err
	}
	if s.GitBranch() == "" {
		if br := DetectGitBranch(abs); br != "" {
			_ = s.SetGitBranch(br)
		}
	}
	return nil
}

// WorkDir reads a session's recorded working directory, or "" if none.
func (s *Session) WorkDir() string {
	b, err := os.ReadFile(filepath.Join(s.Dir, workdirName))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// ResumeCandidate is the newest resumable session for a directory (TUI-15).
type ResumeCandidate struct {
	ID       string
	Modified time.Time
}

// FindResumeCandidate returns the most recently active non-archived session
// whose recorded working directory is dir (TUI-15). It reports ok=false when
// none exists.
func FindResumeCandidate(root, dir string) (ResumeCandidate, bool) {
	return findResumeCandidate(root, dir, false)
}

// FindResumeCandidateWithHistory is FindResumeCandidate restricted to sessions
// that actually saved non-empty conversation history, so empty TUI or headless
// sessions never shadow a resumable conversation.
func FindResumeCandidateWithHistory(root, dir string) (ResumeCandidate, bool) {
	return findResumeCandidate(root, dir, true)
}

func findResumeCandidate(root, dir string, requireHistory bool) (ResumeCandidate, bool) {
	want, err := canonicalDir(dir)
	if err != nil {
		return ResumeCandidate{}, false
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return ResumeCandidate{}, false
	}
	var cands []ResumeCandidate
	for _, e := range entries {
		if !e.IsDir() || validSessionID(e.Name()) != nil {
			continue
		}
		sdir := filepath.Join(root, e.Name())
		if m, merr := readMeta(sdir); merr == nil {
			if m.Archived || m.Schema > SchemaVersion {
				continue
			}
		}
		wdBytes, err := os.ReadFile(filepath.Join(sdir, workdirName))
		if err != nil {
			continue
		}
		recorded, err := canonicalDir(strings.TrimSpace(string(wdBytes)))
		if err != nil || recorded != want {
			continue
		}
		if lockedByLiveWriter(sdir) {
			continue
		}
		if requireHistory {
			hfi, herr := os.Stat(filepath.Join(sdir, historyName))
			if herr != nil || hfi.Size() <= 2 { // empty or "[]"
				continue
			}
			cands = append(cands, ResumeCandidate{ID: e.Name(), Modified: hfi.ModTime()})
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

// SaveHistory atomically writes secret-redacted conversation bytes to the
// session dir at 0600, requiring writer ownership so a crash or read-only
// opener never truncates saved history (TUI-15, SESS-5, SEC-2).
func (s *Session) SaveHistory(data []byte) error {
	if s.ReadOnly {
		return errs.New(errs.ReasonSessionReadOnly, "this session is attached read-only",
			map[string]string{"session": s.ID})
	}
	red := layeredRedactor{extra: s.Redactor}
	if scrubbed, err := redactJSONBytesPreserve(red, data); err == nil {
		data = scrubbed
	} else {
		data = []byte(red.Redact(string(data)))
	}
	return writeFileAtomic(filepath.Join(s.Dir, historyName), data, 0o600)
}

// HistoryBytes reads the saved conversation for a session id under root without
// attaching to it (TUI-15), for the resume offer.
func HistoryBytes(root, id string) ([]byte, bool) {
	if validSessionID(id) != nil {
		return nil, false
	}
	data, err := os.ReadFile(filepath.Join(root, id, historyName))
	if err != nil {
		return nil, false
	}
	return data, true
}
