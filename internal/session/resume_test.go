package session

import (
	"testing"
	"time"
)

// TUI-15: reopening in the same directory finds the most recent session there.
func TestFindResumeCandidate(t *testing.T) {
	root := t.TempDir()
	wd := t.TempDir()
	other := t.TempDir()

	// an older session in wd
	s1, err := Create(root, "sess-old")
	if err != nil {
		t.Fatal(err)
	}
	s1.RecordWorkDir(wd)
	s1.Close() // release the writer lock so it is resumable

	time.Sleep(10 * time.Millisecond)

	// a newer session in wd
	s2, err := Create(root, "sess-new")
	if err != nil {
		t.Fatal(err)
	}
	s2.RecordWorkDir(wd)
	s2.Append(Event{Type: EventUserTurn})
	s2.Close()

	// a session in a different directory
	s3, _ := Create(root, "sess-other")
	s3.RecordWorkDir(other)
	s3.Close()

	cand, ok := FindResumeCandidate(root, wd)
	if !ok {
		t.Fatal("expected a resume candidate for wd")
	}
	if cand.ID != "sess-new" {
		t.Errorf("expected newest session sess-new, got %q", cand.ID)
	}

	if _, ok := FindResumeCandidate(root, t.TempDir()); ok {
		t.Error("a directory with no session should offer nothing")
	}
}

// TUI-15: a session held by a live writer is not offered as crash recovery.
func TestResumeSkipsLiveWriter(t *testing.T) {
	root := t.TempDir()
	wd := t.TempDir()
	s, err := Create(root, "live")
	if err != nil {
		t.Fatal(err)
	}
	s.RecordWorkDir(wd)
	defer s.Close() // keep it locked during the check
	if _, ok := FindResumeCandidate(root, wd); ok {
		t.Error("a live, locked session must not be offered for resume")
	}
}
