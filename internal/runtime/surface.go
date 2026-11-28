package runtime

import (
	"strings"

	"github.com/fledgeling-co/gravity/internal/tools"
)

// ToolSurface is what the model is offered on each request: which tools are
// declared and how it may call them. One value drives both the request (the
// declarations and tool config) and the executor (which calls it will run), so
// a model cannot call a tool the run did not offer.
type ToolSurface struct {
	// BashOnly declares only run_command and view_file (TOOL-7), the action
	// surface some models do better with; extra tools are not declared.
	BashOnly bool
	// HidePlan leaves update_plan undeclared (PLAN-2): whether it is offered is a
	// per-model policy. The zero value offers it.
	HidePlan bool
	// Choice is the function-calling mode (TOOL-6): "" or auto lets the model
	// decide; validated constrains arguments to the declared schema.
	Choice tools.ToolChoice
	// Extra are the run's further declarations: MCP server tools and delegate.
	Extra []tools.FunctionDeclaration
}

// Declarations returns the function declarations this surface offers, in the
// fixed order the core tools are declared, then the extras.
func (s ToolSurface) Declarations() []tools.FunctionDeclaration {
	var out []tools.FunctionDeclaration
	for _, d := range tools.FunctionDeclarations() {
		if s.BashOnly && !bashOnly(d.Name) {
			continue
		}
		if s.HidePlan && d.Name == "update_plan" {
			continue
		}
		out = append(out, d)
	}
	if !s.BashOnly {
		out = append(out, s.Extra...)
	}
	return out
}

// AllowedTools is the executor allowlist that matches the declarations: the
// bash-only pair, or nil (every tool) for the full surface.
func (s ToolSurface) AllowedTools() map[string]bool {
	if !s.BashOnly {
		return nil
	}
	allow := map[string]bool{}
	for _, n := range tools.BashOnlySurface() {
		allow[n] = true
	}
	return allow
}

func bashOnly(name string) bool {
	for _, n := range tools.BashOnlyTools {
		if n == name {
			return true
		}
	}
	return false
}

// functionCallingConfig is toolConfig.functionCallingConfig on the public API.
type functionCallingConfig struct {
	Mode string `json:"mode"`
}

// callingConfig returns the function-calling config for the choice, or nil for
// the API default (auto).
func (s ToolSurface) callingConfig() *functionCallingConfig {
	if s.Choice == "" || s.Choice == tools.ChoiceAuto {
		return nil
	}
	return &functionCallingConfig{Mode: strings.ToUpper(string(s.Choice))} // the API's enum names are upper case
}
