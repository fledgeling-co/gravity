package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/lprhodes/gravity/internal/model"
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
