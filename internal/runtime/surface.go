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
	// Extra are the run's further declarations: MCP server tools, lsp_query,
	// memory tools, and delegate.
	Extra []tools.FunctionDeclaration
	// AllowedFilter, when non-empty, restricts both declared tools and executor
	// dispatch to the named tool allowlist (`--allowed-tools`, CLI-9).
	AllowedFilter []string
	// DisallowedFilter excludes named tools from both declarations and executor
	// dispatch (`--disallowed-tools`, CLI-9).
	DisallowedFilter []string
}

// Declarations returns the function declarations this surface offers, in the
// fixed order the core tools are declared, then the extras, filtered by
// AllowedFilter and DisallowedFilter.
func (s ToolSurface) Declarations() []tools.FunctionDeclaration {
	allowSet := toNameSet(s.AllowedFilter)
	denySet := toNameSet(s.DisallowedFilter)
	permitted := func(name string) bool {
		if len(allowSet) > 0 && !allowSet[name] {
			return false
		}
		if len(denySet) > 0 && denySet[name] {
			return false
		}
		return true
	}

	var out []tools.FunctionDeclaration
	for _, d := range tools.FunctionDeclarations() {
		if s.BashOnly && !bashOnly(d.Name) {
			continue
		}
		if s.HidePlan && d.Name == "update_plan" {
			continue
		}
		if !permitted(d.Name) {
			continue
		}
		out = append(out, d)
	}
	if !s.BashOnly {
		for _, d := range s.Extra {
			if !permitted(d.Name) {
				continue
			}
			out = append(out, d)
		}
	}
	return out
}

// AllowedTools is the executor allowlist that matches the declarations: the
// bash-only pair, an explicit `--allowed-tools` filter (intersected with
// bash-only when both are set), or nil (every non-disallowed tool).
func (s ToolSurface) AllowedTools() map[string]bool {
	if !s.BashOnly && len(s.AllowedFilter) == 0 {
		return nil
	}
	denySet := toNameSet(s.DisallowedFilter)
	allow := map[string]bool{}
	if s.BashOnly {
		filterSet := toNameSet(s.AllowedFilter)
		for _, n := range tools.BashOnlySurface() {
			if len(filterSet) > 0 && !filterSet[n] {
				continue
			}
			if !denySet[n] {
				allow[n] = true
			}
		}
		return allow
	}
	for _, n := range s.AllowedFilter {
		n = strings.TrimSpace(n)
		if n != "" && !denySet[n] {
			allow[n] = true
		}
	}
	return allow
}

// DisallowedTools returns the executor denylist from `--disallowed-tools`, or
// nil when unset.
func (s ToolSurface) DisallowedTools() map[string]bool {
	if len(s.DisallowedFilter) == 0 {
		return nil
	}
	return toNameSet(s.DisallowedFilter)
}

func toNameSet(names []string) map[string]bool {
	if len(names) == 0 {
		return nil
	}
	out := make(map[string]bool, len(names))
	for _, n := range names {
		if n = strings.TrimSpace(n); n != "" {
			out[n] = true
		}
	}
	return out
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
