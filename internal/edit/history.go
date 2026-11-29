package edit

import (
	"errors"
	"os"
	"sync"

	"github.com/fledgeling-co/gravity/internal/errs"
)

// History records a snapshot of each file before Gravity edits it, so /rewind can
// restore files and conversation together (EDIT-10, SESS-3). A rewind refuses
// when a file changed outside Gravity since its last write, rather than clobber
// an external change.

type snapshot struct {
	Path    string
	Turn    int
	Content []byte
	Existed bool // whether the file existed before the edit
}

// History is the per-session edit snapshot log. It is safe for concurrent use.
type History struct {
	mu    sync.Mutex
	snaps []snapshot
	known map[string]string // path → content hash after Gravity's last write
}

// NewHistory builds an empty history.
func NewHistory() *History { return &History{known: map[string]string{}} }

// Record snapshots a file's pre-edit state before an edit at a turn (EDIT-10).
func (h *History) Record(path string, turn int, pre []byte, existed bool) {
	cp := append([]byte{}, pre...)
	h.mu.Lock()
	defer h.mu.Unlock()
	h.snaps = append(h.snaps, snapshot{Path: path, Turn: turn, Content: cp, Existed: existed})
}

// NoteWrite records the content Gravity wrote, so a later external change can be
// detected (EDIT-10).
func (h *History) NoteWrite(path string, post []byte) {
	sum := hashContent(post)
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.known == nil {
		h.known = map[string]string{}
	}
	h.known[path] = sum
}

// Truncate drops every snapshot taken after targetTurn, so a turn that has been
// rewound cannot be restored again by a later rewind — which would otherwise
// reapply a stale pre-edit state once turn numbers are reused (EDIT-10).
func (h *History) Truncate(targetTurn int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	kept := h.snaps[:0]
	for _, s := range h.snaps {
		if s.Turn <= targetTurn {
			kept = append(kept, s)
		}
	}
	h.snaps = kept
}

// Rewind restores every file changed after targetTurn to its state at the end of
// targetTurn (SESS-3). It refuses, before changing anything, if any such file
// changed outside Gravity (including disappearing or becoming unreadable) since
// its last write. read/write/remove operate on the filesystem (injected for
// testability).
func (h *History) Rewind(targetTurn int, read func(string) ([]byte, error),
	write func(string, []byte) error, remove func(string) error) error {
	h.mu.Lock()
	defer h.mu.Unlock()

	// the earliest post-target snapshot per path holds the end-of-targetTurn state
	earliest := map[string]snapshot{}
	for _, s := range h.snaps {
		if s.Turn <= targetTurn {
			continue
		}
		if e, ok := earliest[s.Path]; !ok || s.Turn < e.Turn {
			earliest[s.Path] = s
		}
	}

	// refuse if any file changed outside Gravity (including disappearance or
	// read failure for a tracked file)
	for path := range earliest {
		known, hasKnown := h.known[path]
		cur, err := read(path)
		if err != nil {
			if hasKnown || !errors.Is(err, os.ErrNotExist) {
				return errs.New(errs.ReasonFileChangedOutside,
					"cannot rewind: "+path+" changed or could not be read since it was written",
					map[string]string{"path": path}).Wrap(err)
			}
			continue
		}
		if hasKnown && hashContent(cur) != known {
			return errs.New(errs.ReasonFileChangedOutside,
				"cannot rewind: "+path+" changed outside Gravity since it was written",
				map[string]string{"path": path})
		}
	}

	// restore
	for path, s := range earliest {
		if s.Existed {
			if err := write(path, s.Content); err != nil {
				return err
			}
			if h.known == nil {
				h.known = map[string]string{}
			}
			h.known[path] = hashContent(s.Content)
		} else {
			if err := remove(path); err != nil {
				return err
			}
			delete(h.known, path)
		}
	}
	return nil
}
