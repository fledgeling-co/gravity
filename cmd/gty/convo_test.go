package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/fledgeling-co/gravity/internal/model"
)

func TestTuiConvoRewindRestoresAndTruncates(t *testing.T) {
	dir := t.TempDir()
	convo := newTuiConvo(dir)

	_, eh, turn := convo.begin() // turn 1
	p := filepath.Join(dir, "f.txt")
	_ = os.WriteFile(p, []byte("v0"), 0o644)
	eh.Record("f.txt", turn, []byte("v0"), true)
	_ = os.WriteFile(p, []byte("v1"), 0o644)
	eh.NoteWrite("f.txt", []byte("v1"))
	convo.commit([]model.Content{{Role: model.RoleUser, Parts: []model.Part{{Text: "hi"}}}})

	msg, err := convo.rewind()
	if err != nil {
		t.Fatalf("rewind: %v", err)
	}
	if b, _ := os.ReadFile(p); string(b) != "v0" {
		t.Fatalf("file not restored: %q (%s)", b, msg)
	}
	if len(convo.history) != 0 {
		t.Fatalf("conversation not truncated: %d turns left", len(convo.history))
	}
	if again, _ := convo.rewind(); again != "nothing to rewind" {
		t.Fatalf("a second rewind should be a no-op, got %q", again)
	}
}

func TestTuiConvoRewindDropsStaleSnapshots(t *testing.T) {
	dir := t.TempDir()
	convo := newTuiConvo(dir)
	fileB := filepath.Join(dir, "b.txt")
	fileC := filepath.Join(dir, "c.txt")
	_ = os.WriteFile(fileB, []byte("P"), 0o644)
	_ = os.WriteFile(fileC, []byte("M"), 0o644)

	// turn 1: a no-op turn to advance the counter
	convo.begin()
	convo.commit([]model.Content{{Role: model.RoleUser, Parts: []model.Part{{Text: "1"}}}})

	// turn 2: edit b.txt P->Q
	_, eh, t2 := convo.begin()
	eh.Record("b.txt", t2, []byte("P"), true)
	_ = os.WriteFile(fileB, []byte("Q"), 0o644)
	eh.NoteWrite("b.txt", []byte("Q"))
	convo.commit([]model.Content{{Role: model.RoleUser}, {Role: model.RoleUser}})

	// rewind turn 2 -> b.txt back to P (and its snapshot must be dropped)
	if _, err := convo.rewind(); err != nil {
		t.Fatalf("rewind 1: %v", err)
	}
	if b, _ := os.ReadFile(fileB); string(b) != "P" {
		t.Fatalf("b.txt not restored: %q", b)
	}

	// turn 2 reused: edit c.txt M->N (b.txt untouched this turn)
	_, eh2, t2b := convo.begin()
	eh2.Record("c.txt", t2b, []byte("M"), true)
	_ = os.WriteFile(fileC, []byte("N"), 0o644)
	eh2.NoteWrite("c.txt", []byte("N"))
	convo.commit([]model.Content{{Role: model.RoleUser}, {Role: model.RoleUser}})
	_ = os.WriteFile(fileB, []byte("B-current"), 0o644) // b.txt now owned by something else

	// rewind must restore only c.txt; the stale b.txt snapshot must not reappear
	if _, err := convo.rewind(); err != nil {
		t.Fatalf("rewind 2: %v (stale snapshot not dropped)", err)
	}
	if c, _ := os.ReadFile(fileC); string(c) != "M" {
		t.Fatalf("c.txt not restored: %q", c)
	}
	if b, _ := os.ReadFile(fileB); string(b) != "B-current" {
		t.Fatalf("a stale snapshot wrongly reverted b.txt: %q", b)
	}
}
