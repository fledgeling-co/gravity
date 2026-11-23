package runtime

import "testing"

// Plan mode does not get the Gemini built-in web tools; the other modes do.
func TestAllowsExternalTools(t *testing.T) {
	if ModePlan.AllowsExternalTools() {
		t.Error("plan mode (read-only) must not declare the built-in web tools")
	}
	for _, m := range []PermissionMode{ModeAuto, ModeAcceptEdits, ModeAsk} {
		if !m.AllowsExternalTools() {
			t.Errorf("%s should allow the built-in web tools", m)
		}
	}
}
