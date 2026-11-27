package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// MCP client (PRD §15.1, EXT-1). Gravity speaks JSON-RPC 2.0 to an MCP server
// over stdio (a spawned child, newline-delimited messages) or HTTP (an endpoint
// such as the owner's router). It initializes, lists the server's tools, and
// calls them, so an MCP server's tools become part of the model's tool surface.

// ToolDef is a tool a server advertises (EXT-1): its name, description and the
// JSON Schema for its arguments, which Gravity declares to the model (TOOL-2).
type ToolDef struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
}

// Client is a connected MCP server.
type Client interface {
	ListTools(ctx context.Context) ([]ToolDef, error)
	Call(ctx context.Context, name string, args map[string]any) (string, bool, error) // output, isError, err
	Close() error
}

type rpcRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      int    `json:"id,omitempty"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

type rpcResponse struct {
	ID     *int            `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

type toolsListResult struct {
	Tools []ToolDef `json:"tools"`
}

type toolCallResult struct {
	Content []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
	IsError bool `json:"isError"`
}

func callResultText(r toolCallResult) string {
	var b strings.Builder
	for _, c := range r.Content {
		if c.Text != "" {
			b.WriteString(c.Text)
		}
	}
	return b.String()
}

// --- stdio client ---

type stdioClient struct {
	cmd  *exec.Cmd
	in   io.WriteCloser
	out  *bufio.Reader
	mu   sync.Mutex
	next int
}

// DialStdio spawns an MCP server process and performs the initialize handshake.
func DialStdio(ctx context.Context, command string, args []string, env []string) (Client, error) {
	cmd := exec.Command(command, args...)
	cmd.Env = env
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start mcp server %q: %w", command, err)
	}
	c := &stdioClient{cmd: cmd, in: in, out: bufio.NewReaderSize(out, 1<<20)}
	if _, err := c.rpc(ctx, "initialize", map[string]any{
		"protocolVersion": "2025-06-18",
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "gravity", "version": "0.0.0-dev"},
	}); err != nil {
		c.Close()
		return nil, err
	}
	_ = c.notify("notifications/initialized", map[string]any{})
	return c, nil
}

func (c *stdioClient) rpc(ctx context.Context, method string, params any) (json.RawMessage, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.next++
	reqID := c.next
	req := rpcRequest{JSONRPC: "2.0", ID: reqID, Method: method, Params: params}
	line, _ := json.Marshal(req)
	if _, err := c.in.Write(append(line, '\n')); err != nil {
		return nil, err
	}
	type result struct {
		raw []byte
		err error
	}
	for {
		done := make(chan result, 1)
		go func() {
			b, err := c.out.ReadBytes('\n')
			done <- result{b, err}
		}()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case r := <-done:
			if r.err != nil {
				return nil, r.err
			}
			var resp rpcResponse
			if err := json.Unmarshal(r.raw, &resp); err != nil {
				return nil, err
			}
			// Skip unsolicited JSON-RPC notifications (e.g. notifications/tools/list_changed)
			// or responses to a different request ID so they never corrupt or desync calls (EXT-4).
			if resp.ID == nil || *resp.ID != reqID {
				continue
			}
			if resp.Error != nil {
				return nil, fmt.Errorf("mcp %s: %s", method, resp.Error.Message)
			}
			return resp.Result, nil
		}
	}
}

func (c *stdioClient) notify(method string, params any) error {
	line, _ := json.Marshal(rpcRequest{JSONRPC: "2.0", Method: method, Params: params})
	_, err := c.in.Write(append(line, '\n'))
	return err
}

func (c *stdioClient) ListTools(ctx context.Context) ([]ToolDef, error) {
	raw, err := c.rpc(ctx, "tools/list", map[string]any{})
	if err != nil {
		return nil, err
	}
	var res toolsListResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, err
	}
	return res.Tools, nil
}

func (c *stdioClient) Call(ctx context.Context, name string, args map[string]any) (string, bool, error) {
	raw, err := c.rpc(ctx, "tools/call", map[string]any{"name": name, "arguments": args})
	if err != nil {
		return "", true, err
	}
	var res toolCallResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return "", true, err
	}
	return callResultText(res), res.IsError, nil
}

func (c *stdioClient) Close() error {
	c.in.Close()
	if c.cmd.Process != nil {
		_ = c.cmd.Process.Kill()
	}
	return nil
}

// --- HTTP client ---

type httpClient struct {
	url    string
	client *http.Client
	next   int
	mu     sync.Mutex
}

// DialHTTP connects to an HTTP MCP endpoint (no child process).
func DialHTTP(url string) Client {
	return &httpClient{url: url, client: &http.Client{Timeout: 60 * time.Second}}
}

func (c *httpClient) rpc(ctx context.Context, method string, params any) (json.RawMessage, error) {
	c.mu.Lock()
	c.next++
	id := c.next
	c.mu.Unlock()
	body, _ := json.Marshal(rpcRequest{JSONRPC: "2.0", ID: id, Method: method, Params: params})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	var r rpcResponse
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, err
	}
	if r.Error != nil {
		return nil, fmt.Errorf("mcp %s: %s", method, r.Error.Message)
	}
	return r.Result, nil
}

func (c *httpClient) ListTools(ctx context.Context) ([]ToolDef, error) {
	raw, err := c.rpc(ctx, "tools/list", map[string]any{})
	if err != nil {
		return nil, err
	}
	var res toolsListResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, err
	}
	return res.Tools, nil
}

func (c *httpClient) Call(ctx context.Context, name string, args map[string]any) (string, bool, error) {
	raw, err := c.rpc(ctx, "tools/call", map[string]any{"name": name, "arguments": args})
	if err != nil {
		return "", true, err
	}
	var res toolCallResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return "", true, err
	}
	return callResultText(res), res.IsError, nil
}

func (c *httpClient) Close() error { return nil }
