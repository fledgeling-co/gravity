package agydrive

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
	"sync"
)

// promptAccum collects the assistant's streamed text chunks for one prompt.
type promptAccum struct {
	mu sync.Mutex
	b  strings.Builder
}

func (p *promptAccum) add(s string) {
	p.mu.Lock()
	p.b.WriteString(s)
	p.mu.Unlock()
}

func (p *promptAccum) String() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.b.String()
}

// MCPServer is one stdio MCP server the agent is told to connect to for tools
// (ACP session/new). gravity registers its own tool server here so agy calls
// gravity's tools rather than its built-ins.
type MCPServer struct {
	Name    string   `json:"name"`
	Command string   `json:"command"`
	Args    []string `json:"args,omitempty"`
	Env     []EnvVar `json:"env,omitempty"`
}

// EnvVar is one environment entry for an MCP server (ACP's name/value shape).
type EnvVar struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// InitializeResult is the subset of the agent's initialize reply gravity reads.
type InitializeResult struct {
	ProtocolVersion int             `json:"protocolVersion"`
	AgentInfo       map[string]any  `json:"agentInfo"`
	Raw             json.RawMessage `json:"-"`
}

// Initialize performs the ACP handshake, declaring gravity's client
// capabilities. ACP protocolVersion here is the integer 1 agy answered with.
func (c *Client) Initialize(ctx context.Context) (InitializeResult, error) {
	raw, err := c.call(ctx, "initialize", map[string]any{
		"protocolVersion": 1,
		"clientCapabilities": map[string]any{
			"fs": map[string]any{"readTextFile": true, "writeTextFile": true},
		},
	})
	if err != nil {
		return InitializeResult{}, err
	}
	var res InitializeResult
	_ = json.Unmarshal(raw, &res)
	res.Raw = raw
	return res, nil
}

// NewSession opens a session rooted at cwd, telling the agent which MCP servers
// to connect to for tools. systemPromptAppend, when set, is passed as the
// Antigravity system-prompt addendum (the append capability the agent advertises
// at initialize); it is also reinforced by the isolated gemini-dir's GEMINI.md,
// since the exact _meta shape is best-effort.
func (c *Client) NewSession(ctx context.Context, cwd string, servers []MCPServer, systemPromptAppend string) (string, error) {
	params := map[string]any{"cwd": cwd, "mcpServers": servers}
	if systemPromptAppend != "" {
		params["_meta"] = map[string]any{"antigravity": map[string]any{"systemPrompt": map[string]any{"append": systemPromptAppend}}}
	}
	raw, err := c.call(ctx, "session/new", params)
	if err != nil {
		return "", err
	}
	var res struct {
		SessionID string `json:"sessionId"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return "", fmt.Errorf("agydrive: decode session/new: %w", err)
	}
	if res.SessionID == "" {
		return "", fmt.Errorf("agydrive: session/new returned no sessionId")
	}
	return res.SessionID, nil
}

// Prompt sends one user turn and blocks until the agent finishes it, returning
// the assistant's accumulated text and the ACP stop reason (e.g. end_turn). The
// agent's tool calls run against gravity's tool server while this blocks; their
// text is not part of the return, only the assistant message is.
func (c *Client) Prompt(ctx context.Context, sessionID, text string) (assistant string, stopReason string, err error) {
	acc := &promptAccum{}
	c.mu.Lock()
	c.accum = acc
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.accum = nil
		c.mu.Unlock()
	}()

	raw, err := c.call(ctx, "session/prompt", map[string]any{
		"sessionId": sessionID,
		"prompt":    []map[string]any{{"type": "text", "text": text}},
	})
	if err != nil {
		return acc.String(), "", err
	}
	var res struct {
		StopReason string `json:"stopReason"`
	}
	_ = json.Unmarshal(raw, &res)
	return acc.String(), res.StopReason, nil
}

// Session is a running agy ACP subprocess with its client and read loop wired.
type Session struct {
	Client *Client
	cmd    *exec.Cmd
	cancel context.CancelFunc
	rderr  chan error
}

// Spawn launches `agy acp --stdio` as a child and wires an ACP client to it.
// Telemetry is deliberately left ON (no --disable-telemetry): genuine agy
// telemetry is what makes a driven session indistinguishable from an interactive
// one, so suppressing it would itself be the anomaly. geminiDir isolates agy's
// config (base tools disabled, only gravity's MCP) from the user's real
// ~/.gemini. The read loop runs until the child exits; Close stops it.
// Spawn launches `agy acp --stdio` as a child and wires an ACP client to it.
// Telemetry is deliberately left ON (no --disable-telemetry): genuine agy
// telemetry is what makes a driven session indistinguishable from an interactive
// one, so suppressing it would itself be the anomaly. geminiDir isolates agy's
// config (base tools disabled, only gravity's MCP) from the user's real
// ~/.gemini and is required.
//
// skipPermissions passes --dangerously-skip-permissions, which makes agy auto-run
// its tools without asking. It is OFF by default and unsafe unless it has been
// confirmed that agy exposes no built-in tools: with it off, a tool agy wants to
// run is announced as a permission request the client answers, so a built-in that
// slipped past the isolated config is refused there rather than run unseen. Leave
// it off and answer permissions with an allowlist (AllowOnly) unless a live check
// of agy's tool list has proven the built-ins are gone.
func Spawn(ctx context.Context, agyPath, geminiDir string, skipPermissions bool) (*Session, error) {
	// Fail closed: the isolated gemini-dir disables agy's base tools and routes
	// every tool through gravity's gated MCP server. Without it, driving agy would
	// expose agy's own read_file/run_command, which never pass gravity's gate — so
	// refuse to spawn rather than drive an unrestricted agy.
	if geminiDir == "" {
		return nil, fmt.Errorf("agydrive: refusing to spawn without an isolated --gemini-dir that disables agy's base tools")
	}
	runCtx, cancel := context.WithCancel(ctx)
	args := []string{"acp", "--stdio", "--gemini-dir", geminiDir}
	if skipPermissions {
		args = append(args, "--dangerously-skip-permissions")
	}
	cmd := exec.CommandContext(runCtx, agyPath, args...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		cancel()
		return nil, fmt.Errorf("agydrive: start agy acp: %w", err)
	}
	client, rd := New(stdout, stdin)
	rderr := make(chan error, 1)
	go func() { rderr <- rd.Run(runCtx) }()
	return &Session{Client: client, cmd: cmd, cancel: cancel, rderr: rderr}, nil
}

// Close stops the read loop and the agy child, and waits for it to exit.
func (s *Session) Close() error {
	s.cancel()
	_ = s.cmd.Process.Kill()
	err := s.cmd.Wait()
	<-s.rderr
	return err
}
