// Package toolserver exposes Gravity's own tools as a Model Context Protocol
// (MCP) stdio server, so a driven agy process (MODEL-9) calls Gravity's tools
// instead of its own built-ins: agy's model emits a tool call, agy routes it to
// this server over MCP, and the Host runs it through Gravity's executor. This is
// the "gty's tools, not agy's" half of driving agy — paired with an isolated
// agy config that disables agy's base tools and registers only this server.
//
// The server is the MCP wire layer only (JSON-RPC 2.0, one object per line, the
// same framing as internal/acp). Tool execution belongs to the Host, which MUST
// apply Gravity's permission gate (classify → policy → hooks → POL-4 destructive
// check → approval) before running a call: agy auto-approves on its side, so a
// Host that called the executor directly would bypass Gravity's gate. The
// runtime-side Host does the gating; this package stays free of runtime so it
// carries no import cycle (internal/runtime already imports internal/mcp).
package toolserver

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"

	"github.com/fledgeling-co/gravity/internal/tools"
)

// Host is what the server needs from Gravity to answer MCP: the tools to
// advertise, and a gated path to run one. Call MUST run the same permission gate
// the loop runs; returning (output, isError) mirrors runtime.ToolResult without
// importing it.
type Host interface {
	Tools() []tools.FunctionDeclaration
	Call(ctx context.Context, name string, args map[string]any) (output string, isError bool)
}

// ProtocolVersion is the MCP version the server defaults to when a client sends
// none. When the client names a version the server echoes it, which is how MCP
// negotiates: a server that only ever answered with its own pinned version would
// refuse a client one minor ahead.
const ProtocolVersion = "2025-06-18"

// request is an incoming JSON-RPC message. A request carries an id; a
// notification omits it and gets no response.
type request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// JSON-RPC 2.0 error codes.
const (
	codeParseError     = -32700
	codeInvalidParams  = -32602
	codeMethodNotFound = -32601
	codeInternalError  = -32603
)

// mcpTool is one entry of a tools/list reply. InputSchema is a JSON Schema;
// tools.Schema already serialises as one (type/properties/required/items), so a
// declaration's Parameters is sent as-is.
type mcpTool struct {
	Name        string       `json:"name"`
	Description string       `json:"description"`
	InputSchema tools.Schema `json:"inputSchema"`
}

type toolsListResult struct {
	Tools []mcpTool `json:"tools"`
}

type callParams struct {
	Name      string         `json:"name"`
	Arguments map[string]any `json:"arguments"`
}

type contentText struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type callResult struct {
	Content []contentText `json:"content"`
	IsError bool          `json:"isError"`
}

type initializeResult struct {
	ProtocolVersion string         `json:"protocolVersion"`
	Capabilities    map[string]any `json:"capabilities"`
	ServerInfo      map[string]any `json:"serverInfo"`
}

// Serve runs the MCP server loop over r/w until r hits EOF (the client closed
// its pipe) or the context is cancelled. Each line of r is one JSON-RPC message;
// each reply is one line on w. It never returns an error for a malformed line —
// that is answered as a JSON-RPC parse error to the client — so the only non-nil
// return is a transport failure reading or writing the pipes.
func Serve(ctx context.Context, r io.Reader, w io.Writer, host Host) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024) // tool args can be large (a full file write)
	for sc.Scan() {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		line := sc.Bytes()
		if len(line) == 0 {
			continue
		}
		var req request
		if err := json.Unmarshal(line, &req); err != nil {
			if werr := writeMessage(w, response{JSONRPC: "2.0", Error: &rpcError{codeParseError, "parse error"}}); werr != nil {
				return werr
			}
			continue
		}
		resp, reply := dispatch(ctx, host, req)
		if !reply { // a notification: handled, no response
			continue
		}
		if err := writeMessage(w, resp); err != nil {
			return err
		}
	}
	return sc.Err()
}

// dispatch answers one message. reply is false for a notification (no id), which
// gets no response even when the method is unknown, per JSON-RPC.
func dispatch(ctx context.Context, host Host, req request) (resp response, reply bool) {
	notification := len(req.ID) == 0
	out := response{JSONRPC: "2.0", ID: req.ID}
	switch req.Method {
	case "initialize":
		out.Result = initializeResult{
			ProtocolVersion: negotiatedVersion(req.Params),
			Capabilities:    map[string]any{"tools": map[string]any{}},
			ServerInfo:      map[string]any{"name": "gravity", "version": "gravity"},
		}
	case "tools/list":
		out.Result = toolsListResult{Tools: toolList(host)}
	case "tools/call":
		res, rerr := callTool(ctx, host, req.Params)
		if rerr != nil {
			out.Error = rerr
		} else {
			out.Result = res
		}
	case "ping":
		out.Result = map[string]any{}
	case "notifications/initialized", "notifications/cancelled":
		return response{}, false // notifications: nothing to answer
	default:
		if notification {
			return response{}, false
		}
		out.Error = &rpcError{codeMethodNotFound, "method not found: " + req.Method}
	}
	if notification {
		return response{}, false
	}
	return out, true
}

// negotiatedVersion echoes the client's requested protocolVersion, falling back
// to the server default when the client sent none.
func negotiatedVersion(params json.RawMessage) string {
	var p struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	if len(params) > 0 && json.Unmarshal(params, &p) == nil && p.ProtocolVersion != "" {
		return p.ProtocolVersion
	}
	return ProtocolVersion
}

func toolList(host Host) []mcpTool {
	decls := host.Tools()
	out := make([]mcpTool, 0, len(decls))
	for _, d := range decls {
		out = append(out, mcpTool{Name: d.Name, Description: d.Description, InputSchema: d.Parameters})
	}
	return out
}

// callTool runs one tools/call. A tool that reports an error returns a normal
// result with isError true (the MCP convention, so the model sees the failure),
// not a JSON-RPC error; a JSON-RPC error is reserved for a malformed request.
func callTool(ctx context.Context, host Host, params json.RawMessage) (callResult, *rpcError) {
	var p callParams
	if err := json.Unmarshal(params, &p); err != nil {
		return callResult{}, &rpcError{codeInvalidParams, "invalid tools/call params"}
	}
	if p.Name == "" {
		return callResult{}, &rpcError{codeInvalidParams, "tools/call: missing tool name"}
	}
	output, isErr := host.Call(ctx, p.Name, p.Arguments)
	return callResult{Content: []contentText{{Type: "text", Text: output}}, IsError: isErr}, nil
}

func writeMessage(w io.Writer, msg response) error {
	b, err := json.Marshal(msg)
	if err != nil {
		return fmt.Errorf("toolserver: marshal response: %w", err)
	}
	b = append(b, '\n')
	_, err = w.Write(b)
	return err
}
