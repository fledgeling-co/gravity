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
	"context"
	"encoding/json"
	"fmt"
	"io"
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

	mu      sync.Mutex
	nextID  int
	pending map[int]chan rpcReply
	accum   *promptAccum // set while a Prompt is in flight; collects assistant text

	// OnUpdate receives each session/update notification (assistant text, tool
	// calls, plan). nil drops them.
	OnUpdate func(Update)
	// OnPermission answers the agent's session/request_permission. nil REJECTS
	// (fail closed): an allow must be set explicitly by the caller, which does so
	// only because gravity's own gate runs downstream in the tool server, making
	// agy's permission layer redundant. A forgotten OnPermission denies rather
	// than silently allowing.
	OnPermission func(params json.RawMessage) bool
}

type rpcReply struct {
	result json.RawMessage
	err    *RPCError
}

// RPCError is a JSON-RPC error object.
type RPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *RPCError) Error() string { return fmt.Sprintf("acp error %d: %s", e.Code, e.Message) }

// wireMsg is any JSON-RPC message. A request has Method and ID; a notification
// has Method and no ID; a response has ID and Result or Error.
type wireMsg struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      *int            `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

// Update is one streamed session/update. Kind is the ACP sessionUpdate
// discriminator (e.g. agent_message_chunk, tool_call, plan); Text is the chunk
// text when the update carries content. Raw is the whole update for callers that
// need more.
type Update struct {
	Kind string
	Text string
	Raw  json.RawMessage
}

// New builds a client over a transport. Call Run in a goroutine to pump the
// reader before issuing any request.
func New(r io.Reader, w io.Writer) (*Client, *reader) {
	c := &Client{w: w, pending: map[int]chan rpcReply{}}
	return c, &reader{c: c, br: bufio.NewScanner(r)}
}

type reader struct {
	c  *Client
	br *bufio.Scanner
}

// Run pumps the transport until EOF or context cancel, routing responses to
// waiting callers and dispatching the agent's requests and notifications. It
// returns the transport error, or nil on clean EOF.
func (rd *reader) Run(ctx context.Context) error {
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
		case m.Method != "" && m.ID != nil:
			rd.c.handleAgentRequest(m)
		case m.Method != "":
			rd.c.handleNotification(m)
		case m.ID != nil:
			rd.c.deliver(*m.ID, rpcReply{result: m.Result, err: m.Error})
		}
	}
	return rd.br.Err()
}

func (c *Client) deliver(id int, reply rpcReply) {
	c.mu.Lock()
	ch := c.pending[id]
	delete(c.pending, id)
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
// handles is session/request_permission (allow, by default); anything else gets
// a method-not-found, since with agy's base tools disabled and gravity's tools
// served over MCP the agent needs no client-side filesystem or terminal. The
// response is written off the read loop: a synchronous write here would block the
// loop until the peer reads it, deadlocking against a peer that is itself waiting
// to write the next message we must read.
func (c *Client) handleAgentRequest(m wireMsg) {
	id := *m.ID
	if m.Method == "session/request_permission" {
		allow := false // fail closed: a nil OnPermission denies
		if c.OnPermission != nil {
			allow = c.OnPermission(m.Params)
		}
		opt := "allow"
		if !allow {
			opt = "reject"
		}
		go c.respond(id, map[string]any{"outcome": map[string]any{"outcome": "selected", "optionId": opt}}, nil)
		return
	}
	go c.respond(id, nil, &RPCError{Code: -32601, Message: "method not supported by gravity client: " + m.Method})
}

func parseUpdate(params json.RawMessage) Update {
	var p struct {
		Update struct {
			SessionUpdate string `json:"sessionUpdate"`
			Content       struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"update"`
	}
	_ = json.Unmarshal(params, &p)
	return Update{Kind: p.Update.SessionUpdate, Text: p.Update.Content.Text, Raw: params}
}

// call sends a request and waits for its response.
func (c *Client) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	c.mu.Lock()
	c.nextID++
	id := c.nextID
	ch := make(chan rpcReply, 1)
	c.pending[id] = ch
	c.mu.Unlock()

	if err := c.send(wireMsg{JSONRPC: "2.0", ID: &id, Method: method, Params: mustRaw(params)}); err != nil {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return nil, err
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case reply := <-ch:
		if reply.err != nil {
			return nil, reply.err
		}
		return reply.result, nil
	}
}

func (c *Client) respond(id int, result any, rpcErr *RPCError) {
	_ = c.send(wireMsg{JSONRPC: "2.0", ID: &id, Result: mustRaw(result), Error: rpcErr})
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
