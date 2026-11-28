package codemode

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/fledgeling-co/gravity/internal/errs"
	"github.com/fledgeling-co/gravity/internal/policy"
	"github.com/fledgeling-co/gravity/internal/redact"
	"github.com/fledgeling-co/gravity/internal/sandbox"
	"github.com/fledgeling-co/gravity/internal/shell"
)

const (
	defaultTimeout      = 30 * time.Second
	maxTimeout          = 120 * time.Second
	defaultMaxSteps     = 20
	hardMaxSteps        = 50
	maxScriptBytes      = 64 * 1024
	maxRawCaptureBytes  = 1024 * 1024
	killGraceAfterTerm  = 200 * time.Millisecond
	maxPlaceholderBytes = 16 * 1024
)

// Config configures a Sandboxed Code Mode runner (EXT-14a).
type Config struct {
	// Enabled must be true (driven by user-only `codemode.enabled=true`).
	Enabled bool
	// Workspace is the project root exposed read/write inside the OS sandbox.
	Workspace string
	// Home is the user's home directory used for SBX-3 credential read denies.
	Home string
	// Sandbox is the host OS sandbox outcome; Code Mode strictly requires a full
	// OS sandbox (StateBwrap + CommandsAllowed=true) and fails closed on
	// StateNone, StatePartial, or StateHostDeclared.
	Sandbox sandbox.Outcome
	// Network is the sandbox network policy (default: network completely off).
	Network sandbox.NetworkPolicy
	// Mode and Policy gate both outer shell scripts and every nested RPC tool call.
	Mode   policy.Mode
	Policy policy.Policy
	// OuterApproved indicates the host runtime gate already obtained explicit
	// user approval for this outer code_mode_exec invocation (e.g. ask/accept-edits
	// approval dialog). ModePlan, explicit policy.Deny, OS sandboxing, and nested
	// RPC policy checks remain strictly enforced even when OuterApproved is true.
	OuterApproved bool
	// Redactor scrubs all script and nested tool outputs (SEC-2).
	Redactor *redact.Redactor
	// ArtifactDir receives overflow logs when output exceeds 32 KB (TOOL-4).
	ArtifactDir string
	// Timeout caps script/pipeline wall-clock execution (default 30s, max 120s).
	Timeout time.Duration
	// MaxSteps caps steps in JSON pipeline mode (default 20, max 50).
	MaxSteps int
	// MaxCalls caps total RPC calls per execution (default 32, max 64).
	MaxCalls int
	// Dispatch executes policy-approved nested tools via Gravity's runtime.
	Dispatch ToolDispatcher
}

// Step is one step in a JSON batch pipeline.
type Step struct {
	ID              string         `json:"id,omitempty"`
	Tool            string         `json:"tool"`
	Args            map[string]any `json:"args,omitempty"`
	ContinueOnError bool           `json:"continue_on_error,omitempty"`
}

// StepResult records one executed pipeline step's outcome.
type StepResult struct {
	ID         string `json:"id,omitempty"`
	Tool       string `json:"tool"`
	OK         bool   `json:"ok"`
	Output     string `json:"output,omitempty"`
	Error      string `json:"error,omitempty"`
	Reason     string `json:"reason,omitempty"`
	Overflowed bool   `json:"overflowed,omitempty"`
	Artifact   string `json:"artifact,omitempty"`
}

// ExecRequest is the input to Runner.Run.
type ExecRequest struct {
	Mode           string `json:"mode,omitempty"` // "pipeline" or "shell"
	Steps          []Step `json:"steps,omitempty"`
	Script         string `json:"script,omitempty"`
	TimeoutSeconds int    `json:"timeout_seconds,omitempty"`
}

// ExecResult is the redacted, 32 KB-capped result of a Code Mode execution.
type ExecResult struct {
	Mode       string        `json:"mode"`
	ExitCode   int           `json:"exit_code"`
	Output     string        `json:"output"`
	Overflowed bool          `json:"overflowed,omitempty"`
	Artifact   string        `json:"artifact,omitempty"`
	TimedOut   bool          `json:"timed_out,omitempty"`
	Steps      []StepResult  `json:"steps,omitempty"`
	RPCCalls   int           `json:"rpc_calls"`
	Duration   time.Duration `json:"duration"`
}

