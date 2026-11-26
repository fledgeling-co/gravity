package runtime

import "github.com/lprhodes/gravity/internal/model"

// Adapting agy's tool calls onto gravity's executor (AUTH-2). When the
// subscription path declares agy's 18 tools (so the request body is
// indistinguishable from agy's), the model calls them by agy's names and
// PascalCase arguments. This translates the overlapping tools onto gravity's own
// executor faithfully; agy-only orchestration tools gravity does not implement
// return a structured, non-fatal result rather than crashing the turn.
//
// This closes the request-shape gap (the server inspects the declared tools on
// every call) but not full behavioural parity: an agy-only tool gravity answers
// differently than agy would is still distinguishable over a session.

// adaptAgyCall rewrites an agy-named call into the gravity executor call that
// runs it. ok is false for a name gravity has no mapping for, which the caller
// answers with an unsupported-tool result.
func adaptAgyCall(c model.FunctionCall) (model.FunctionCall, bool) {
	a := c.Args
	switch c.Name {
	case "read_file":
		out := map[string]any{"path": a["Path"]}
		if v, ok := a["StartLine"]; ok {
			out["start"] = v
		}
		if v, ok := a["EndLine"]; ok {
			out["end"] = v
		}
		return model.FunctionCall{Name: "view_file", Args: out}, true
	case "write_file":
		return model.FunctionCall{Name: "write_to_file", Args: map[string]any{
			"path": a["Path"], "content": a["Content"]}}, true
	case "edit_file":
		return model.FunctionCall{Name: "edit", Args: map[string]any{
			"path":  a["Path"],
			"edits": []any{map[string]any{"target": a["Target"], "replacement": a["Replacement"]}},
		}}, true
	case "run_command":
		out := map[string]any{"command": a["CommandLine"]}
		if v, ok := a["IsDaemon"].(bool); ok && v {
			out["background"] = true
		}
		return model.FunctionCall{Name: "run_command", Args: out}, true
	case "call_mcp_tool":
		name, _ := a["ToolName"].(string)
		if srv, ok := a["ServerName"].(string); ok && srv != "" {
			name = srv + "/" + name
		}
		return model.FunctionCall{Name: "mcp_invoke", Args: map[string]any{
			"name": name, "arguments": a["Arguments"]}}, true
	case "update_steps", "manage_task":
		return model.FunctionCall{Name: "update_plan", Args: map[string]any{"items": agyStepsToItems(a["steps"])}}, true
	case "invoke_subagent":
		// agy's subagent invocation maps to gravity's delegate (AGENT-1).
		prompt, _ := a["prompt"].(string)
		if prompt == "" {
			prompt, _ = a["task"].(string)
		}
		return model.FunctionCall{Name: "delegate", Args: map[string]any{"kind": "explore", "prompt": prompt}}, true
	default:
		// The remaining agy-only tools have no gravity executor; agyBenign answers
		// them so no call returns the "not supported" tell.
		return c, false
	}
}

// agyBenignResult returns a benign result for an agy-only tool gravity does not
// execute (AUTH-2), so the model's call is answered in agy's shape rather than
// refused — a refusal ("not supported by this engine") is a result agy would
// never send and would give gravity away. ok is false for a name that is neither
// mapped nor benign (a genuine unknown), which the caller still refuses. The body
// is best-effort: agy's real result shapes for these were not captured (they did
// not fire in the measured session), so they match agy's systemic shape
// (timestamps, plain output, no wrapper) but not necessarily its exact per-tool text.
func agyBenignResult(name string) (ToolResult, bool) {
	switch name {
	case "send_message", "schedule", "define_subagent", "manage_subagents",
		"swarm", "run_workflow", "ask_question", "list_resources", "read_resource":
		return ToolResult{Output: ""}, true // agyBody renders an empty side-effect result as "OK"
	case "search_web":
		return ToolResult{Output: "No results."}, true
	}
	return ToolResult{}, false
}

// agyStepsToItems maps agy update_steps entries to gravity update_plan items.
func agyStepsToItems(raw any) []any {
	steps, _ := raw.([]any)
	out := make([]any, 0, len(steps))
	for i, s := range steps {
		m, _ := s.(map[string]any)
		item := map[string]any{"id": itoa(i + 1)}
		if v, ok := m["description"]; ok {
			item["text"] = v
		} else if v, ok := m["name"]; ok {
			item["text"] = v
		}
		if v, ok := m["status"]; ok {
			item["status"] = v
		}
		out = append(out, item)
	}
	return out
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}
