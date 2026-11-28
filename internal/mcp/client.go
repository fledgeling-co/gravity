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

type rpcOutcome struct {
	raw json.RawMessage
	err error
}

type stdioClient struct {
	cmd       *exec.Cmd
	in        io.WriteCloser
	writeMu   sync.Mutex
	pendingMu sync.Mutex
	next      int
	pending   map[int]chan rpcOutcome
	closedErr error
	closeOnce sync.Once
	readDone  chan struct{}
}

// ClientVersion is reported in MCP initialize clientInfo (set by cmd/gty from
// the build version var so ldflags version injection propagates to MCP).
var ClientVersion = "0.1.0-rc2"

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
	c := &stdioClient{
		cmd:      cmd,
		in:       in,
		pending:  map[int]chan rpcOutcome{},
		readDone: make(chan struct{}),
	}
	go c.readLoop(bufio.NewReaderSize(out, 1<<20))
	if _, err := c.rpc(ctx, "initialize", map[string]any{
		"protocolVersion": "2025-06-18",
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "gravity", "version": ClientVersion},
	}); err != nil {
		c.Close()
		return nil, err
	}
	_ = c.notify("notifications/initialized", map[string]any{})
	return c, nil
}

// readLoop is the sole reader on stdout, routing JSON-RPC replies by request ID
// and discarding unsolicited notifications or replies to cancelled calls so
// cancelling one call never leaves a competing ReadBytes goroutine behind.
func (c *stdioClient) readLoop(r *bufio.Reader) {
	defer close(c.readDone)
	for {
		raw, err := r.ReadBytes('\n')
		if err != nil {
			c.failPending(err)
			return
		}
		var resp rpcResponse
		if err := json.Unmarshal(raw, &resp); err != nil {
			continue
		}
		// Skip unsolicited JSON-RPC notifications (resp.ID == nil) AND server-initiated
		// JSON-RPC requests (resp.Method != "", e.g. ping) so they never hijack a
		// pending client call that shares the same numeric ID (EXT-4).
		if resp.ID == nil || resp.Method != "" {
			continue
		}
		c.pendingMu.Lock()
		ch, ok := c.pending[*resp.ID]
		if ok {
			delete(c.pending, *resp.ID)
		}
		c.pendingMu.Unlock()
		if !ok {
			continue // reply arrived after caller cancelled
		}
		if resp.Error != nil {
			ch <- rpcOutcome{err: fmt.Errorf("mcp error (%d): %s", resp.Error.Code, resp.Error.Message)}
		} else {
			ch <- rpcOutcome{raw: resp.Result}
		}
	}
}

func (c *stdioClient) failPending(err error) {
	if err == nil {
		err = io.EOF
	}
	c.pendingMu.Lock()
	if c.closedErr == nil {
		c.closedErr = err
	}
	for id, ch := range c.pending {
		ch <- rpcOutcome{err: c.closedErr}
		delete(c.pending, id)
	}
	c.pendingMu.Unlock()
}

func (c *stdioClient) rpc(ctx context.Context, method string, params any) (json.RawMessage, error) {
	ch := make(chan rpcOutcome, 1)
	c.pendingMu.Lock()
	if c.closedErr != nil {
		err := c.closedErr
		c.pendingMu.Unlock()
		return nil, err
	}
	c.next++
	reqID := c.next
	c.pending[reqID] = ch
	c.pendingMu.Unlock()

	req := rpcRequest{JSONRPC: "2.0", ID: reqID, Method: method, Params: params}
	line, _ := json.Marshal(req)
	c.writeMu.Lock()
	_, werr := c.in.Write(append(line, '\n'))
	c.writeMu.Unlock()
	if werr != nil {
		c.pendingMu.Lock()
		delete(c.pending, reqID)
		c.pendingMu.Unlock()
		return nil, werr
	}

	select {
	case <-ctx.Done():
		c.pendingMu.Lock()
		delete(c.pending, reqID)
		c.pendingMu.Unlock()
		return nil, ctx.Err()
	case res := <-ch:
		if res.err != nil {
			return nil, fmt.Errorf("mcp %s: %w", method, res.err)
		}
		return res.raw, nil
	}
}

func (c *stdioClient) notify(method string, params any) error {
	line, _ := json.Marshal(rpcRequest{JSONRPC: "2.0", Method: method, Params: params})
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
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
	c.closeOnce.Do(func() {
		_ = c.in.Close()
		if c.cmd.Process != nil {
			_ = c.cmd.Process.Kill()
		}
		_ = c.cmd.Wait()
		<-c.readDone
	})
	return nil
}

