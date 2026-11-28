package edit

import (
	"errors"
	"os"
	"testing"

	"github.com/fledgeling-co/gravity/internal/errs"
)

func memFS() (map[string][]byte, func(string) ([]byte, error), func(string, []byte) error, func(string) error) {
	fs := map[string][]byte{}
	read := func(p string) ([]byte, error) {
		b, ok := fs[p]
		if !ok {
			return nil, os.ErrNotExist
		}
		return b, nil
	}
	write := func(p string, b []byte) error { fs[p] = append([]byte{}, b...); return nil }
	remove := func(p string) error { delete(fs, p); return nil }
	return fs, read, write, remove
}

// EDIT-10 / SESS-3: rewind restores a file to its pre-turn state.
func TestRewindRestores(t *testing.T) {
	fs, read, write, remove := memFS()
	fs["a.txt"] = []byte("v2")
	h := NewHistory()
	h.Record("a.txt", 2, []byte("v1"), true) // before the turn-2 edit, it was v1
	h.NoteWrite("a.txt", []byte("v2"))       // Gravity wrote v2

	if err := h.Rewind(1, read, write, remove); err != nil {
		t.Fatal(err)
	}
	if string(fs["a.txt"]) != "v1" {
		t.Errorf("after rewind a.txt = %q, want v1", fs["a.txt"])
	}
}

// SESS-3: a new file created after the target turn is removed on rewind.
func TestRewindRemovesNewFile(t *testing.T) {
	fs, read, write, remove := memFS()
	fs["new.txt"] = []byte("created")
	h := NewHistory()
	h.Record("new.txt", 2, nil, false) // did not exist before turn 2
	h.NoteWrite("new.txt", []byte("created"))

	if err := h.Rewind(1, read, write, remove); err != nil {
		t.Fatal(err)
	}
	if _, ok := fs["new.txt"]; ok {
		t.Error("a file created after the target turn should be removed on rewind")
	}
}

// SESS-3: rewind refuses when a file changed outside Gravity.
func TestRewindRefusesExternalChange(t *testing.T) {
	fs, read, write, remove := memFS()
	fs["a.txt"] = []byte("v3-edited-in-vim") // differs from what Gravity wrote
	h := NewHistory()
	h.Record("a.txt", 2, []byte("v1"), true)
	h.NoteWrite("a.txt", []byte("v2"))

	err := h.Rewind(1, read, write, remove)
	var ge *errs.Error
	if !errors.As(err, &ge) || ge.Reason != errs.ReasonFileChangedOutside {
		t.Fatalf("rewind should refuse an external change: %v", err)
	}
	// nothing was restored
	if string(fs["a.txt"]) != "v3-edited-in-vim" {
		t.Error("rewind clobbered an external change")
	}
}

func TestRewindKeepsUntouched(t *testing.T) {
	fs, read, write, remove := memFS()
	fs["a.txt"] = []byte("v1")
	h := NewHistory()
	h.Record("a.txt", 1, []byte("v0"), true) // edited at turn 1, before the target
	if err := h.Rewind(1, read, write, remove); err != nil {
		t.Fatal(err)
	}
	if string(fs["a.txt"]) != "v1" {
		t.Error("a file last edited at or before the target turn is left alone")
	}
}
