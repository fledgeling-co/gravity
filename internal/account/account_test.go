package account

import (
	"os"
	"testing"
)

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

// AUTH-12: the account store persists and reloads (no secrets on disk).
func TestPersistRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := dir + "/accounts.json"
	s := New()
	_ = s.Add(Account{ID: "a1", Mode: APIKey, Email: "me@x", Tier: "paid", KeyringRef: "gemini-api-key"})
	_ = s.Add(Account{ID: "a2", Mode: Subscription, Email: "user@example.com"})
	_ = s.Switch("a2")
	_ = s.SetFailover([]string{"a2", "a1"})
	s.SetCeiling("a1", Ceiling{MaxDollars: 12.5})
	s.SetCeiling("a2", Ceiling{StopBeforeFraction: 0.1})
	if err := s.Save(path); err != nil {
		t.Fatal(err)
	}
	// no secret value on disk — only the keyring ref
	b, _ := readFile(path)
	if contains(b, "gemini-api-key") == false {
		t.Error("keyring ref should persist")
	}

	s2, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(s2.List()) != 2 {
		t.Fatalf("reloaded %d accounts", len(s2.List()))
	}
	if a, _ := s2.Active(); a.ID != "a2" {
		t.Errorf("active not restored: %q", a.ID)
	}
	nx, ok := s2.AdvanceFailover()
	if !ok || nx.ID != "a1" {
		t.Errorf("failover chain not restored: %+v ok=%v", nx, ok)
	}
	if c, ok := s2.Ceiling("a1"); !ok || c.MaxDollars != 12.5 {
		t.Errorf("dollar ceiling not restored: %+v ok=%v", c, ok)
	}
	if c, ok := s2.Ceiling("a2"); !ok || c.StopBeforeFraction != 0.1 {
		t.Errorf("fraction ceiling not restored: %+v ok=%v", c, ok)
	}
}

func TestLoadMissingIsEmpty(t *testing.T) {
	s, err := Load(t.TempDir() + "/none.json")
	if err != nil || len(s.List()) != 0 {
		t.Errorf("missing file should load empty, got %d err=%v", len(s.List()), err)
	}
}

func readFile(p string) (string, error) { b, e := osReadFile(p); return string(b), e }

func osReadFile(p string) ([]byte, error) { return os.ReadFile(p) }
func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