// Runner executes Sandboxed Code Mode batch scripts and pipelines (EXT-14a).
type Runner struct {
	cfg Config
}

// NewRunner creates a Sandboxed Code Mode runner from cfg.
func NewRunner(cfg Config) *Runner {
	return &Runner{cfg: cfg}
}

// Run validates gating and OS sandbox preconditions, starts a per-run 0600 Unix
// socket RPC bridge, and executes either a structured JSON step pipeline or a
// sandboxed shell script inside macOS Seatbelt / Linux bubblewrap.
func (r *Runner) Run(ctx context.Context, req ExecRequest) (ExecResult, error) {
	if !r.cfg.Enabled {
		return ExecResult{}, errs.New(errs.ReasonPolicyApprovalRequired,
			"code mode is disabled; set codemode.enabled=true in user config to opt in", nil)
	}
	if !r.cfg.Sandbox.CommandsAllowed || r.cfg.Sandbox.State != sandbox.StateBwrap {
		return ExecResult{}, errs.New(errs.ReasonSandboxUnavailable,
			fmt.Sprintf("code mode requires a full OS sandbox (Seatbelt or bubblewrap), got state %q", r.cfg.Sandbox.State),
			map[string]string{"sandbox_state": string(r.cfg.Sandbox.State)})
	}
	if r.cfg.Dispatch == nil {
		return ExecResult{}, fmt.Errorf("code mode runner has no tool dispatcher")
	}

	wsAbs, err := filepath.Abs(r.cfg.Workspace)
	if err != nil {
		return ExecResult{}, fmt.Errorf("resolve workspace: %w", err)
	}
	wsReal, err := filepath.EvalSymlinks(wsAbs)
	if err != nil {
		return ExecResult{}, fmt.Errorf("canonicalize workspace: %w", err)
	}
	homeReal := r.cfg.Home
	if homeReal != "" {
		if hAbs, herr := filepath.Abs(homeReal); herr == nil {
			homeReal = hAbs
		}
		if hReal, herr := filepath.EvalSymlinks(homeReal); herr == nil {
			homeReal = hReal
		}
	}

	timeout := r.cfg.Timeout
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	if timeout > maxTimeout {
		timeout = maxTimeout
	}
	if req.TimeoutSeconds > 0 {
		reqTO := time.Duration(req.TimeoutSeconds) * time.Second
		if reqTO < timeout {
			timeout = reqTO
		}
	}

	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	if mode == "" {
		if len(req.Steps) > 0 {
			mode = "pipeline"
		} else if strings.TrimSpace(req.Script) != "" {
			mode = "shell"
		}
	}
	if mode != "pipeline" && mode != "shell" {
		return ExecResult{}, fmt.Errorf("code mode requires mode 'pipeline' (with steps) or 'shell' (with script)")
	}

	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	red := r.cfg.Redactor
	if red == nil {
		red = redact.New()
	}

	srv, err := StartRPCServer(runCtx, RPCServerConfig{
		Workspace:   wsReal,
		Home:        homeReal,
		Mode:        r.cfg.Mode,
		Policy:      r.cfg.Policy,
		Redactor:    red,
		ArtifactDir: r.cfg.ArtifactDir,
		MaxCalls:    r.cfg.MaxCalls,
		Dispatch:    r.cfg.Dispatch,
	})
	if err != nil {
		return ExecResult{}, err
	}
	defer srv.Close()

	start := time.Now()
	switch mode {
	case "pipeline":
		return r.runPipeline(runCtx, srv, req.Steps, red, start)
	case "shell":
		return r.runShell(runCtx, srv, wsReal, homeReal, req.Script, red, start)
	default:
		return ExecResult{}, fmt.Errorf("unsupported code mode %q", mode)
	}
}

