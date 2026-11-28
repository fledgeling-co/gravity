package session

import (
	"os"
	"path/filepath"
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

// A saved conversation round-trips through the session dir at 0600, and is
// readable without attaching (TUI-15).
func TestSaveAndLoadHistory(t *testing.T) {
	root := t.TempDir()
	s, err := Create(root, "sess-1")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	payload := []byte(`[{"role":"user","parts":[{"text":"hi"}]}]`)
	if err := s.SaveHistory(payload); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(filepath.Join(s.Dir, historyName))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("history file mode = %v (err %v), want 0600", fi.Mode().Perm(), err)
	}
	// Readable without attaching, for the resume offer.
	b, ok := HistoryBytes(root, "sess-1")
	if !ok || string(b) != string(payload) {
		t.Fatalf("HistoryBytes = %q %v", b, ok)
	}
	if _, ok := HistoryBytes(root, "missing"); ok {
		t.Fatal("a missing session should report no history")
	}
}

// Panel #8: FindResumeCandidate canonicalizes symlinks and
// FindResumeCandidateWithHistory skips empty newer sessions.
func TestFindResumeCandidateSymlinkAndHistory(t *testing.T) {
	root := t.TempDir()
	base := t.TempDir()
	realDir := filepath.Join(base, "real-proj")
	linkDir := filepath.Join(base, "link-proj")
	if err := os.MkdirAll(realDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realDir, linkDir); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}

	s1, err := Create(root, "with-history")
	if err != nil {
		t.Fatal(err)
	}
	if err := s1.RecordWorkDir(realDir); err != nil {
		t.Fatal(err)
	}
	if err := s1.SaveHistory([]byte(`[{"role":"user","parts":[{"text":"remember"}]}]`)); err != nil {
		t.Fatal(err)
	}
	s1.Close()

	time.Sleep(15 * time.Millisecond)

	// A newer session with no history (e.g. headless or quit before first prompt)
	// recorded via the symlink path.
	s2, err := Create(root, "empty-newer")
	if err != nil {
		t.Fatal(err)
	}
	if err := s2.RecordWorkDir(linkDir); err != nil {
		t.Fatal(err)
	}
	s2.Close()

	// FindResumeCandidate matches across symlink/real dir and returns newest (s2).
	cand, ok := FindResumeCandidate(root, linkDir)
	if !ok || cand.ID != "empty-newer" {
		t.Fatalf("FindResumeCandidate via symlink = (%+v, %v), want empty-newer", cand, ok)
	}

	// FindResumeCandidateWithHistory skips empty s2 and returns s1 via symlink.
	candH, ok := FindResumeCandidateWithHistory(root, linkDir)
	if !ok || candH.ID != "with-history" {
		t.Fatalf("FindResumeCandidateWithHistory via symlink = (%+v, %v), want with-history", candH, ok)
	}
}
