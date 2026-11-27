package prompt

import (
	"strings"
	"testing"
)

// PROMPT-1: ten sections in order.
func TestSectionsOrder(t *testing.T) {
	s := Sections(false)
	if len(s) != 11 {
		t.Fatalf("got %d sections, want 11", len(s))
	}
	for i, sec := range s {
		if sec.Number != i+1 {
			t.Errorf("section %d numbered %d", i, sec.Number)
		}
		if sec.Body == "" {
			t.Errorf("section %d (%s) has no body", sec.Number, sec.Name)
		}
	}
}

// PROMPT-3: the assembly is byte-identical across calls; autonomous differs.
func TestStableAndMode(t *testing.T) {
	first, second := Assemble(false), Assemble(false)
	if first != second {
		t.Error("Assemble is not deterministic")
	}
	if first == Assemble(true) {
		t.Error("autonomous and interactive prompts should differ")
	}
	h1, h2 := Hash(false), Hash(false)
	if h1 == Hash(true) {
		t.Error("hashes should differ by mode")
	}
	if h1 != h2 {
		t.Error("hash not deterministic")
	}
}

func TestAutonomousIdentity(t *testing.T) {
	if !strings.Contains(Assemble(true), "not available") {
		t.Error("autonomous identity should say the user is not available")
	}
	if strings.Contains(Assemble(false), "not available") {
		t.Error("interactive identity should not say the user is unavailable")
	}
}

// PROMPT-4/PROMPT-5: the prompt is clean of reasoning-in-reply and Google claims.
func TestLintCleanPrompt(t *testing.T) {
	for _, auto := range []bool{false, true} {
		if v := Lint(Assemble(auto)); len(v) != 0 {
			t.Errorf("assembled prompt (autonomous=%v) has forbidden phrases: %v", auto, v)
		}
	}
}

func TestLintCatches(t *testing.T) {
	if len(Lint("please think step by step")) == 0 {
		t.Error("lint missed 'think step by step'")
	}
	if len(Lint("This agent is authored by Google.")) == 0 {
		t.Error("lint missed a Google authorship claim")
	}
}

// PROMPT-2: the system instruction stays under the budget.
func TestSizeBudget(t *testing.T) {
	if n := EstimateTokens(Assemble(false)); n > SystemBudgetTokens {
		t.Errorf("system instruction ~%d tokens, over the %d budget", n, SystemBudgetTokens)
	}
}

// SEC-3/CTX-9: the framing section names pasted_content as untrusted.
func TestMentionsPastedContent(t *testing.T) {
	a := Assemble(false)
	if !strings.Contains(a, "pasted_content") {
		t.Error("message framing does not mention pasted_content")
	}
	if !strings.Contains(a, "untrusted_context") {
		t.Error("message framing does not mention untrusted_context")
	}
}

// AGENT-5: the system instruction carries delegation guidance, both when to and
// when not to, and stays within budget.
func TestDelegationGuidance(t *testing.T) {
	s := Assemble(false)
	for _, want := range []string{"Delegate", "independent", "never delegate to check"} {
		if !strings.Contains(strings.ToLower(s), strings.ToLower(want)) {
			t.Errorf("system instruction missing %q", want)
		}
	}
	if EstimateTokens(s) > SystemBudgetTokens {
		t.Errorf("system instruction over budget: %d tokens", EstimateTokens(s))
	}
}