func (r *Runner) runPipeline(ctx context.Context, srv *RPCServer, steps []Step, red *redact.Redactor, start time.Time) (ExecResult, error) {
	if len(steps) == 0 {
		return ExecResult{}, fmt.Errorf("pipeline mode requires at least one step")
	}
	maxSteps := r.cfg.MaxSteps
	if maxSteps <= 0 {
		maxSteps = defaultMaxSteps
	}
	if maxSteps > hardMaxSteps {
		maxSteps = hardMaxSteps
	}
	if len(steps) > maxSteps {
		return ExecResult{}, errs.New(errs.ReasonBudgetExhausted,
			fmt.Sprintf("code mode pipeline has %d steps, exceeding max %d", len(steps), maxSteps), nil)
	}

	outputsByID := map[string]string{}
	results := make([]StepResult, 0, len(steps))
	exitCode := 0

	var summary strings.Builder
	for i, step := range steps {
		if ctx.Err() != nil {
			exitCode = -1
			break
		}
		stepID := strings.TrimSpace(step.ID)
		if stepID == "" {
			stepID = fmt.Sprintf("step_%d", i+1)
		}
		resolvedArgs := expandStepArgs(step.Args, outputsByID)
		resp, err := CallRPC(ctx, srv.SocketPath(), srv.Token(), step.Tool, resolvedArgs)
		if err != nil {
			sr := StepResult{ID: stepID, Tool: step.Tool, OK: false, Error: err.Error()}
			results = append(results, sr)
			fmt.Fprintf(&summary, "[%s] %s error: %s\n", stepID, step.Tool, err.Error())
			exitCode = 1
			if !step.ContinueOnError {
				break
			}
			continue
		}
		sr := StepResult{
			ID:         stepID,
			Tool:       step.Tool,
			OK:         resp.OK && !resp.IsError,
			Output:     resp.Output,
			Error:      resp.Error,
			Reason:     resp.Reason,
			Overflowed: resp.Overflowed,
			Artifact:   resp.Artifact,
		}
		results = append(results, sr)
		if sr.OK {
			outputsByID[stepID] = sr.Output
			fmt.Fprintf(&summary, "[%s] %s ok:\n%s\n", stepID, step.Tool, sr.Output)
		} else {
			errText := sr.Error
			if errText == "" {
				errText = sr.Output
			}
			fmt.Fprintf(&summary, "[%s] %s failed: %s\n", stepID, step.Tool, errText)
			exitCode = 1
			if !step.ContinueOnError {
				break
			}
		}
	}

	scrubbed := red.Redact(strings.TrimRight(summary.String(), "\n"))
	capped, artifact := capAndSpill(scrubbed, "", r.cfg.ArtifactDir, red)
	return ExecResult{
		Mode:       "pipeline",
		ExitCode:   exitCode,
		Output:     capped.Shown,
		Overflowed: capped.Overflowed,
		Artifact:   artifact,
		TimedOut:   errors.Is(ctx.Err(), context.DeadlineExceeded),
		Steps:      results,
		RPCCalls:   srv.CallCount(),
		Duration:   time.Since(start),
	}, nil
}

