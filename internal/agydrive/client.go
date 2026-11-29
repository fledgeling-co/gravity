// Package agydrive drives the real agy binary over the Agent Client Protocol
// (ACP) so a gravity run is carried out by genuine agy requests (MODEL-9). This
// is the opposite of the present-as-agy reconstruct path: nothing is forged,
// because the real agy process makes every model call, emits its own telemetry,
// and signs its own transport. gravity's job is to drive agy (send the prompt,
// read the result) and to supply the tools — agy calls gravity's tools over MCP
// (see internal/toolserver) instead of its own built-ins.
//
// This file is the ACP client: JSON-RPC 2.0 framed one object per line over a
// reader/writer pair (agy's stdout/stdin), transport-agnostic so it is tested
// against a scripted fake agent. Spawn wires it to a real `agy acp --stdio`
// child.
package agydrive

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
)

// Client speaks ACP to an agent (agy) over a line-delimited JSON-RPC transport.
// gravity is the client; agy is the agent. The client sends requests
// (initialize, session/new, session/prompt), receives their responses, and
// handles the agent's own incoming requests (permission prompts) and streamed
// notifications (session/update).
type Client struct {
	w   io.Writer
	wmu sync.Mutex // serialises writes; the read loop and callers both write

	mu       sync.Mutex
	nextID   int
	pending  map[string]chan rpcReply
	accum    *promptAccum // set while a Prompt is in flight; collects assistant text
	closed   bool
	closeErr error

	// OnUpdate receives each session/update notification (assistant text, tool
	// calls, plan, usage). nil drops them. Callers mutating this on a live
	// client must use SetOnUpdate (or SpawnWithOptions before the reader runs).
	OnUpdate func(Update)
	// OnPermission answers the agent's session/request_permission. nil REJECTS
	// (fail closed): an allow must be set explicitly by the caller, which does so
	// only because gravity's own gate runs downstream in the tool server, making
	// agy's permission layer redundant. A forgotten OnPermission denies rather
	// than silently allowing. Callers mutating this on a live client must use
	// SetOnPermission (or SpawnWithOptions before the reader runs).
	OnPermission func(params json.RawMessage) bool
}

// SetOnUpdate sets the session/update notification callback safely under c.mu.
func (c *Client) SetOnUpdate(fn func(Update)) {
	c.mu.Lock()
	c.OnUpdate = fn
	c.mu.Unlock()
}

// SetOnPermission sets the session/request_permission callback safely under c.mu.
func (c *Client) SetOnPermission(fn func(params json.RawMessage) bool) {
	c.mu.Lock()
	c.OnPermission = fn
	c.mu.Unlock()
}

type rpcReply struct {
	result   json.RawMessage
	err      *RPCError
	transErr error
}

// RPCError is a JSON-RPC error object.
type RPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *RPCError) Error() string { return fmt.Sprintf("acp error %d: %s", e.Code, e.Message) }

// wireMsg is any JSON-RPC message. A request has Method and ID; a notification
// has Method and no ID; a response has ID and Result or Error. ID is kept as
// raw JSON because JSON-RPC 2.0 allows both numbers (used by clients/tests) and
// strings (e.g. "1", used by agy 1.5.18 on session/request_permission).
type wireMsg struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

func hasID(id json.RawMessage) bool {
	b := bytes.TrimSpace(id)
	return len(b) > 0 && !bytes.Equal(b, []byte("null"))
}

func idKey(id json.RawMessage) string {
	return string(bytes.TrimSpace(id))
}

// Update is one streamed session/update. Kind is the ACP sessionUpdate
// discriminator (e.g. agent_message_chunk, tool_call, tool_call_update,
// usage_update, plan); Text is the chunk text when the update carries content.
// Tool fields carry structured tool progress when Kind is tool_call or
// tool_call_update; Usage fields carry context-window size on usage_update.
type Update struct {
	Kind       string
	Text       string
	ToolCallID string
	ToolName   string
	ToolArgs   map[string]any
	ToolStatus string
	ToolOutput string
	UsageUsed  int
	UsageSize  int
	Raw        json.RawMessage
}

// New builds a client over a transport. Call Run in a goroutine to pump the
// reader before issuing any request.
func New(r io.Reader, w io.Writer) (*Client, *reader) {
	c := &Client{w: w, pending: map[string]chan rpcReply{}}
	return c, &reader{c: c, br: bufio.NewScanner(r)}
}

