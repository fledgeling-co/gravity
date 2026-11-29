// Package plan is Gravity's structured plan (PRD PLAN-1): an ordered list of
// items, each with an id, text and status, stored in the session, rendered in
// the TUI, and updated only through update_plan.
package plan

import (
	"fmt"
	"strings"
	"sync"
)

// Status is an item's state (PLAN-1).
type Status string

const (
	Pending    Status = "pending"
	InProgress Status = "in_progress"
	Done       Status = "done"
	Blocked    Status = "blocked"
)

// ValidStatus reports whether s is a known status.
func ValidStatus(s Status) bool {
	switch s {
	case Pending, InProgress, Done, Blocked:
		return true
	}
	return false
}

// Item is one plan step.
type Item struct {
	ID     string
	Text   string
	Status Status
}

// Plan is an ordered, concurrency-safe list of items. Callers read items
// through Snapshot (or Get/OpenItems/Count/Complete) and mutate them through
// Replace/Add/SetStatus.
type Plan struct {
	mu    sync.RWMutex
	items []Item
}

// Snapshot returns a copy of the plan's items safe to read concurrently while
// the loop mutates the plan.
func (p *Plan) Snapshot() []Item {
	p.mu.RLock()
	defer p.mu.RUnlock()
	out := make([]Item, len(p.items))
	copy(out, p.items)
	return out
}

// Replace atomically validates and replaces all items in the plan without
// copying the mutex. Every item must carry a non-empty unique ID and a valid
// Status; on validation failure the existing plan is left unchanged.
func (p *Plan) Replace(items []Item) error {
	seen := make(map[string]struct{}, len(items))
	cp := make([]Item, len(items))
	for i, it := range items {
		if strings.TrimSpace(it.ID) == "" {
			return fmt.Errorf("plan item at index %d has empty id", i)
		}
		if _, dup := seen[it.ID]; dup {
			return fmt.Errorf("duplicate plan item id %q", it.ID)
		}
		if !ValidStatus(it.Status) {
			return fmt.Errorf("invalid status %q for plan item %q", it.Status, it.ID)
		}
		seen[it.ID] = struct{}{}
		cp[i] = it
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.items = cp
	return nil
}

// Add appends a pending item. An empty or duplicate id is rejected.
func (p *Plan) Add(id, text string) error {
	if strings.TrimSpace(id) == "" {
		return fmt.Errorf("plan item id must not be empty")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, it := range p.items {
		if it.ID == id {
			return fmt.Errorf("duplicate plan item id %q", id)
		}
	}
	p.items = append(p.items, Item{ID: id, Text: text, Status: Pending})
	return nil
}

// Get returns an item by id.
func (p *Plan) Get(id string) (Item, bool) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	for _, it := range p.items {
		if it.ID == id {
			return it, true
		}
	}
	return Item{}, false
}

// SetStatus changes an item's status (the update_plan operation).
func (p *Plan) SetStatus(id string, s Status) error {
	if !ValidStatus(s) {
		return fmt.Errorf("invalid status %q", s)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for i := range p.items {
		if p.items[i].ID == id {
			p.items[i].Status = s
			return nil
		}
	}
	return fmt.Errorf("no plan item %q", id)
}

// Count returns how many items are in a given status.
func (p *Plan) Count(s Status) int {
	p.mu.RLock()
	defer p.mu.RUnlock()
	n := 0
	for _, it := range p.items {
		if it.Status == s {
			n++
		}
	}
	return n
}

// OpenItems returns the items that are not done (pending, in_progress, blocked),
// used by LOOP-3 to decide whether the model should continue.
func (p *Plan) OpenItems() []Item {
	p.mu.RLock()
	defer p.mu.RUnlock()
	var out []Item
	for _, it := range p.items {
		if it.Status != Done {
			out = append(out, it)
		}
	}
	return out
}

// Complete reports whether every item is done.
func (p *Plan) Complete() bool {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if len(p.items) == 0 {
		return false
	}
	for _, it := range p.items {
		if it.Status != Done {
			return false
		}
	}
	return true
}