func (r *Runner) runShell(ctx context.Context, srv *RPCServer, wsReal, homeReal, script string, red *redact.Redactor, start time.Time) (ExecResult, error) {
	if strings.TrimSpace(script) == "" {
		return ExecResult{}, fmt.Errorf("shell mode requires a non-empty script")
	}
	if len(script) > maxScriptBytes {
		return ExecResult{}, fmt.Errorf("code mode script exceeds %d-byte ceiling", maxScriptBytes)
	}

	// Gate outer shell script under POL-1..7 before spawning.
	pMode := r.cfg.Mode
	if !pMode.Valid() {
		pMode = policy.ModeAsk
	}
	dec := pMode.PermitCommand(r.cfg.Policy, policy.Action{Tool: "run_command", Command: script})
	if dec == policy.Deny || pMode == policy.ModePlan {
		return ExecResult{}, errs.New(errs.ReasonPolicyApprovalRequired,
			fmt.Sprintf("code mode shell script refused by policy (%s in %s mode)", dec, pMode), nil)
	}
	if dec != policy.Allow && !r.cfg.OuterApproved {
		return ExecResult{}, errs.New(errs.ReasonPolicyApprovalRequired,
			fmt.Sprintf("code mode shell script refused by policy (%s in %s mode)", dec, pMode), nil)
	}

	wrapped, err := wrapSandboxedCommand(wsReal, homeReal, srv.SocketDir(), srv.SocketPath(), r.cfg.Network, []string{"sh", "-c", script})
	if err != nil {
		return ExecResult{}, errs.New(errs.ReasonSandboxUnavailable, err.Error(), nil)
	}

	cmd := exec.Command(wrapped[0], wrapped[1:]...)
	cmd.Dir = wsReal
	cmd.Env = filteredChildEnv(homeReal, srv.SocketPath(), srv.Token())
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	buf := &limitedBuffer{limit: maxRawCaptureBytes}
	cmd.Stdout = buf
	cmd.Stderr = buf

	if err := cmd.Start(); err != nil {
		return ExecResult{}, fmt.Errorf("start sandboxed code mode script: %w", err)
	}

	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	var waitErr error
	timedOut := false
	select {
	case waitErr = <-done:
	case <-ctx.Done():
		timedOut = errors.Is(ctx.Err(), context.DeadlineExceeded)
		// Process-group termination: SIGTERM followed by hard SIGKILL so even
		// scripts trapping SIGTERM or spawning children leave zero orphans.
		pgid := cmd.Process.Pid
		_ = syscall.Kill(-pgid, syscall.SIGTERM)
		timer := time.NewTimer(killGraceAfterTerm)
		select {
		case waitErr = <-done:
			timer.Stop()
		case <-timer.C:
			_ = syscall.Kill(-pgid, syscall.SIGKILL)
			waitErr = <-done
		}
	}

	exitCode := 0
	if waitErr != nil {
		var ee *exec.ExitError
		if errors.As(waitErr, &ee) {
			exitCode = ee.ExitCode()
		} else {
			exitCode = -1
		}
	}

	scrubbed := red.Redact(buf.String())
	capped, artifact := capAndSpill(scrubbed, "", r.cfg.ArtifactDir, red)
	return ExecResult{
		Mode:       "shell",
		ExitCode:   exitCode,
		Output:     capped.Shown,
		Overflowed: capped.Overflowed,
		Artifact:   artifact,
		TimedOut:   timedOut,
		RPCCalls:   srv.CallCount(),
		Duration:   time.Since(start),
	}, nil
}

// wrapSandboxedCommand builds the OS sandbox command for Code Mode, permitting
// outbound connection strictly to the single per-run 0600 Unix domain socket
// while keeping all other network, credential reads (SBX-3), and outside/guardrail
// writes (SBX-1/SBX-2) denied at the kernel level.
func wrapSandboxedCommand(wsReal, homeReal, sockDir, sockPath string, netPol sandbox.NetworkPolicy, argv []string) ([]string, error) {
	if len(argv) == 0 {
		return nil, fmt.Errorf("empty argv")
	}
	switch goruntime.GOOS {
	case "darwin":
		if _, err := exec.LookPath("sandbox-exec"); err != nil {
			return nil, fmt.Errorf("sandbox-exec not found: %w", err)
		}
		prof := sandbox.SeatbeltProfile(wsReal, homeReal, netPol)
		// Permit ONLY this run's exact 0600 Unix socket path (SBX-4 preserved).
		prof += fmt.Sprintf("(allow network-outbound (remote unix-socket (path-literal %q)))\n", sockPath)
		return append([]string{"sandbox-exec", "-p", prof}, argv...), nil

	case "linux":
		if _, err := exec.LookPath("bwrap"); err != nil {
			return nil, fmt.Errorf("bwrap not found: %w", err)
		}
		bwrap := sandbox.BwrapArgs(wsReal, homeReal, netPol)
		// Bind only the 0700 per-run socket directory inside the container.
		out := make([]string, 0, len(bwrap)+3+len(argv))
		inserted := false
		for i := 0; i < len(bwrap); i++ {
			if !inserted && bwrap[i] == "--chdir" {
				out = append(out, "--bind", sockDir, sockDir)
				inserted = true
			}
			out = append(out, bwrap[i])
		}
		if !inserted {
			out = append(out, "--bind", sockDir, sockDir)
		}
		return append(out, argv...), nil

	default:
		return nil, fmt.Errorf("OS sandbox unsupported on %s", goruntime.GOOS)
	}
}

