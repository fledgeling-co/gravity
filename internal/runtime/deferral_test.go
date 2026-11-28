package runtime

import (
	"context"
	"strings"
	"testing"

	"github.com/fledgeling-co/gravity/internal/tools"
)

// EXT-3: at or below the threshold every MCP tool is declared; above it the model
// gets tool_search + mcp_invoke and the tools move to the deferred index.
func TestApplyMCPDeferral(t *testing.T) {
	small := make([]tools.FunctionDeclaration, 5)
	for i := range small {
		small[i] = tools.FunctionDeclaration{Name: "srv__t" + string(rune('a'+i))}
	}
	decls, deferred := applyMCPDeferral(small)
	if len(decls) != 5 || len(deferred) != 0 {
		t.Errorf("below threshold: declare all, defer none; got %d decls, %d deferred", len(decls), len(deferred))
	}

	big := make([]tools.FunctionDeclaration, DeferThreshold+5)
	for i := range big {
		big[i] = tools.FunctionDeclaration{Name: "srv__tool" + string(rune('a'+i%26)), Description: "does thing " + string(rune('a'+i%26))}
	}
	decls, deferred = applyMCPDeferral(big)
	if len(decls) != 2 || len(deferred) != len(big) {
		t.Fatalf("above threshold: declare tool_search+mcp_invoke, defer all; got %d decls, %d deferred", len(decls), len(deferred))
	}
	names := decls[0].Name + "," + decls[1].Name
	if !strings.Contains(names, "tool_search") || !strings.Contains(names, "mcp_invoke") {
		t.Errorf("deferred declarations should be tool_search + mcp_invoke, got %s", names)
	}
}

// tool_search searches the deferred index and returns matches; mcp_invoke routes
// to a deferred tool by name even though it was never declared.
func TestToolSearchAndInvoke(t *testing.T) {
	e, _ := newExec(t)
	e.MCPDeferred = []MCPToolDoc{
		{Name: "weather__forecast", Description: "get the weather forecast for a city"},
		{Name: "repo__search", Description: "search the git repository"},
	}
	r := e.Execute(context.Background(), call("tool_search", map[string]any{"query": "weather forecast"}))
	if r.IsError || !strings.Contains(r.Output, "weather__forecast") {
		t.Errorf("tool_search should find the weather tool: %+v", r)
	}
	if strings.Contains(r.Output, "repo__search") && strings.Index(r.Output, "weather__forecast") > strings.Index(r.Output, "repo__search") {
		t.Error("the weather tool should rank above the unrelated repo tool")
	}
	// a query matching nothing says so
	if r := e.Execute(context.Background(), call("tool_search", map[string]any{"query": "zzz"})); r.IsError || !strings.Contains(r.Output, "no MCP tool matched") {
		t.Errorf("a non-matching query should report no match: %+v", r)
	}
	// mcp_invoke on an unknown name errors with guidance
	if r := e.Execute(context.Background(), call("mcp_invoke", map[string]any{"name": "nope__x"})); !r.IsError || !strings.Contains(r.Output, "tool_search") {
		t.Errorf("mcp_invoke on an unknown tool should error and point to tool_search: %+v", r)
	}
}
