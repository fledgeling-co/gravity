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

	"github.com/fledgeling-co/gravity/internal/model"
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

// agy 1.5.18 sends string JSON-RPC ids ("1", "2") and options [{optionId:"allow",
// kind:"allow_once"}, {optionId:"deny", kind:"reject_once"}] on
// session/request_permission. The client must decode string ids, echo them back
// verbatim, and pick the agent's optionId ("deny" on rejection, "allow" on allow).
func TestPermissionStringIDAndDynamicOptionID(t *testing.T) {
	agentIn, clientOut := io.Pipe()
	clientIn, agentOut := io.Pipe()

	var gotIDs []string
	var gotOpts []string
	var mu sync.Mutex
	go func() {
		sc := bufio.NewScanner(agentIn)
		write := func(v any) {
			b, _ := json.Marshal(v)
			_, _ = agentOut.Write(append(b, '\n'))
		}
		for sc.Scan() {
			var m struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
			}
			if json.Unmarshal(sc.Bytes(), &m) != nil {
				continue
			}
			switch m.Method {
			case "initialize":
				write(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": map[string]any{"protocolVersion": 1}})
			case "session/new":
				write(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": map[string]any{
					"sessionId": "s-str",
					"modes":     map[string]any{"currentModeId": "default"},
				}})
			case "session/prompt":
				opts := []map[string]any{
					{"optionId": "allow", "name": "Allow", "kind": "allow_once"},
					{"optionId": "deny", "name": "Deny", "kind": "reject_once"},
				}
				// 1) Gravity MCP tool -> allowed with string id "1"
				write(map[string]any{"jsonrpc": "2.0", "id": "1", "method": "session/request_permission", "params": map[string]any{
					"sessionId": "s-str",
					"toolCall":  map[string]any{"name": "mcp_gravity_list_dir"},
					"options":   opts,
				}})
				if sc.Scan() {
					var r struct {
						ID     json.RawMessage `json:"id"`
						Result struct {
							Outcome struct {
								OptionID string `json:"optionId"`
							} `json:"outcome"`
						} `json:"result"`
					}
					_ = json.Unmarshal(sc.Bytes(), &r)
					mu.Lock()
					gotIDs = append(gotIDs, string(r.ID))
					gotOpts = append(gotOpts, r.Result.Outcome.OptionID)
					mu.Unlock()
				}
				// 2) Built-in write_file -> denied with string id "2" and optionId "deny"
				write(map[string]any{"jsonrpc": "2.0", "id": "2", "method": "session/request_permission", "params": map[string]any{
					"sessionId": "s-str",
					"toolCall":  map[string]any{"name": "write_file"},
					"options":   opts,
				}})
				if sc.Scan() {
					var r struct {
						ID     json.RawMessage `json:"id"`
						Result struct {
							Outcome struct {
								OptionID string `json:"optionId"`
							} `json:"outcome"`
						} `json:"result"`
					}
					_ = json.Unmarshal(sc.Bytes(), &r)
					mu.Lock()
					gotIDs = append(gotIDs, string(r.ID))
					gotOpts = append(gotOpts, r.Result.Outcome.OptionID)
					mu.Unlock()
				}
				write(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": map[string]any{
					"stopReason": "end_turn",
					"usage":      map[string]any{"inputTokens": 100, "outputTokens": 20, "cachedReadTokens": 50, "thoughtTokens": 10, "totalTokens": 130},
				}})
			}
		}
	}()

	client, rd := New(clientIn, clientOut)
	client.OnPermission = AllowOnly("gravity", "list_dir")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	go func() { _ = rd.Run(ctx) }()

	if _, err := client.Initialize(ctx); err != nil {
		t.Fatal(err)
	}
	sid, err := client.NewSession(ctx, "/work", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	res, err := client.PromptFull(ctx, sid, "check")
	if err != nil {
		t.Fatal(err)
	}
	if res.Usage.InputTokens != 100 || res.Usage.CachedReadTokens != 50 || res.Usage.OutputTokens != 20 {
		t.Errorf("usage = %+v, want 100/50/20", res.Usage)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(gotIDs) != 2 || gotIDs[0] != `"1"` || gotIDs[1] != `"2"` {
		t.Fatalf("echoed string ids = %v, want [\"1\" \"2\"]", gotIDs)
	}
	if gotOpts[0] != "allow" || gotOpts[1] != "deny" {
		t.Fatalf("optionIds = %v, want [allow deny]", gotOpts)
	}
}

// If agy opens a session in a permissive mode (e.g. accept-edits from real
// ~/.gemini), NewSession switches it to default ask mode via session/set_mode
// and fails closed if that switch is refused.
func TestNewSessionEnforcesDefaultAskMode(t *testing.T) {
	run := func(setModeErr bool) (sawSetMode string, err error) {
		agentIn, clientOut := io.Pipe()
		clientIn, agentOut := io.Pipe()
		var mu sync.Mutex
		go func() {
			sc := bufio.NewScanner(agentIn)
			write := func(v any) {
				b, _ := json.Marshal(v)
				_, _ = agentOut.Write(append(b, '\n'))
			}
			for sc.Scan() {
				var m struct {
					ID     json.RawMessage `json:"id"`
					Method string          `json:"method"`
					Params struct {
						ModeID string `json:"modeId"`
					} `json:"params"`
				}
				if json.Unmarshal(sc.Bytes(), &m) != nil {
					continue
				}
				switch m.Method {
				case "session/new":
					write(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": map[string]any{
						"sessionId": "s-mode",
						"modes":     map[string]any{"currentModeId": "accept-edits"},
					}})
				case "session/set_mode":
					mu.Lock()
					sawSetMode = m.Params.ModeID
					mu.Unlock()
					if setModeErr {
						write(map[string]any{"jsonrpc": "2.0", "id": m.ID, "error": map[string]any{"code": -32000, "message": "denied"}})
					} else {
						write(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": map[string]any{}})
					}
				}
			}
		}()
		client, rd := New(clientIn, clientOut)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		go func() { _ = rd.Run(ctx) }()
		_, err = client.NewSession(ctx, "/work", nil, "")
		mu.Lock()
		defer mu.Unlock()
		return sawSetMode, err
	}

	mode, err := run(false)
	if err != nil || mode != "default" {
		t.Fatalf("expected session/set_mode=default to succeed, got mode=%q err=%v", mode, err)
	}
	if _, err := run(true); err == nil {
		t.Fatal("expected NewSession to fail closed when switching off accept-edits fails")
	}
}

func TestApprovalIPCRoundTrip(t *testing.T) {
	srv, err := StartApprovalServer(func(c model.FunctionCall) bool {
		return c.Name == "edit"
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	approve := ApprovalClient(srv.SocketPath())
	if !approve(context.Background(), model.FunctionCall{Name: "edit", Args: map[string]any{"path": "a.go"}}) {
		t.Error("expected edit to be approved")
	}
	if approve(context.Background(), model.FunctionCall{Name: "run_command", Args: map[string]any{"command": "rm -rf /"}}) {
		t.Error("expected run_command to be declined")
	}
	_ = srv.Close()
	if approve(context.Background(), model.FunctionCall{Name: "edit"}) {
		t.Error("closed socket must fail closed (false)")
	}
}