// --- HTTP client ---

// HTTPStatusError is returned when an HTTP MCP endpoint replies with a non-2xx
// status code, preserving the numeric code for auth/health classification.
type HTTPStatusError struct {
	Method     string
	StatusCode int
	Body       string
}

func (e *HTTPStatusError) Error() string {
	return fmt.Sprintf("mcp %s: HTTP %d: %s", e.Method, e.StatusCode, e.Body)
}

type httpClient struct {
	url     string
	client  *http.Client
	headers map[string]string
	next    int
	mu      sync.Mutex
}

// DialHTTP connects to an HTTP MCP endpoint (no child process).
func DialHTTP(url string) Client {
	return DialHTTPWithHeaders(url, nil, nil)
}

// DialHTTPWithHeaders connects to an HTTP MCP endpoint attaching a defensive
// copy of headers on every request (MCP-1). If client is nil, a bounded 60s
// HTTP client is used.
func DialHTTPWithHeaders(url string, headers map[string]string, client *http.Client) Client {
	if client == nil {
		client = &http.Client{Timeout: 60 * time.Second}
	}
	var hdrCopy map[string]string
	if len(headers) > 0 {
		hdrCopy = make(map[string]string, len(headers))
		for k, v := range headers {
			hdrCopy[k] = v
		}
	}
	return &httpClient{url: url, client: client, headers: hdrCopy}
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
	req.Header.Set("Accept", "application/json, text/event-stream")
	for k, v := range c.headers {
		req.Header.Set(k, v)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, fmt.Errorf("mcp %s: read response: %w", method, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := strings.TrimSpace(string(data))
		if len(msg) > 200 {
			msg = msg[:200] + "…"
		}
		return nil, &HTTPStatusError{Method: method, StatusCode: resp.StatusCode, Body: msg}
	}
	r, err := decodeHTTPRPCResponse(resp.Header.Get("Content-Type"), data, id)
	if err != nil {
		return nil, err
	}
	if r.ID != nil && *r.ID != id {
		return nil, fmt.Errorf("mcp %s: response id %d does not match request id %d", method, *r.ID, id)
	}
	if r.Error != nil {
		return nil, fmt.Errorf("mcp %s: %s", method, r.Error.Message)
	}
	return r.Result, nil
}

// decodeHTTPRPCResponse parses either a direct JSON-RPC response body or a
// Streamable HTTP `text/event-stream` response containing JSON-RPC `data:` events.
func decodeHTTPRPCResponse(contentType string, data []byte, wantID int) (rpcResponse, error) {
	var r rpcResponse
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(contentType)), "text/event-stream") {
		var fallback rpcResponse
		hasFallback := false
		scanner := bufio.NewScanner(bytes.NewReader(data))
		scanner.Buffer(make([]byte, 0, 64<<10), 8<<20)
		var eventData strings.Builder
		flushEvent := func() (rpcResponse, bool) {
			if eventData.Len() == 0 {
				return rpcResponse{}, false
			}
			raw := strings.TrimSpace(eventData.String())
			eventData.Reset()
			var cand rpcResponse
			if json.Unmarshal([]byte(raw), &cand) != nil {
				return rpcResponse{}, false
			}
			if cand.ID != nil && *cand.ID == wantID {
				return cand, true
			}
			if cand.ID != nil || cand.Error != nil || len(cand.Result) > 0 {
				fallback = cand
				hasFallback = true
			}
			return rpcResponse{}, false
		}
		for scanner.Scan() {
			line := scanner.Text()
			if line == "" {
				if matched, ok := flushEvent(); ok {
					return matched, nil
				}
				continue
			}
			if after, ok := strings.CutPrefix(line, "data:"); ok {
				if eventData.Len() > 0 {
					eventData.WriteByte('\n')
				}
				eventData.WriteString(strings.TrimSpace(after))
			}
		}
		if matched, ok := flushEvent(); ok {
			return matched, nil
		}
		if hasFallback {
			return fallback, nil
		}
		return rpcResponse{}, fmt.Errorf("empty SSE response")
	}
	if err := json.Unmarshal(data, &r); err != nil {
		return rpcResponse{}, err
	}
	return r, nil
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
