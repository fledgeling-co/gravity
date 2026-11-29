package edit

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/fledgeling-co/gravity/internal/errs"
	"github.com/fledgeling-co/gravity/internal/workspace"
)

// EDIT-3: exact unique match.
func TestApplyEdits(t *testing.T) {
	out, err := ApplyEdits("abc foo def", []Edit{{Target: "foo", Replacement: "bar"}})
	if err != nil || out != "abc bar def" {
		t.Fatalf("single edit = %q,%v", out, err)
	}
	// target not found
	_, err = ApplyEdits("abc", []Edit{{Target: "zzz", Replacement: "y"}})
	assertReason(t, err, errs.ReasonEditTargetNotUnique)
	// matched twice without AllowMultiple
	_, err = ApplyEdits("x x", []Edit{{Target: "x", Replacement: "y"}})
	assertReason(t, err, errs.ReasonEditTargetNotUnique)
	// AllowMultiple replaces all
	out, err = ApplyEdits("x x x", []Edit{{Target: "x", Replacement: "y", AllowMultiple: true}})
	if err != nil || out != "y y y" {
		t.Fatalf("AllowMultiple = %q,%v", out, err)
	}
}

func newEngine(t *testing.T) (*Engine, string) {
	t.Helper()
	ws, err := workspace.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return NewEngine(ws, nil), ws.Root
}

// EDIT-1: read before write.
func TestReadBeforeWrite(t *testing.T) {
	e, root := newEngine(t)
	os.WriteFile(filepath.Join(root, "f.txt"), []byte("hello"), 0o600)
	err := e.Apply("f.txt", []Edit{{Target: "hello", Replacement: "hi"}})
	assertReason(t, err, errs.ReasonEditReadBeforeWrite)
}

// EDIT-2: stale read.
func TestStaleRead(t *testing.T) {
	e, root := newEngine(t)
	p := filepath.Join(root, "f.txt")
	os.WriteFile(p, []byte("hello world"), 0o600)
	if _, err := e.Read("f.txt"); err != nil {
		t.Fatal(err)
	}
	// someone else changes the file after the read
	os.WriteFile(p, []byte("hello there"), 0o600)
	err := e.Apply("f.txt", []Edit{{Target: "hello", Replacement: "hi"}})
	assertReason(t, err, errs.ReasonEditStaleRead)
}

// EDIT-4: a read then apply writes atomically and updates the known state.
func TestApplyAtomic(t *testing.T) {
	e, root := newEngine(t)
	p := filepath.Join(root, "f.txt")
	os.WriteFile(p, []byte("one two three"), 0o600)
	if _, err := e.Read("f.txt"); err != nil {
		t.Fatal(err)
	}
	if err := e.Apply("f.txt", []Edit{{Target: "two", Replacement: "2"}}); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(p)
	if string(got) != "one 2 three" {
		t.Errorf("file = %q, want 'one 2 three'", got)
	}
	// the write became the new known state, so a second edit needs no re-read
	if err := e.Apply("f.txt", []Edit{{Target: "three", Replacement: "3"}}); err != nil {
		t.Errorf("second apply failed: %v", err)
	}
	got, _ = os.ReadFile(p)
	if string(got) != "one 2 3" {
		t.Errorf("file = %q, want 'one 2 3'", got)
	}
}

// a file over the ceiling is refused for whole read/edit (resource cap).
func TestFileTooLarge(t *testing.T) {
	ws, _ := workspace.New(t.TempDir())
	ws.MaxFileBytes = 16
	e := NewEngine(ws, nil)
	p := filepath.Join(ws.Root, "big.txt")
	os.WriteFile(p, []byte(strings.Repeat("x", 100)), 0o600)
	_, err := e.Read("big.txt")
	assertReason(t, err, errs.ReasonFileTooLarge)
}

func assertReason(t *testing.T, err error, want errs.Reason) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error with reason %s, got nil", want)
	}
	var ge *errs.Error
	if !errors.As(err, &ge) {
		t.Fatalf("error is not *errs.Error: %v", err)
	}
	if ge.Reason != want {
		t.Errorf("reason = %s, want %s", ge.Reason, want)
	}
}

// b5-010: canonicalize tracker/history keys across path spellings, record
// history only after atomicWrite succeeds, and guard Engine.Write against
// FIFOs and oversized files.
func TestEngineCanonicalKeysPostWriteHistoryAndSpecialFileGuards(t *testing.T) {
	ws, err := workspace.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ws.MaxFileBytes = 64
	eng := NewEngine(ws, nil)
	eng.Hist = NewHistory()
	eng.Turn = 1

	p := filepath.Join(ws.Root, "foo.txt")
	if err := os.WriteFile(p, []byte("hello world"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Read with one spelling, edit with "./foo.txt" and absolute path.
	if _, err := eng.Read("foo.txt"); err != nil {
		t.Fatal(err)
	}
	if !eng.tracker.WasRead("foo.txt") {
		t.Fatal("tracker should recognize relative alias")
	}
	if _, err := eng.ApplyGated("./foo.txt", []Edit{{Target: "world", Replacement: "go"}}); err != nil {
		t.Fatalf("ApplyGated with ./foo.txt spelling failed: %v", err)
	}
	if err := eng.Write(p, []byte("hello absolute")); err != nil {
		t.Fatalf("Write with absolute spelling failed: %v", err)
	}

	// Oversized existing file is rejected by Engine.Write before os.ReadFile.
	big := filepath.Join(ws.Root, "big.txt")
	if err := os.WriteFile(big, []byte(strings.Repeat("x", 128)), 0o644); err != nil {
		t.Fatal(err)
	}
	assertReason(t, eng.Write("big.txt", []byte("small")), errs.ReasonFileTooLarge)

	// FIFO is rejected by Engine.Write without hanging.
	fifo := filepath.Join(ws.Root, "pipe.fifo")
	if err := syscall.Mkfifo(fifo, 0o600); err == nil {
		assertReason(t, eng.Write("pipe.fifo", []byte("data")), errs.ReasonEditTargetNotUnique)
	}

	// Failed atomicWrite must NOT record a phantom snapshot in History.
	roDir := filepath.Join(ws.Root, "readonly")
	if err := os.MkdirAll(roDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(roDir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(roDir, 0o755) })
	eng.Hist = NewHistory()
	eng.Turn = 2
	if err := eng.Write(filepath.Join("readonly", "new.txt"), []byte("nope")); err == nil && os.Geteuid() != 0 {
		t.Fatal("expected Write into read-only directory to fail")
	}
	if os.Geteuid() != 0 {
		eng.Hist.mu.Lock()
		nSnaps := len(eng.Hist.snaps)
		eng.Hist.mu.Unlock()
		if nSnaps != 0 {
			t.Fatalf("failed Write left %d phantom history snapshots", nSnaps)
		}
	}
}
