// Package plan is Gravity's structured plan (PRD PLAN-1): an ordered list of
// items, each with an id, text and status, stored in the session, rendered in
// the TUI, and updated only through update_plan.
package plan

import "fmt"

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

// Plan is an ordered list of items.
type Plan struct {
	Items []Item
}

// Add appends a pending item. A duplicate id is rejected.
func (p *Plan) Add(id, text string) error {
	if _, ok := p.Get(id); ok {
		return fmt.Errorf("duplicate plan item id %q", id)
	}
	p.Items = append(p.Items, Item{ID: id, Text: text, Status: Pending})
	return nil
}

// Get returns an item by id.
func (p *Plan) Get(id string) (Item, bool) {
	for _, it := range p.Items {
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
	for i := range p.Items {
		if p.Items[i].ID == id {
			p.Items[i].Status = s
			return nil
		}
	}
	return fmt.Errorf("no plan item %q", id)
}

// Count returns how many items are in a given status.
func (p *Plan) Count(s Status) int {
	n := 0
	for _, it := range p.Items {
		if it.Status == s {
			n++
		}
	}
	return n
}

// OpenItems returns the items that are not done (pending, in_progress, blocked),
// used by LOOP-3 to decide whether the model should continue.
func (p *Plan) OpenItems() []Item {
	var out []Item
	for _, it := range p.Items {
		if it.Status != Done {
			out = append(out, it)
		}
	}
	return out
}

// Complete reports whether every item is done.
func (p *Plan) Complete() bool {
	return len(p.Items) > 0 && p.Count(Done) == len(p.Items)
}
