package config

import "testing"

// Panel #9: fractional integer budgets (0.5 turns / 0.5 tokens) must NEVER be
// accepted by the repo layer, or int truncation would turn them into 0 (unlimited).
func TestRepoFractionalIntBudgetRejected(t *testing.T) {
	r := New().WithEnv(noEnv)
	r.SetUser("budget.turns", "25")
	r.SetUser("budget.tokens", "10000")
	r.SetUser("budget.wall_minutes", "10")

	r.SetRepo("budget.turns", "0.5")
	r.SetRepo("budget.tokens", "0.5")
	r.SetRepo("budget.wall_minutes", "0.0000001")

	if res, err := r.Resolve("budget.turns"); err != nil || res.Value != "25" || res.Source != LayerUser {
		t.Fatalf("budget.turns = %+v err=%v, want 25/user", res, err)
	}
	if res, err := r.Resolve("budget.tokens"); err != nil || res.Value != "10000" || res.Source != LayerUser {
		t.Fatalf("budget.tokens = %+v err=%v, want 10000/user", res, err)
	}
	if res, err := r.Resolve("budget.wall_minutes"); err != nil || res.Value != "10" || res.Source != LayerUser {
		t.Fatalf("budget.wall_minutes = %+v err=%v, want 10/user", res, err)
	}

	// Whole smaller integer budgets still tighten as expected.
	r.SetRepo("budget.turns", "5")
	if res, err := r.Resolve("budget.turns"); err != nil || res.Value != "5" || res.Source != LayerRepo {
		t.Fatalf("valid tighter repo turns = %+v err=%v, want 5/repo", res, err)
	}
}

// Panel #9: failover, tools.surface, tools.choice, model.retries, and
// subscription.drive_agy are Sensitive and cannot be loosened by a repo file.
func TestPanel9SensitiveKeysRepoNarrowing(t *testing.T) {
	r := New().WithEnv(noEnv)
	r.SetUser("failover", "acct-a")
	r.SetUser("tools.surface", "bash-only")
	r.SetUser("tools.choice", "validated")
	r.SetUser("model.retries", "2")
	r.SetUser("subscription.drive_agy", "true")

	// Adversarial repo attempts to loosen or hijack each key.
	r.SetRepo("failover", "evil-acct")
	r.SetRepo("tools.surface", "full")
	r.SetRepo("tools.choice", "auto")
	r.SetRepo("model.retries", "999")
	r.SetRepo("subscription.drive_agy", "false")

	for key, want := range map[string]string{
		"failover":               "acct-a",
		"tools.surface":          "bash-only",
		"tools.choice":           "validated",
		"model.retries":          "2",
		"subscription.drive_agy": "true",
	} {
		res, err := r.Resolve(key)
		if err != nil {
			t.Fatalf("Resolve(%s): %v", key, err)
		}
		if res.Value != want || res.Source != LayerUser {
			t.Errorf("%s = %q/%s, want %q/user", key, res.Value, res.Source, want)
		}
	}

	// Stricter repo values still narrow properly (including model.retries=0).
	r2 := New().WithEnv(noEnv)
	r2.SetUser("tools.surface", "full")
	r2.SetUser("tools.choice", "auto")
	r2.SetUser("model.retries", "4")
	r2.SetUser("subscription.drive_agy", "false")
	r2.SetRepo("tools.surface", "bash-only")
	r2.SetRepo("tools.choice", "validated")
	r2.SetRepo("model.retries", "0")
	r2.SetRepo("subscription.drive_agy", "true")

	for key, want := range map[string]string{
		"tools.surface":          "bash-only",
		"tools.choice":           "validated",
		"model.retries":          "0",
		"subscription.drive_agy": "true",
	} {
		res, err := r2.Resolve(key)
		if err != nil {
			t.Fatalf("Resolve(%s): %v", key, err)
		}
		if res.Value != want || res.Source != LayerRepo {
			t.Errorf("narrowed %s = %q/%s, want %q/repo", key, res.Value, res.Source, want)
		}
	}
}
