package agydrive

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeAgent plays agy over a pipe: it reads the client's JSON-RPC requests and
// scripts ACP responses, streaming assistant chunks on a prompt. It records the
// session/new params so a test can assert what the client sent.
type fakeAgent struct {
	in  io.Reader // what the client wrote (agent reads)
	out io.Writer // what the agent writes (client reads)

	mu            sync.Mutex
	newSessionRaw json.RawMessage
	gotPermission bool
	permOutcome   string // optionId the client chose (allow/reject)
}

func (a *fakeAgent) run() {
	sc := bufio.NewScanner(a.in)
	sc.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 {
			continue
		}
		var m struct {
			ID     *int            `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
			Result json.RawMessage `json:"result"`
		}
		if json.Unmarshal(line, &m) != nil {
			continue
		}
		switch {
		case m.Method == "initialize":
			a.reply(*m.ID, map[string]any{"protocolVersion": 1, "agentInfo": map[string]any{"name": "fake-agy"}})
		case m.Method == "session/new":
			a.mu.Lock()
			a.newSessionRaw = m.Params
			a.mu.Unlock()
			a.reply(*m.ID, map[string]any{"sessionId": "s1"})
		case m.Method == "session/prompt":
			// Ask the client for permission (it should auto-allow) and read its
			// response inline, then stream two assistant chunks and end the turn.
			a.request("session/request_permission", map[string]any{"sessionId": "s1"})
			if sc.Scan() {
				var r struct {
					Method string `json:"method"`
					Result struct {
						Outcome struct {
							OptionID string `json:"optionId"`
						} `json:"outcome"`
					} `json:"result"`
				}
				if json.Unmarshal(sc.Bytes(), &r) == nil && r.Method == "" {
					a.mu.Lock()
					a.gotPermission = true
					a.permOutcome = r.Result.Outcome.OptionID
					a.mu.Unlock()
				}
			}
			a.notify("session/update", chunk("Hello "))
			a.notify("session/update", chunk("world"))
			a.reply(*m.ID, map[string]any{"stopReason": "end_turn"})
		}
	}
}

func chunk(text string) map[string]any {
	return map[string]any{"update": map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": text}}}
}

func (a *fakeAgent) reply(id int, result any) {
	a.writeLine(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
}

func (a *fakeAgent) notify(method string, params any) {
	a.writeLine(map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
}

// request sends an agent->client request with a fixed id; the client's response
// comes back on a.in and is noticed in run().
func (a *fakeAgent) request(method string, params any) {
	a.writeLine(map[string]any{"jsonrpc": "2.0", "id": 9001, "method": method, "params": params})
}

func (a *fakeAgent) writeLine(v any) {
	b, _ := json.Marshal(v)
	b = append(b, '\n')
	_, _ = a.out.Write(b)
}

func TestDriveHandshakePromptFlow(t *testing.T) {
	agentIn, clientOut := io.Pipe() // client writes -> agent reads
	clientIn, agentOut := io.Pipe() // agent writes -> client reads
	agent := &fakeAgent{in: agentIn, out: agentOut}
	go agent.run()

	client, rd := New(clientIn, clientOut)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	go func() { _ = rd.Run(ctx) }()

	init, err := client.Initialize(ctx)
	if err != nil {
		t.Fatalf("Initialize: %v", err)
	}
	if init.ProtocolVersion != 1 || init.AgentInfo["name"] != "fake-agy" {
		t.Fatalf("initialize result: %+v", init)
	}

	servers := []MCPServer{{Name: "gravity", Command: "gty", Args: []string{"__acp-tools"}}}
	sid, err := client.NewSession(ctx, "/work", servers, "use gravity tools only")
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	if sid != "s1" {
		t.Fatalf("sessionId: want s1, got %q", sid)
	}
	// The client must have told the agent about gravity's MCP server.
	agent.mu.Lock()
	ns := string(agent.newSessionRaw)
	agent.mu.Unlock()
	if !strings.Contains(ns, `"gravity"`) || !strings.Contains(ns, "__acp-tools") {
		t.Errorf("session/new did not carry gravity MCP server: %s", ns)
	}
	if !strings.Contains(ns, "use gravity tools only") {
		t.Errorf("session/new did not carry system-prompt append: %s", ns)
	}

	text, stop, err := client.Prompt(ctx, sid, "do the thing")
	if err != nil {
		t.Fatalf("Prompt: %v", err)
	}
	if text != "Hello world" {
		t.Errorf("assistant text: want %q, got %q", "Hello world", text)
	}
	if stop != "end_turn" {
		t.Errorf("stopReason: want end_turn, got %q", stop)
	}

	// The client auto-answered the agent's permission request; with no
	// OnPermission set it must FAIL CLOSED and reject.
	agent.mu.Lock()
	got := agent.gotPermission
	outcome := agent.permOutcome
	agent.mu.Unlock()
	if !got {
		t.Errorf("client did not answer session/request_permission")
	}
	if outcome != "reject" {
		t.Errorf("nil OnPermission must fail closed (reject), got %q", outcome)
	}
}

func TestExplicitPermissionAllows(t *testing.T) {
	agentIn, clientOut := io.Pipe()
	clientIn, agentOut := io.Pipe()
	agent := &fakeAgent{in: agentIn, out: agentOut}
	go agent.run()

	client, rd := New(clientIn, clientOut)
	client.OnPermission = func(json.RawMessage) bool { return true } // gate runs downstream
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	go func() { _ = rd.Run(ctx) }()

	if _, err := client.Initialize(ctx); err != nil {
		t.Fatalf("Initialize: %v", err)
	}
	sid, err := client.NewSession(ctx, "/work", nil, "")
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	if _, _, err := client.Prompt(ctx, sid, "go"); err != nil {
		t.Fatalf("Prompt: %v", err)
	}
	agent.mu.Lock()
	outcome := agent.permOutcome
	agent.mu.Unlock()
	if outcome != "allow" {
		t.Errorf("explicit OnPermission(true) must allow, got %q", outcome)
	}
}

func TestPromptPropagatesRPCError(t *testing.T) {
	agentIn, clientOut := io.Pipe()
	clientIn, agentOut := io.Pipe()
	// Minimal agent that errors every request.
	go func() {
		sc := bufio.NewScanner(agentIn)
		for sc.Scan() {
			var m struct {
				ID *int `json:"id"`
			}
			if json.Unmarshal(sc.Bytes(), &m) != nil || m.ID == nil {
				continue
			}
			b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": *m.ID, "error": map[string]any{"code": -32000, "message": "boom"}})
			_, _ = agentOut.Write(append(b, '\n'))
		}
	}()
	client, rd := New(clientIn, clientOut)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	go func() { _ = rd.Run(ctx) }()

	if _, err := client.Initialize(ctx); err == nil {
		t.Fatal("expected initialize to surface the agent's RPC error")
	}
}
