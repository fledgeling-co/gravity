package tools

// Tool-choice mode (TOOL-6), the bash-only surface (TOOL-7), and the built-in
// Gemini tools' defaults (TOOL-3).

// ToolChoice is the tool-choice mode sent to the model (TOOL-6). Gemini documents
// auto, any, none and validated.
type ToolChoice string

const (
	ChoiceAuto      ToolChoice = "auto"
	ChoiceAny       ToolChoice = "any"
	ChoiceNone      ToolChoice = "none"
	ChoiceValidated ToolChoice = "validated"
)

// Valid reports whether c is a known tool-choice mode.
func (c ToolChoice) Valid() bool {
	switch c {
	case ChoiceAuto, ChoiceAny, ChoiceNone, ChoiceValidated:
		return true
	}
	return false
}

// PreferredChoice returns the tool-choice to use (TOOL-6): validated when the
// model supports it, so arguments match the declared schema, else auto.
func PreferredChoice(supportsValidated bool) ToolChoice {
	if supportsValidated {
		return ChoiceValidated
	}
	return ChoiceAuto
}

// BashOnlyTools is the minimal bash-only action surface (TOOL-7): run_command
// plus view_file, for models that do better with it.
var BashOnlyTools = []string{"run_command", "view_file"}

// BashOnlySurface returns the bash-only tool surface (TOOL-7).
func BashOnlySurface() []string { return append([]string{}, BashOnlyTools...) }

// CodeExecutionDefault is whether the google code_execution built-in is on by
// default (TOOL-3): off until GEM-6 confirms it combines with function
// declarations and does not collide with Gravity's own sandboxed shell.
const CodeExecutionDefault = false

// BuiltinTools returns the Gemini built-in tools declared alongside Gravity's
// functions (TOOL-3): google_search and url_context always; code_execution only
// when enabled.
func BuiltinTools(r *Registry, codeExecutionEnabled bool) []string {
	var out []string
	for _, t := range r.All() {
		if t.Source == SourceGeminiBuiltin {
			out = append(out, t.Name)
		}
	}
	if codeExecutionEnabled {
		out = append(out, "code_execution")
	}
	return out
}
