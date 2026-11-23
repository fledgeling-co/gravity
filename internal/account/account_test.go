package account

import "testing"

func seed() *Store {
	s := New()
	s.Add(Account{ID: "nh3", Mode: Subscription, Email: "luke@nh3", Tier: "business"})
	s.Add(Account{ID: "gmail", Mode: APIKey, Email: "luke@gmail", Tier: "AI Pro"})
	s.Add(Account{ID: "vertex", Mode: Vertex})
	return s
}

func TestAddAndActive(t *testing.T) {
	s := seed()
	if a, _ := s.Active(); a.ID != "nh3" {
		t.Errorf("first added is active: got %s", a.ID)
	}
	if err := s.Add(Account{ID: "nh3"}); err == nil {
		t.Error("duplicate id should be rejected")
	}
	if len(s.List()) != 3 {
		t.Errorf("list = %d, want 3", len(s.List()))
	}
}

func TestSwitch(t *testing.T) {
	s := seed()
	if err := s.Switch("gmail"); err != nil {
		t.Fatal(err)
	}
	if a, _ := s.Active(); a.ID != "gmail" {
		t.Error("switch did not change active")
	}
	if err := s.Switch("nope"); err == nil {
		t.Error("switch to unknown should error")
	}
}

// AUTH-13: failover follows the explicit chain and exhausts.
func TestFailover(t *testing.T) {
	s := seed()
	if err := s.SetFailover([]string{"nh3", "gmail"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetFailover([]string{"nope"}); err == nil {
		t.Error("failover with unknown id should error")
	}
	s.SetFailover([]string{"nh3", "gmail"})
	// active is nh3; advance → gmail (metered, allowed because it is in the chain)
	a, ok := s.AdvanceFailover()
	if !ok || a.ID != "gmail" {
		t.Fatalf("advance → %s,%v, want gmail", a.ID, ok)
	}
	if !a.Mode.Metered() {
		t.Error("gmail should be metered")
	}
	// chain exhausted
	if _, ok := s.AdvanceFailover(); ok {
		t.Error("chain should be exhausted")
	}
}

// AUTH-14: spend ceilings.
func TestCeiling(t *testing.T) {
	s := seed()
	s.SetCeiling("gmail", Ceiling{MaxDollars: 10})
	if s.CeilingReached("gmail", 5, 0) {
		t.Error("under the dollar cap")
	}
	if !s.CeilingReached("gmail", 10, 0) {
		t.Error("at the dollar cap")
	}
	s.SetCeiling("nh3", Ceiling{StopBeforeFraction: 0.05})
	if s.CeilingReached("nh3", 0, 0.10) {
		t.Error("above the quota floor")
	}
	if !s.CeilingReached("nh3", 0, 0.05) {
		t.Error("at the quota floor")
	}
	if s.CeilingReached("vertex", 999, 0) {
		t.Error("no ceiling set → not reached")
	}
}
