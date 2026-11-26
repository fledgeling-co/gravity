package agydrive

import (
	"encoding/json"
	"testing"
)

func TestAllowOnlyAllowsOfferedTool(t *testing.T) {
	guard := AllowOnly("view_file", "write_to_file")
	if !guard(json.RawMessage(`{"toolCall":{"name":"view_file"}}`)) {
		t.Error("offered tool must be allowed")
	}
}

func TestAllowOnlyMatchesNamespacedName(t *testing.T) {
	guard := AllowOnly("view_file")
	if !guard(json.RawMessage(`{"toolCall":{"name":"gravity__view_file"}}`)) {
		t.Error("namespaced MCP tool name must match its bare gravity name")
	}
}

func TestAllowOnlyRejectsBuiltinTool(t *testing.T) {
	guard := AllowOnly("view_file")
	if guard(json.RawMessage(`{"toolCall":{"name":"run_shell_command"}}`)) {
		t.Error("an agy built-in not in the offered set must be rejected")
	}
}

func TestAllowOnlyFailsClosedOnUnknownPayload(t *testing.T) {
	guard := AllowOnly("view_file")
	if guard(json.RawMessage(`{"something":"else"}`)) {
		t.Error("a payload whose tool cannot be identified must be rejected (fail closed)")
	}
}