// filteredChildEnv constructs a minimal allowlisted environment for the
// sandboxed script, stripping all Gravity/provider API keys and secrets.
func filteredChildEnv(homeReal, sockPath, token string) []string {
	allow := make(map[string]bool, len(shell.DefaultEnvAllow))
	for _, k := range shell.DefaultEnvAllow {
		allow[k] = true
	}
	var out []string
	for _, kv := range os.Environ() {
		k, _, ok := strings.Cut(kv, "=")
		if !ok || !allow[k] {
			continue
		}
		if k == "HOME" && homeReal != "" {
			continue
		}
		out = append(out, kv)
	}
	if homeReal != "" {
		out = append(out, "HOME="+homeReal)
	}
	out = append(out,
		"GRAVITY_CODEMODE_SOCK="+sockPath,
		"GRAVITY_CODEMODE_TOKEN="+token,
	)
	return out
}

// ExecuteToolArgs parses raw Gemini tool call arguments for `code_mode_exec`
// and runs them, returning (output, isError, artifactPath).
func (r *Runner) ExecuteToolArgs(ctx context.Context, args map[string]any) (string, bool, string) {
	raw, err := json.Marshal(args)
	if err != nil {
		return fmt.Sprintf("invalid code_mode_exec arguments: %v", err), true, ""
	}
	var req ExecRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return fmt.Sprintf("parse code_mode_exec arguments: %v", err), true, ""
	}
	res, err := r.Run(ctx, req)
	if err != nil {
		return err.Error(), true, ""
	}
	out := res.Output
	if res.TimedOut {
		if out != "" {
			out += "\n"
		}
		out += "[code_mode_exec timed out; process group terminated]"
		return out, true, res.Artifact
	}
	return out, res.ExitCode != 0, res.Artifact
}

func expandStepArgs(args map[string]any, outputs map[string]string) map[string]any {
	if len(args) == 0 || len(outputs) == 0 {
		return args
	}
	out := make(map[string]any, len(args))
	for k, v := range args {
		if s, ok := v.(string); ok {
			out[k] = expandPlaceholders(s, outputs)
		} else {
			out[k] = v
		}
	}
	return out
}

func expandPlaceholders(s string, outputs map[string]string) string {
	if !strings.Contains(s, "{{") || len(outputs) == 0 {
		return s
	}
	ids := make([]string, 0, len(outputs))
	for id := range outputs {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	// Single-pass replacement prevents secondary template injection (e.g. step 1
	// returning literal "{{step2.output}}") and guarantees deterministic order.
	oldnew := make([]string, 0, len(ids)*2)
	for _, id := range ids {
		val := truncateUTF8(outputs[id], maxPlaceholderBytes)
		oldnew = append(oldnew, "{{"+id+".output}}", val)
	}
	return strings.NewReplacer(oldnew...).Replace(s)
}

func truncateUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	n := maxBytes
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

type limitedBuffer struct {
	mu    sync.Mutex
	buf   bytes.Buffer
	limit int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	rem := b.limit - b.buf.Len()
	if rem > 0 {
		if len(p) <= rem {
			_, _ = b.buf.Write(p)
		} else {
			_, _ = b.buf.Write(p[:rem])
		}
	}
	return len(p), nil
}

func (b *limitedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}
