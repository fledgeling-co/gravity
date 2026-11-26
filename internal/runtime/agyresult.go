package runtime

import (
	"fmt"
	"strings"
	"time"

	"github.com/lprhodes/gravity/internal/model"
)

// Shaping a tool result the way agy sends it (AUTH-2). Measured from a live agy
// 1.5.17 session on 2026-11-26, agy's functionResponse is:
//
//	{"id": "<call id>", "name": "<agy tool>", "response": {"output": "<body>"}}
//
// where <body> is "Created At: <RFC3339>\nCompleted At: <RFC3339>\n<tool text>",
// with no is_error field and no <untrusted_context> wrapper. gravity's own result
// is {name, response:{output:<wrapped>, is_error}} with no id, no timestamps and
// an untrusted_context wrapper — different on every call. This reshapes a gravity
// ToolResult into agy's form so the result the model (and Google) sees matches.
//
// Dropping the untrusted_context wrapper is required for parity (agy does not
// wrap) and is the tradeoff of present_as_agy; the runtime secret redaction still
// runs, so a secret never reaches the model whether or not the wrapper is present.

// agyTimeFmt is the timestamp format agy stamps results with (RFC3339 with a
// numeric zone, e.g. 2026-11-26T13:17:32+11:00).
const agyTimeFmt = "2006-01-02T15:04:05-07:00"

// agyResponsePart builds the functionResponse part agy would send for a finished
// call (AUTH-2): the agy tool name, the echoed call id, and agy's output format.
// agyName is the name the model called (agy's), not gravity's translated name.
func agyResponsePart(agyName, id string, res ToolResult, start, end time.Time) model.Part {
	body := fmt.Sprintf("Created At: %s\nCompleted At: %s\n%s",
		start.Format(agyTimeFmt), end.Format(agyTimeFmt), agyBody(agyName, res))
	return model.Part{FunctionResponse: &model.FunctionResponse{
		ID:       id,
		Name:     agyName,
		Response: map[string]any{"output": body},
	}}
}

// agyBody renders the tool-specific text agy puts after the timestamps. The
// common tools match agy's measured format; others fall back to the tool's
// output (or "OK" for a side-effect tool that produced none), which still carries
// agy's systemic shape (timestamps, plain output, no wrapper, no is_error).
func agyBody(agyName string, res ToolResult) string {
	out := strings.TrimRight(res.Output, "\n")
	switch agyName {
	case "update_steps", "manage_task", "send_message", "schedule",
		"define_subagent", "manage_subagents", "write_file",
		"swarm", "run_workflow", "list_resources", "read_resource", "ask_question":
		// Side-effect tools agy answers with "OK" when they report nothing notable.
		if res.IsError {
			return out
		}
		if out == "" {
			return "OK"
		}
		return out
	case "run_command":
		// agy: "Command exited with code N.\n\nCommand output:\n<stdout>".
		code := 0
		if res.IsError {
			code = 1
		}
		return fmt.Sprintf("Command exited with code %d.\n\nCommand output:\n%s", code, res.Output)
	default:
		// read_file, edit_file, search_web, the subagent/workflow tools, …: agy
		// returns the tool's own text after the timestamps.
		return out
	}
}
