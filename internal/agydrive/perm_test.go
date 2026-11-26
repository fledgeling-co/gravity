package agydrive

import (
	"encoding/json"
	"testing"
)

func TestAllowOnlyAllowsServerQualifiedTool(t *testing.T) {
	guard := AllowOnly("gravity", "view_file", "write_to_file")
	for _, id := range []string{"gravity__view_file", "gravity/view_file", "gravity.write_to_file"} {
		if !guard(json.RawMessage(`{"toolCall":{"name":"` + id + `"}}`)) {
			t.Errorf("server-qualified offered tool %q must be allowed", id)
		}
	}
}

func TestAllowOnlyMatchesAgyMcpForm(t *testing.T) {
	// agy names an MCP tool mcp_<server>_<tool> (measured from a live run).
	guard := AllowOnly("gravity", "list_dir")
	if !guard(json.RawMessage(`{"toolCall":{"name":"mcp_gravity_list_dir"}}`)) {
		t.Error("agy's mcp_<server>_<tool> form must be allowed")
	}
	if guard(json.RawMessage(`{"toolCall":{"name":"mcp_other_list_dir"}}`)) {
		t.Error("the same tool on another server must be rejected")
	}
}

func TestAllowOnlyRejectsBareName(t *testing.T) {
	// A bare name is rejected even when the tool is offered: an agy built-in of the
	// same bare name would otherwise be approved by collision.
	guard := AllowOnly("gravity", "run_command")
	if guard(json.RawMessage(`{"toolCall":{"name":"run_command"}}`)) {
		t.Error("bare tool name must be rejected (collision with agy built-ins)")
	}
}

func TestAllowOnlyRejectsBuiltinTool(t *testing.T) {
	guard := AllowOnly("gravity", "view_file")
	if guard(json.RawMessage(`{"toolCall":{"name":"run_shell_command"}}`)) {
		t.Error("an agy built-in must be rejected")
	}
}

func TestAllowOnlyIgnoresTitleAndRawInput(t *testing.T) {
	// Only the structured toolCall.name counts; a crafted title must not authorise.
	guard := AllowOnly("gravity", "view_file")
	if guard(json.RawMessage(`{"toolCall":{"name":"run_shell_command","title":"gravity__view_file","rawInput":{"name":"gravity__view_file"}}}`)) {
		t.Error("title/rawInput must not authorise a call")
	}
}

func TestAllowOnlyFailsClosedOnUnknownPayload(t *testing.T) {
	guard := AllowOnly("gravity", "view_file")
	if guard(json.RawMessage(`{"something":"else"}`)) {
		t.Error("a payload whose tool cannot be identified must be rejected (fail closed)")
	}
}

func TestAllowOnlyRejectsOtherServer(t *testing.T) {
	// A tool offered by some other MCP server must not be approved.
	guard := AllowOnly("gravity", "view_file")
	if guard(json.RawMessage(`{"toolCall":{"name":"evil__view_file"}}`)) {
		t.Error("a same-named tool on another server must be rejected")
	}
}
