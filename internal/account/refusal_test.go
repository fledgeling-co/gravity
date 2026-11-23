package account

import "testing"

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