type reader struct {
	c  *Client
	br *bufio.Scanner
}

// Run pumps the transport until EOF or context cancel, routing responses to
// waiting callers and dispatching the agent's requests and notifications. It
// returns the transport error, or nil on clean EOF. Any pending or subsequent
// client calls are unblocked with the transport error when Run exits.
func (rd *reader) Run(ctx context.Context) (retErr error) {
	defer func() {
		rd.c.failPending(retErr)
	}()
	rd.br.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	for rd.br.Scan() {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		line := rd.br.Bytes()
		if len(line) == 0 {
			continue
		}
		var m wireMsg
		if err := json.Unmarshal(line, &m); err != nil {
			continue // a line we cannot parse is skipped, not fatal
		}
		switch {
		case m.Method != "" && hasID(m.ID):
			rd.c.handleAgentRequest(m)
		case m.Method != "":
			rd.c.handleNotification(m)
		case hasID(m.ID):
			rd.c.deliver(idKey(m.ID), rpcReply{result: m.Result, err: m.Error})
		}
	}
	return rd.br.Err()
}

func (c *Client) failPending(err error) {
	if err == nil {
		err = io.ErrUnexpectedEOF
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	c.closeErr = err
	pending := c.pending
	c.pending = map[string]chan rpcReply{}
	c.mu.Unlock()
	wrapped := fmt.Errorf("agydrive: transport closed: %w", err)
	for _, ch := range pending {
		ch <- rpcReply{transErr: wrapped}
	}
}

func (c *Client) deliver(key string, reply rpcReply) {
	c.mu.Lock()
	ch := c.pending[key]
	delete(c.pending, key)
	c.mu.Unlock()
	if ch != nil {
		ch <- reply
	}
}

func (c *Client) handleNotification(m wireMsg) {
	if m.Method != "session/update" {
		return
	}
	u := parseUpdate(m.Params)
	c.mu.Lock()
	acc := c.accum
	cb := c.OnUpdate
	c.mu.Unlock()
	if acc != nil && u.Kind == "agent_message_chunk" {
		acc.add(u.Text)
	}
	if cb != nil {
		cb(u)
	}
}

// handleAgentRequest answers a request the agent sent us. The only one gravity
// handles is session/request_permission (fail closed when OnPermission is nil);
// anything else gets a method-not-found, since gravity's tools are served over
// MCP and the agent needs no client-side filesystem or terminal. The response
// is written off the read loop: a synchronous write here would block the loop
// until the peer reads it, deadlocking against a peer waiting to write the next
// message we must read.
func (c *Client) handleAgentRequest(m wireMsg) {
	id := append(json.RawMessage(nil), bytes.TrimSpace(m.ID)...)
	if m.Method == "session/request_permission" {
		c.mu.Lock()
		onPerm := c.OnPermission
		c.mu.Unlock()
		allow := false // fail closed: a nil OnPermission denies
		if onPerm != nil {
			allow = onPerm(m.Params)
		}
		opt := selectPermissionOption(m.Params, allow)
		go c.respond(id, map[string]any{"outcome": map[string]any{"outcome": "selected", "optionId": opt}}, nil)
		return
	}
	go c.respond(id, nil, &RPCError{Code: -32601, Message: "method not supported by gravity client: " + m.Method})
}

// selectPermissionOption picks the agent-offered optionId matching allow/reject
// (e.g. agy 1.5.18 offers "allow" with kind "allow_once" and "deny" with kind
// "reject_once"). Falls back to "allow"/"reject" when the request carries no
// options list.
func selectPermissionOption(params json.RawMessage, allow bool) string {
	var p struct {
		Options []struct {
			OptionID string `json:"optionId"`
			Kind     string `json:"kind"`
		} `json:"options"`
	}
	if json.Unmarshal(params, &p) == nil && len(p.Options) > 0 {
		for _, o := range p.Options {
			k := strings.ToLower(o.Kind)
			if allow && (k == "allow_once" || k == "allow") {
				return o.OptionID
			}
			if !allow && (k == "reject_once" || k == "reject") {
				return o.OptionID
			}
		}
		for _, o := range p.Options {
			id := strings.ToLower(o.OptionID)
			if allow && strings.Contains(id, "allow") {
				return o.OptionID
			}
			if !allow && (strings.Contains(id, "deny") || strings.Contains(id, "reject")) {
				return o.OptionID
			}
		}
	}
	if allow {
		return "allow"
	}
	return "reject"
}

func parseUpdate(params json.RawMessage) Update {
	var p struct {
		Update struct {
			SessionUpdate string          `json:"sessionUpdate"`
			ToolCallID    string          `json:"toolCallId"`
			Name          string          `json:"name"`
			Args          map[string]any  `json:"args"`
			RawInput      map[string]any  `json:"rawInput"`
			RawOutput     json.RawMessage `json:"rawOutput"`
			Status        string          `json:"status"`
			Used          int             `json:"used"`
			Size          int             `json:"size"`
			Content       json.RawMessage `json:"content"`
		} `json:"update"`
	}
	_ = json.Unmarshal(params, &p)
	args := p.Update.Args
	if len(args) == 0 {
		args = p.Update.RawInput
	}
	var chunkText string
	var obj struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(p.Update.Content, &obj) == nil {
		chunkText = obj.Text
	}
	toolOut := extractToolOutput(p.Update.RawOutput)
	if toolOut == "" {
		toolOut = extractToolOutput(p.Update.Content)
	}
	return Update{
		Kind:       p.Update.SessionUpdate,
		Text:       chunkText,
		ToolCallID: p.Update.ToolCallID,
		ToolName:   p.Update.Name,
		ToolArgs:   args,
		ToolStatus: p.Update.Status,
		ToolOutput: toolOut,
		UsageUsed:  p.Update.Used,
		UsageSize:  p.Update.Size,
		Raw:        params,
	}
}

func extractToolOutput(raw json.RawMessage) string {
	b := bytes.TrimSpace(raw)
	if len(b) == 0 || bytes.Equal(b, []byte("null")) {
		return ""
	}
	var s string
	if json.Unmarshal(b, &s) == nil {
		return s
	}
	var arr []struct {
		Text    string `json:"text"`
		Content struct {
			Text string `json:"text"`
		} `json:"content"`
	}
	if json.Unmarshal(b, &arr) == nil && len(arr) > 0 {
		var sb strings.Builder
		for _, it := range arr {
			t := it.Text
			if t == "" {
				t = it.Content.Text
			}
			if t != "" {
				if sb.Len() > 0 {
					sb.WriteByte('\n')
				}
				sb.WriteString(t)
			}
		}
		return sb.String()
	}
	var obj struct {
		Output  string `json:"output"`
		Text    string `json:"text"`
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
	}
	if json.Unmarshal(b, &obj) == nil {
		if obj.Output != "" {
			return obj.Output
		}
		if obj.Text != "" {
			return obj.Text
		}
		var sb strings.Builder
		for _, c := range obj.Content {
			if c.Text != "" {
				if sb.Len() > 0 {
					sb.WriteByte('\n')
				}
				sb.WriteString(c.Text)
			}
		}
		return sb.String()
	}
	return ""
}

// call sends a request and waits for its response.
func (c *Client) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	c.mu.Lock()
	if c.closed {
		err := c.closeErr
		c.mu.Unlock()
		return nil, fmt.Errorf("agydrive: transport closed: %w", err)
	}
	c.nextID++
	idNum := c.nextID
	key := strconv.Itoa(idNum)
	ch := make(chan rpcReply, 1)
	c.pending[key] = ch
	c.mu.Unlock()

	if err := c.send(wireMsg{JSONRPC: "2.0", ID: json.RawMessage(key), Method: method, Params: mustRaw(params)}); err != nil {
		c.mu.Lock()
		delete(c.pending, key)
		c.mu.Unlock()
		return nil, err
	}
	select {
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pending, key)
		c.mu.Unlock()
		return nil, ctx.Err()
	case reply := <-ch:
		if reply.transErr != nil {
			return nil, reply.transErr
		}
		if reply.err != nil {
			return nil, reply.err
		}
		return reply.result, nil
	}
}

// notify sends a JSON-RPC notification (no id, no reply).
func (c *Client) notify(method string, params any) error {
	return c.send(wireMsg{JSONRPC: "2.0", Method: method, Params: mustRaw(params)})
}

func (c *Client) respond(id json.RawMessage, result any, rpcErr *RPCError) {
	_ = c.send(wireMsg{JSONRPC: "2.0", ID: id, Result: mustRaw(result), Error: rpcErr})
}

func (c *Client) send(m wireMsg) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	c.wmu.Lock()
	defer c.wmu.Unlock()
	_, err = c.w.Write(b)
	return err
}

func mustRaw(v any) json.RawMessage {
	if v == nil {
		return nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return b
}
