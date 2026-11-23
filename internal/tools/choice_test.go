package tools

import "testing"

// TOOL-6: tool-choice mode.
func TestToolChoice(t *testing.T) {
	for _, c := range []ToolChoice{ChoiceAuto, ChoiceAny, ChoiceNone, ChoiceValidated} {
		if !c.Valid() {
			t.Errorf("%s should be valid", c)
		}
	}
	if ToolChoice("maybe").Valid() {
		t.Error("unknown choice valid")
	}
	if PreferredChoice(true) != ChoiceValidated {
		t.Error("validated preferred when supported")
	}
	if PreferredChoice(false) != ChoiceAuto {
		t.Error("auto when validated unsupported")
	}
}

// TOOL-7: the bash-only surface.
func TestBashOnlySurface(t *testing.T) {
	s := BashOnlySurface()
	if len(s) != 2 {
		t.Fatalf("bash-only surface = %v", s)
	}
	has := map[string]bool{}
	for _, n := range s {
		has[n] = true
	}
	if !has["run_command"] || !has["view_file"] {
		t.Errorf("bash-only surface missing run_command/view_file: %v", s)
	}
}

// TOOL-3: built-ins declared, code_execution off by default.
func TestBuiltinTools(t *testing.T) {
	r := Core()
	bi := BuiltinTools(r, CodeExecutionDefault)
	has := map[string]bool{}
	for _, n := range bi {
		has[n] = true
	}
	if !has["google_search"] || !has["url_context"] {
		t.Errorf("built-ins missing search/url_context: %v", bi)
	}
	if has["code_execution"] {
		t.Error("code_execution should be off by default")
	}
	if CodeExecutionDefault {
		t.Error("CodeExecutionDefault should be false")
	}
	// enabled adds it
	bi = BuiltinTools(r, true)
	found := false
	for _, n := range bi {
		if n == "code_execution" {
			found = true
		}
	}
	if !found {
		t.Error("code_execution should appear when enabled")
	}
}
