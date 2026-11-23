// Package tools is Gravity's tool registry (PRD §9). Every tool is in exactly
// one gating class — always, policy, deferred or off (TOOL-1, §9.0) — and the
// declarations are fixed in content and order for a session and sent with every
// request (TOOL-2), because the transport does not store them. Tool output is
// capped, with the overflow going to an artifact (TOOL-4).
package tools

// Gating is a tool's gating class (§9.0).
type Gating string

const (
	GatingAlways   Gating = "always"   // declared every turn
	GatingPolicy   Gating = "policy"   // declared, but a call needs the mode or a rule (§12.2)
	GatingDeferred Gating = "deferred" // not declared until tool_search loads it (EXT-3)
	GatingOff      Gating = "off"      // declared only when a flag/surface turns it on
)

// Source is where a tool comes from.
type Source string

const (
	SourceCore          Source = "core"
	SourceGeminiBuiltin Source = "gemini-builtin"
	SourceGeminiAPI     Source = "gemini-api"
	SourceMCP           Source = "mcp"
	SourceSkill         Source = "skill"
)

// Tool is a declarable tool.
type Tool struct {
	Name        string
	Description string
	Gating      Gating
	Source      Source
}

// Registry holds tools in a fixed registration order (TOOL-2).
type Registry struct {
	order  []string
	byName map[string]Tool
	loaded map[string]bool // deferred tools that tool_search has loaded
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry {
	return &Registry{byName: map[string]Tool{}, loaded: map[string]bool{}}
}

// Register adds a tool, preserving first-registration order (TOOL-2). A repeat
// name overwrites the definition but keeps its position.
func (r *Registry) Register(t Tool) {
	if _, ok := r.byName[t.Name]; !ok {
		r.order = append(r.order, t.Name)
	}
	r.byName[t.Name] = t
}

// Get returns a tool by name.
func (r *Registry) Get(name string) (Tool, bool) { t, ok := r.byName[name]; return t, ok }

// Load marks a deferred tool as loaded so it joins the declared surface (EXT-3).
func (r *Registry) Load(name string) { r.loaded[name] = true }

// All returns every registered tool in order.
func (r *Registry) All() []Tool {
	out := make([]Tool, 0, len(r.order))
	for _, n := range r.order {
		out = append(out, r.byName[n])
	}
	return out
}

// Declarations returns the tools sent to the model this turn, in fixed order
// (TOOL-2): the always and policy tools, plus any loaded deferred tools. Off and
// unloaded-deferred tools are not declared.
func (r *Registry) Declarations() []Tool {
	var out []Tool
	for _, n := range r.order {
		t := r.byName[n]
		switch t.Gating {
		case GatingAlways, GatingPolicy:
			out = append(out, t)
		case GatingDeferred:
			if r.loaded[n] {
				out = append(out, t)
			}
		}
	}
	return out
}

// Core builds the registry with the 14 core tools (TOOL-1, §9.1), gated per §9.0.
func Core() *Registry {
	r := NewRegistry()
	core := []Tool{
		{"view_file", "Read a file or a line range", GatingAlways, SourceCore},
		{"view_file_outline", "List a file's symbols with line numbers", GatingAlways, SourceCore},
		{"grep_search", "Regex search across the workspace", GatingAlways, SourceCore},
		{"find_by_name", "Find files by glob", GatingAlways, SourceCore},
		{"list_dir", "List a directory", GatingAlways, SourceCore},
		{"edit", "Change an existing file", GatingPolicy, SourceCore},
		{"write_to_file", "Create a file, or replace one already read", GatingPolicy, SourceCore},
		{"run_command", "Run a shell command", GatingPolicy, SourceCore},
		{"command_status", "Output or exit status of a background command", GatingPolicy, SourceCore},
		{"google_search", "Web search", GatingAlways, SourceGeminiBuiltin},
		{"url_context", "Read URLs", GatingAlways, SourceGeminiBuiltin},
		{"update_plan", "Maintain the plan", GatingPolicy, SourceCore},
		{"update_topic", "Report the current phase to the user", GatingAlways, SourceCore},
		{"delegate", "Start a subagent", GatingOff, SourceCore},
	}
	for _, t := range core {
		r.Register(t)
	}
	return r
}
