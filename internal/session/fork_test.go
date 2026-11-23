package session

import "testing"

func TestFork(t *testing.T) {
	root := t.TempDir()
	s, _ := Create(root, "src")
	s.Append(Event{Type: EventUserTurn, Turn: 1, Data: map[string]any{"text": "one"}})
	s.Append(Event{Type: EventUserTurn, Turn: 2, Data: map[string]any{"text": "two"}})
	s.Append(Event{Type: EventUserTurn, Turn: 3, Data: map[string]any{"text": "three"}})
	s.Close()

	dst, err := Fork(root, "src", "fork1", 2)
	if err != nil {
		t.Fatal(err)
	}
	defer dst.Close()
	evs, _ := dst.Events()
	for _, e := range evs {
		if e.Turn > 2 {
			t.Errorf("fork contains turn %d, should stop at 2", e.Turn)
		}
	}
	// the fork is an independent writer
	if err := dst.Append(Event{Type: EventUserTurn, Turn: 3, Data: map[string]any{"text": "new"}}); err != nil {
		t.Errorf("fork should be writable: %v", err)
	}
}

func TestSearch(t *testing.T) {
	root := t.TempDir()
	s, _ := Create(root, "srch")
	s.Append(Event{Type: EventUserTurn, Turn: 1, Data: map[string]any{"text": "add a rate limiter"}})
	s.Append(Event{Type: EventModelDelta, Turn: 1, Data: map[string]any{"text": "running tests"}})
	hits, err := s.Search("rate limiter")
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || hits[0].Turn != 1 {
		t.Errorf("search hits = %d, want 1", len(hits))
	}
	if h, _ := s.Search("nonexistent"); len(h) != 0 {
		t.Error("no hits expected")
	}
	s.Close()
}
