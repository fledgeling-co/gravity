package toolserver

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/fledgeling-co/gravity/internal/tools"
)

// fakeHost records calls and returns scripted results, so the test exercises the
// wire layer without the real executor.
type fakeHost struct {
	calls []string
}

func (h *fakeHost) Tools() []tools.FunctionDeclaration {
	return []tools.FunctionDeclaration{{
		Name:        "echo",
		Description: "echo the text",
		Parameters: tools.Schema{
			Type:       "object",
			Properties: map[string]tools.Schema{"text": {Type: "string", Description: "what to echo"}},
			Required:   []string{"text"},
		},
	}}
}

func (h *fakeHost) Call(_ context.Context, name string, args map[string]any) (string, bool) {
	h.calls = append(h.calls, name)
	switch name {
	case "echo":
		s, _ := args["text"].(string)
		return s, false
	case "boom":
		return "it failed", true
	}
	return "unknown tool: " + name, true
}

// run feeds the lines to Serve and returns each response line decoded.
func run(t *testing.T, host Host, lines ...string) []response {
	t.Helper()
	in := strings.NewReader(strings.Join(lines, "\n") + "\n")
	var out bytes.Buffer
	if err := Serve(context.Background(), in, &out, host); err != nil {
		t.Fatalf("Serve: %v", err)
	}
	var got []response
	for _, l := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		if l == "" {
			continue
		}
		var r response
		if err := json.Unmarshal([]byte(l), &r); err != nil {
			t.Fatalf("decode response %q: %v", l, err)
		}
		got = append(got, r)
	}
	return got
}

func TestInitializeEchoesClientVersion(t *testing.T) {
	got := run(t, &fakeHost{},
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05"}}`)
	if len(got) != 1 {
		t.Fatalf("want 1 response, got %d", len(got))
	}
	var res initializeResult
	mustResult(t, got[0], &res)
	if res.ProtocolVersion != "2024-11-05" {
		t.Errorf("protocolVersion: want echoed 2024-11-05, got %q", res.ProtocolVersion)
	}
	if _, ok := res.Capabilities["tools"]; !ok {
		t.Errorf("capabilities missing tools: %v", res.Capabilities)
	}
	if res.ServerInfo["name"] != "gravity" {
		t.Errorf("serverInfo.name: want gravity, got %v", res.ServerInfo["name"])
	}
}

func TestInitializeDefaultsVersion(t *testing.T) {
	got := run(t, &fakeHost{}, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`)
	var res initializeResult
	mustResult(t, got[0], &res)
	if res.ProtocolVersion != ProtocolVersion {
		t.Errorf("default version: want %q, got %q", ProtocolVersion, res.ProtocolVersion)
	}
}

func TestToolsListAdvertisesHostTools(t *testing.T) {
	got := run(t, &fakeHost{}, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	var res toolsListResult
	mustResult(t, got[0], &res)
	if len(res.Tools) != 1 || res.Tools[0].Name != "echo" {
		t.Fatalf("tools/list: want [echo], got %+v", res.Tools)
	}
	if res.Tools[0].InputSchema.Type != "object" || res.Tools[0].InputSchema.Properties["text"].Type != "string" {
		t.Errorf("inputSchema not mapped from declaration: %+v", res.Tools[0].InputSchema)
	}
	if len(res.Tools[0].InputSchema.Required) != 1 || res.Tools[0].InputSchema.Required[0] != "text" {
		t.Errorf("required not carried: %+v", res.Tools[0].InputSchema.Required)
	}
}

func TestToolsCallRoutesToHost(t *testing.T) {
	h := &fakeHost{}
	got := run(t, h, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"echo","arguments":{"text":"hi"}}}`)
	var res callResult
	mustResult(t, got[0], &res)
	if res.IsError {
		t.Errorf("echo should not be an error: %+v", res)
	}
	if len(res.Content) != 1 || res.Content[0].Type != "text" || res.Content[0].Text != "hi" {
		t.Errorf("content: want text 'hi', got %+v", res.Content)
	}
	if len(h.calls) != 1 || h.calls[0] != "echo" {
		t.Errorf("host not called with echo: %v", h.calls)
	}
}

func TestToolsCallErrorIsResultNotRPCError(t *testing.T) {
	// A tool that fails reports isError:true in a normal result, so the model
	// sees the failure — it is NOT a JSON-RPC error (reserved for malformed calls).
	got := run(t, &fakeHost{}, `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"boom","arguments":{}}}`)
	if got[0].Error != nil {
		t.Fatalf("tool failure must not be a JSON-RPC error: %+v", got[0].Error)
	}
	var res callResult
	mustResult(t, got[0], &res)
	if !res.IsError || res.Content[0].Text != "it failed" {
		t.Errorf("want isError result carrying the message, got %+v", res)
	}
}

func TestToolsCallMissingNameIsInvalidParams(t *testing.T) {
	got := run(t, &fakeHost{}, `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"arguments":{}}}`)
	if got[0].Error == nil || got[0].Error.Code != codeInvalidParams {
		t.Errorf("missing tool name: want invalid-params error, got %+v", got[0])
	}
}

func TestNotificationGetsNoResponse(t *testing.T) {
	// notifications/initialized has no id and must draw no response line.
	got := run(t, &fakeHost{}, `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	if len(got) != 0 {
		t.Errorf("notification should produce no response, got %d", len(got))
	}
}

func TestUnknownMethodWithIDIsMethodNotFound(t *testing.T) {
	got := run(t, &fakeHost{}, `{"jsonrpc":"2.0","id":6,"method":"does/not/exist"}`)
	if got[0].Error == nil || got[0].Error.Code != codeMethodNotFound {
		t.Errorf("unknown method: want method-not-found, got %+v", got[0])
	}
}

func TestParseErrorAnswered(t *testing.T) {
	got := run(t, &fakeHost{}, `{not json}`)
	if len(got) != 1 || got[0].Error == nil || got[0].Error.Code != codeParseError {
		t.Errorf("malformed line: want one parse-error response, got %+v", got)
	}
}

// mustResult re-marshals a response's Result and decodes it into v, since Result
// came back through the wire as generic JSON.
func mustResult(t *testing.T, r response, v any) {
	t.Helper()
	if r.Error != nil {
		t.Fatalf("unexpected JSON-RPC error: %+v", r.Error)
	}
	b, err := json.Marshal(r.Result)
	if err != nil {
		t.Fatalf("marshal result: %v", err)
	}
	if err := json.Unmarshal(b, v); err != nil {
		t.Fatalf("decode result into %T: %v", v, err)
	}
}
