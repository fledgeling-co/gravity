package account

import (
	"strings"
	"testing"
)

// AUTH-11: every recognised refusal ends the turn and never swaps backend.
func TestRefusalsAreTerminalNoSwap(t *testing.T) {
	for _, r := range AllRefusals {
		d := DecideRefusal(r)
		if !d.Terminal {
			t.Errorf("%s should be terminal", r)
		}
		if d.SwapBackend {
			t.Errorf("%s must not swap backend (AUTH-11)", r)
		}
		if d.Fix == "" {
			t.Errorf("%s should carry a fix", r)
		}
	}
}

func TestUnknownRefusalStillTerminal(t *testing.T) {
	d := DecideRefusal("WHO_KNOWS")
	if !d.Terminal || d.SwapBackend || d.Fix == "" {
		t.Errorf("unknown refusal = %+v", d)
	}
	if RefusalReason("WHO_KNOWS").Known() {
		t.Error("unknown refusal reported known")
	}
}

// TOS_VIOLATION is a recognised, terminal, non-swapping refusal (AUTH-13a).
func TestTOSViolationRefusal(t *testing.T) {
	if !RefusalTOSViolation.Known() {
		t.Fatal("TOS_VIOLATION must be a recognised refusal")
	}
	d := DecideRefusal(RefusalTOSViolation)
	if !d.Terminal || d.SwapBackend {
		t.Errorf("a ToS refusal must be terminal and never swap backend: %+v", d)
	}
	if d.Fix == "" || !strings.Contains(d.Fix, "appeal") {
		t.Errorf("the fix should mention appealing: %q", d.Fix)
	}
}

// The account latch survives a round-trip and is cleared by ClearTOSDisabled.
func TestTOSDisabledLatch(t *testing.T) {
	s := New()
	_ = s.Add(Account{ID: "a1", Mode: Subscription, Email: "x"})
	if !s.MarkTOSDisabled("a1") {
		t.Fatal("mark should find the account")
	}
	a, _ := s.Active()
	if !a.TOSDisabled {
		t.Error("the active account should read as TOS-disabled after marking")
	}
	if !s.ClearTOSDisabled("a1") {
		t.Fatal("clear should find the account")
	}
	a, _ = s.Active()
	if a.TOSDisabled {
		t.Error("the latch should be cleared")
	}
}
