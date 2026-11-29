package edit

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/fledgeling-co/gravity/internal/workspace"
)

func TestEngineRecordsHistoryForRewind(t *testing.T) {
	dir := t.TempDir()
	ws, err := workspace.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	eng := NewEngine(ws, NewTracker())
	eng.Hist = NewHistory()
	eng.Turn = 1

	p := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(p, []byte("original"), 0o644); err != nil {
		t.Fatal(err)
	}
	eng.NoteRead("a.txt", []byte("original"))
	if err := eng.Write("a.txt", []byte("changed")); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(p); string(b) != "changed" {
		t.Fatalf("write did not apply: %q", b)
	}

	resolve := func(s string) string {
		if filepath.IsAbs(s) {
			return s
		}
		return filepath.Join(dir, s)
	}
	read := func(s string) ([]byte, error) { return os.ReadFile(resolve(s)) }
	write := func(s string, b []byte) error { return os.WriteFile(resolve(s), b, 0o644) }
	remove := func(s string) error { return os.Remove(resolve(s)) }
	if err := eng.Hist.Rewind(0, read, write, remove); err != nil {
		t.Fatalf("rewind: %v", err)
	}
	if b, _ := os.ReadFile(p); string(b) != "original" {
		t.Fatalf("rewind did not restore the pre-edit content: %q", b)
	}
}
