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

// Usage is the token usage reported by agy at the end of a session/prompt.
type Usage struct {
	InputTokens       int `json:"inputTokens"`
	OutputTokens      int `json:"outputTokens"`
	CachedReadTokens  int `json:"cachedReadTokens"`
	CachedWriteTokens int `json:"cachedWriteTokens"`
	ThoughtTokens     int `json:"thoughtTokens"`
	TotalTokens       int `json:"totalTokens"`
}

// PromptResult is the complete return of one session/prompt turn.
type PromptResult struct {
	Text       string
	StopReason string
	Usage      Usage
}

// NewSession opens a session rooted at cwd, telling the agent which MCP servers
// to connect to for tools. systemPromptAppend, when set, is passed as the
// Antigravity system-prompt addendum (the append capability the agent advertises
// at initialize).
//
// Defense in depth against permissive real ~/.gemini settings (e.g. agentMode:
// "accept-edits" or "auto"): if the agent reports a currentModeId other than
// "default" (ask-before-edits-and-commands), NewSession calls session/set_mode
// to switch it back to "default" and fails closed if that switch is refused.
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
		Modes     struct {
			CurrentModeID string `json:"currentModeId"`
		} `json:"modes"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return "", fmt.Errorf("agydrive: decode session/new: %w", err)
	}
	if res.SessionID == "" {
		return "", fmt.Errorf("agydrive: session/new returned no sessionId")
	}
	if res.Modes.CurrentModeID != "" && res.Modes.CurrentModeID != "default" {
		if err := c.SetMode(ctx, res.SessionID, "default"); err != nil {
			return "", fmt.Errorf("agydrive: session opened in mode %q and refusing to continue without switching to default ask mode: %w", res.Modes.CurrentModeID, err)
		}
	}
	return res.SessionID, nil
}

// SetMode changes the ACP session's execution mode (e.g. "default").
func (c *Client) SetMode(ctx context.Context, sessionID, modeID string) error {
	_, err := c.call(ctx, "session/set_mode", map[string]any{
		"sessionId": sessionID,
		"modeId":    modeID,
	})
	return err
}

// Cancel sends a session/cancel notification to interrupt an in-flight prompt.
func (c *Client) Cancel(sessionID string) error {
	return c.notify("session/cancel", map[string]any{"sessionId": sessionID})
}

// Prompt sends one user turn and blocks until the agent finishes it, returning
// the assistant's accumulated text and the ACP stop reason (e.g. end_turn).
func (c *Client) Prompt(ctx context.Context, sessionID, text string) (assistant string, stopReason string, err error) {
	res, err := c.PromptFull(ctx, sessionID, text)
	return res.Text, res.StopReason, err
}

// PromptFull sends one user turn and returns the accumulated assistant text,
// stop reason, and token usage reported by agy.
func (c *Client) PromptFull(ctx context.Context, sessionID, text string) (PromptResult, error) {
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
		return PromptResult{Text: acc.String()}, err
	}
	var res struct {
		StopReason string `json:"stopReason"`
		Usage      Usage  `json:"usage"`
	}
	_ = json.Unmarshal(raw, &res)
	return PromptResult{Text: acc.String(), StopReason: res.StopReason, Usage: res.Usage}, nil
}

// Session is a running agy ACP subprocess with its client and read loop wired.
type Session struct {
	Client    *Client
	cmd       *exec.Cmd
	cancel    context.CancelFunc
	rderr     chan error
	closeOnce sync.Once
	closeErr  error
}

// SpawnOptions installs callbacks on the ACP client before the reader goroutine
// starts, avoiding any race between Spawn returning and early incoming messages.
type SpawnOptions struct {
	OnUpdate     func(Update)
	OnPermission func(params json.RawMessage) bool
}

// Spawn launches `agy acp --stdio` as a child and wires an ACP client to it.
// Telemetry is deliberately left ON (no --disable-telemetry): genuine agy
// telemetry is what makes a driven session indistinguishable from an interactive
// one, so suppressing it would itself be the anomaly.
//
// geminiDir, when set, points agy at an isolated config; empty uses agy's real
// ~/.gemini, so auth, folder trust and MCP all work natively and gravity's tools
// are added over the ACP session instead. skipPermissions passes
// --dangerously-skip-permissions (auto-run tools without asking); it is opt-in.
// The one combination refused is skip-permissions against the real config: that
// would auto-approve agy's own built-in tools, which never pass gravity's gate.
// With skip-permissions off (the default), the client answers each permission
// request with an allowlist of only gravity's tools, so a built-in is refused at
// approval even on the real config. The read loop runs until the child exits;
// Close stops it.
func Spawn(ctx context.Context, agyPath, geminiDir string, skipPermissions bool) (*Session, error) {
	return SpawnWithOptions(ctx, agyPath, geminiDir, skipPermissions, SpawnOptions{})
}

// SpawnWithOptions launches `agy acp --stdio` and installs opts callbacks on
// the client before starting the reader goroutine.
func SpawnWithOptions(ctx context.Context, agyPath, geminiDir string, skipPermissions bool, opts SpawnOptions) (*Session, error) {
	if skipPermissions && geminiDir == "" {
		return nil, fmt.Errorf("agydrive: refusing to skip permissions without an isolated --gemini-dir: agy's own tools would run auto-approved, bypassing gravity's gate")
	}
	runCtx, cancel := context.WithCancel(ctx)
	args := []string{"acp", "--stdio"}
	if skipPermissions {
		args = append(args, "--dangerously-skip-permissions")
	}
	if geminiDir != "" {
		args = append(args, "--gemini-dir", geminiDir)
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
	if opts.OnUpdate != nil {
		client.SetOnUpdate(opts.OnUpdate)
	}
	if opts.OnPermission != nil {
		client.SetOnPermission(opts.OnPermission)
	}
	rderr := make(chan error, 1)
	go func() { rderr <- rd.Run(runCtx) }()
	return &Session{Client: client, cmd: cmd, cancel: cancel, rderr: rderr}, nil
}

// Close stops the read loop and the agy child, and waits for it to exit. It is
// idempotent and safe to call more than once.
func (s *Session) Close() error {
	if s == nil {
		return nil
	}
	s.closeOnce.Do(func() {
		if s.cancel != nil {
			s.cancel()
		}
		if s.cmd != nil && s.cmd.Process != nil {
			_ = s.cmd.Process.Kill()
		}
		if s.cmd != nil {
			s.closeErr = s.cmd.Wait()
		}
		if s.rderr != nil {
			<-s.rderr
		}
	})
	return s.closeErr
}
