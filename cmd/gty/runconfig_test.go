package main

import (
	"testing"
	"time"

	gloop "github.com/fledgeling-co/gravity/internal/loop"
	"github.com/fledgeling-co/gravity/internal/tools"
)

// The run settings reach the loop from config (here the env layer): budgets
// (LOOP-4), the tool surface (TOOL-6/7), the per-model plan offering (PLAN-2)
// and per-phase thinking (LOOP-8).
func TestRunConfigFromSettings(t *testing.T) {
	t.Setenv("GRAVITY_BUDGET_TURNS", "7")
	t.Setenv("GRAVITY_BUDGET_TOKENS", "1000")
	t.Setenv("GRAVITY_BUDGET_DOLLARS", "1.5")
	t.Setenv("GRAVITY_BUDGET_WALL_MINUTES", "2")
	b := runBudget()
	if b != (gloop.Budget{MaxTurns: 7, MaxTokens: 1000, MaxDollars: 1.5, MaxWall: 2 * time.Minute}) {
		t.Fatalf("budget = %+v", b)
	}

	t.Setenv("GRAVITY_TOOLS_SURFACE", "bash-only")
	t.Setenv("GRAVITY_TOOLS_CHOICE", "validated")
	t.Setenv("GRAVITY_PLAN_OFFER_MODELS", "gemini-4-neon=false")
	s := runSurface(nil, "gemini-4-neon")
	if !s.BashOnly || s.Choice != tools.ChoiceValidated || !s.HidePlan {
		t.Fatalf("surface = %+v, want bash-only, validated, plan hidden for neon", s)
	}
	if runSurface(nil, "gemini-4-argon").HidePlan {
		t.Fatal("the plan offering override for one model applied to another")
	}

	t.Setenv("GRAVITY_THINKING_VERIFY", "high")
	if pt := phaseThinking(); pt[gloop.PhaseVerify] != "high" || len(pt) != 1 {
		t.Fatalf("phase thinking = %v", pt)
	}
	if modelPrice("gemini-4-argon") == nil || modelPrice("not-a-model") != nil {
		t.Fatal("modelPrice should price a registry model and only those")
	}
}
