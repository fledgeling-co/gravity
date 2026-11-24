package runtime

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"encoding/json"

	"github.com/lprhodes/gravity/internal/config"
	"github.com/lprhodes/gravity/internal/ctx"
	"github.com/lprhodes/gravity/internal/diag"
	"github.com/lprhodes/gravity/internal/edit"
	"github.com/lprhodes/gravity/internal/ext"
	"github.com/lprhodes/gravity/internal/loop"
	"github.com/lprhodes/gravity/internal/model"
	"github.com/lprhodes/gravity/internal/outcome"
	"github.com/lprhodes/gravity/internal/plan"
	"github.com/lprhodes/gravity/internal/policy"
	"github.com/lprhodes/gravity/internal/sandbox"
	"github.com/lprhodes/gravity/internal/session"
	"github.com/lprhodes/gravity/internal/shell"
	"github.com/lprhodes/gravity/internal/untrusted"
	"github.com/lprhodes/gravity/internal/workspace"
)

// Loop drives a turn (PRD §7, LOOP-2): assemble context → call the model
// (streaming) → validate and dispatch tool calls → record observations → decide
// whether to continue. It consults the pure decision logic in internal/loop and
// executes tools through the Executor. The model seam is the injected Transport,
// so the loop runs against a scripted fake (ENG-3) and live Gemini with the same
// code.
type Loop struct {
	Transport model.Transport
	Exec      *Executor
	System    string           // the assembled system instruction (PROMPT-1), stable across turns
	Model     string           // the model id
	Budget    loop.Budget      // run bounds (LOOP-4)
	Session   *session.Session // optional; records the run (SESS-1), nil to skip

	// Delegate handles a `delegate` tool call by running a subagent (AGENT-1); nil
	// means delegation is not enabled and a delegate call is refused.
	Delegate func(ctx context.Context, kind, prompt string) (string, error)
	// OnText receives streamed model text as it arrives (for the TUI / headless
	// printer); nil discards it.
	OnText func(string)
	// OnTool receives each tool call's name and whether it succeeded, for the TUI
	// receipt line; nil discards it.
	OnTool func(name string, ok bool)
	// Mode is the permission mode every tool call is gated against (§12.2). Unset
	// is treated as ask, the safe default.
	Mode PermissionMode
	// Approve is asked before a call that needs approval (interactive). nil means no
	// one can approve (headless): such a call ends the run as needs_approval.
	Approve func(call model.FunctionCall) bool
	// Failover handles a model-call error (AUTH-11/13). It returns a replacement
	// transport to retry with (advancing to the next account within the SAME
	// backend) on a retryable refusal such as rate-limit or quota; a non-empty
	// terminal reason to end the run without swapping backend; or neither to end
	// as a plain error. nil means no failover: any model error ends the run.
	Failover func(err error) (next model.Transport, terminalReason string)
	// Hooks are the lifecycle hooks run around tool calls and at stop (EXT-9); nil
	// or empty means none, so hooks are entirely opt-in.
	Hooks *ext.Hooks
	// SessionID identifies the run in hook inputs.
	SessionID string
	// Instructions is the assembled GEMINI.md/CLAUDE.md/AGENTS.md content for this
	// workspace (CTX-7), placed in the first user turn before the prompt (CTX-1).
	Instructions string
	// Limiter caps concurrent in-flight model calls across the loop, subagents and
	// helper models (MODEL-13); nil is unlimited. It is shared across the run tree.
	Limiter *model.Limiter
	// Policy is the merged allow/deny policy consulted in the gate (POL-1/2); the
	// zero value matches nothing, so mode-only gating applies.
	Policy policy.Policy
	// ViewBudget is the working-view token budget that triggers compaction (CTX-4);
	// 0 uses ctx.DefaultViewBudgetTokens.
	ViewBudget int
	// EnvSnapshot is the turn-0 environment snapshot (LOOP-7) placed in the first
	// user turn; "" omits it. The cmd layer computes it from EnvSnapshotCommand.
	EnvSnapshot string
	// History is the prior conversation (user turns, model replies and tool
	// results) for a multi-turn session (SESS-1). Run seeds the request from it and
	// writes the full exchange back, so a reusing caller — the TUI — continues the
	// conversation across prompts rather than starting blank each time. Empty for a
	// one-shot headless run.
	History []model.Content
	// Logger is the structured diagnostic log (LOG-1); nil disables logging. The
	// loop logs the run's start and outcome and each model request's shape (never
	// its content), all redacted by the logger (LOG-2).
	Logger *diag.Logger
	// Thinking is the per-request reasoning effort (MODEL-5); "" leaves the model's
	// own default in place and sends no thinking config.
	Thinking model.ThinkingLevel
	// OnToolStart is called when a tool call passes the gate and is about to run,
	// so a renderer can show it in flight; nil ignores it.
	OnToolStart func(call model.FunctionCall)
	// OnToolResult receives each tool call with its result and how long it took —
	// including a call the gate denied or a hook blocked — so a renderer can show
	// the result size and expand the output (TUI-8); nil ignores it.
	OnToolResult func(call model.FunctionCall, res ToolResult, dur time.Duration)
	// OnUsage receives each model call's token usage, for the context and cost
	// shelves (TUI-7); nil ignores it.
	OnUsage func(u model.Usage)

	gate  loop.Gate
	spent loop.Spent
	calls []loop.Call // for loop detection (LOOP-5)
	usage model.Usage // accumulated token usage across the run (reported in Result)
}

// Result is the outcome of a run plus what it accumulated.
type Result struct {
	Outcome outcome.Outcome
	Reason  string      // a blocker or error detail, when the outcome carries one
	Text    string      // the model's final reply text
	Usage   model.Usage // accumulated token usage
	Turns   int
	// Err is the structured error behind an error outcome, when there is one, so
	// a renderer can show what happened, what to do and the reason code (ERR-4).
	// It is context.Canceled when the run was interrupted.
	Err error
}

// verificationCommands names a run_command invocation that counts as verification
// for the completion gate (LOOP-6): a build, test or type-check.
// IsVerification reports whether a command counts as verification for the
// completion gate (LOOP-6): a build, test or type-check.
func IsVerification(command string) bool { return isVerification(command) }

func isVerification(command string) bool {
	c := strings.ToLower(command)
	for _, v := range []string{"test", "build", "vet", "lint", "typecheck", "tsc", "go test", "pytest", "make"} {
		if strings.Contains(c, v) {
			return true
		}
	}
	return false
}

// Run executes the agent loop for one user prompt and returns the outcome
// (§7.2). It stops when the model replies without a tool call (the task is
// reported done), when a budget is hit, when a loop is detected, or on an error.
func (l *Loop) Run(ctx context.Context, userPrompt string) (Result, error) {
	var userParts []model.Part
	if len(l.History) == 0 {
		// First turn only: the instructions and environment snapshot sit once at the
		// head of the conversation (CTX-1/CTX-7, LOOP-7), not repeated every turn.
		if strings.TrimSpace(l.Instructions) != "" {
			userParts = append(userParts, model.Part{Text: l.Instructions})
		}
		if strings.TrimSpace(l.EnvSnapshot) != "" {
			userParts = append(userParts, model.Part{Text: "<environment>\n" + l.EnvSnapshot + "\n</environment>"})
		}
	}
	userParts = append(userParts, model.Part{Text: "<user_request>\n" + userPrompt + "\n</user_request>"})
	contents := append(append([]model.Content{}, l.History...), model.Content{Role: model.RoleUser, Parts: userParts})
	// Persist the whole exchange back as history so the next prompt continues it (SESS-1).
	defer func() { l.History = contents }()
	l.record(session.EventUserTurn, map[string]any{"text": userPrompt})
	if l.Logger != nil {
		l.Logger.Info("run start", map[string]string{"model": l.Model, "mode": string(l.Mode), "prompt_bytes": fmt.Sprintf("%d", len(userPrompt))})
	}

	var finalText string
	autoContinues := 0 // LOOP-3 auto-continuations used, bounded by MaxAutoContinuations
	for {
		if l.Budget.MaxTurns > 0 && l.spent.Turns >= l.Budget.MaxTurns {
			return l.end(outcome.BudgetExhausted, "turns", finalText), nil
		}
		l.spent.Turns++

		// Keep the working view under budget (CTX-3/4/5): mask old tool observations
		// to placeholders, then compact the middle of the transcript when it would
		// still exceed the budget, keeping the first turn and the most recent portion
		// verbatim.
		if masked := maskOldObservations(contents); masked > 0 {
			l.record(session.EventCompaction, map[string]any{"masked": masked})
		}
		if compacted, did := compactIfNeeded(contents, l.ViewBudget); did {
			contents = compacted
			l.record(session.EventCompaction, map[string]any{"turns": len(contents)})
		}

		req := model.Request{Model: l.Model, System: l.System, Contents: contents, Config: model.GenerationConfig{Thinking: l.Thinking}}
		modelParts, text, usage, err := l.callModel(ctx, req)
		if err != nil {
			if l.Failover != nil {
				next, terminal := l.Failover(err)
				if terminal != "" {
					return l.end(outcome.Error, terminal, finalText), nil
				}
				if next != nil {
					l.Transport = next // advance to the next account and retry this turn
					l.spent.Turns--
					l.record(session.EventUsage, map[string]any{"failover": true})
					continue
				}
			}
			res := l.end(outcome.Error, err.Error(), finalText)
			res.Err = err
			return res, nil
		}
		l.spent.Tokens += usage.Total()
		l.usage = l.usage.Add(usage)
		if text != "" {
			finalText = text
		}
		if err := model.ValidateSignatures(modelParts); err != nil {
			return l.end(outcome.Error, err.Error(), finalText), nil
		}
		// Only data-bearing parts may be echoed back: Gemini rejects a part with no
		// text, call or response (an empty or thought-only part the stream may
		// include). The signature rides on the call part, which is kept.
		contents = append(contents, model.Content{Role: model.RoleModel, Parts: dataBearingParts(modelParts)})

		calls := functionCalls(modelParts)
		if len(calls) == 0 {
			// No tool call: consult the deterministic next-speaker (LOOP-3). If the
			// model ended by asking the user a question, control returns to the user.
			// Otherwise, while the completion gate is unsatisfied and auto-continues
			// remain, nudge the model to continue rather than stopping prematurely;
			// the fast-model ambiguous stage is off by default.
			speaker := loop.DeterministicNextSpeaker(false, text, endsWithQuestion(text))
			if speaker != loop.SpeakerUser && !l.gate.Verified() && autoContinues < loop.MaxAutoContinuations {
				autoContinues++
				contents = append(contents, model.Content{Role: model.RoleUser, Parts: []model.Part{{Text: "<system_note>Continue. If the task is complete and a verification command has passed since your last edit, say so and stop. Otherwise take the next step.</system_note>"}}})
				l.record(session.EventUserTurn, map[string]any{"auto_continue": autoContinues})
				continue
			}
			// The completion gate decides done vs done_unverified (LOOP-6).
			if l.gate.Verified() {
				return l.end(outcome.Done, "", finalText), nil
			}
			return l.end(outcome.DoneUnverified, "", finalText), nil
		}

		// Loop detection (LOOP-5): identical consecutive tool calls (a), or the model
		// emitting the same text chunk over and over (b).
		for _, c := range calls {
			l.calls = append(l.calls, loop.Call{Tool: c.Name, Args: fmt.Sprint(c.Args)})
		}
		if loop.IdenticalCalls(l.calls, 5) {
			return l.end(outcome.Stalled, "five identical tool calls", finalText), nil
		}
		if loop.RepeatedChunk(text, 120, 3) {
			return l.end(outcome.Stalled, "the model repeated the same output", finalText), nil
		}

		// Dispatch: read-only calls may run together, writes in order (LOOP-2).
		responses, needs := l.dispatch(ctx, calls)
		if needs != "" {
			// A call needed approval and none was available (headless): stop with the
			// exact action rather than executing it (§7.2, §12.2).
			return l.end(outcome.NeedsApproval, needs, finalText), nil
		}
		contents = append(contents, model.Content{Role: model.RoleUser, Parts: responses})

		if l.Budget.MaxTokens > 0 && l.spent.Tokens >= l.Budget.MaxTokens {
			return l.end(outcome.BudgetExhausted, "tokens", finalText), nil
		}
	}
}

// callModel streams one model response, accumulating parts, text and usage.
func (l *Loop) callModel(ctx context.Context, req model.Request) (parts []model.Part, text string, usage model.Usage, err error) {
	if l.Logger != nil {
		// The request's shape only — never its content (LOG-1).
		l.Logger.Debug("model request", map[string]string{"model": req.Model, "contents": fmt.Sprintf("%d", len(req.Contents))})
	}
	// Concurrency cap across the main loop, subagents and helper models (MODEL-13):
	// a wide fan-out waits for a slot rather than bursting past the account's limit.
	if l.Limiter != nil {
		if aerr := l.Limiter.Acquire(ctx); aerr != nil {
			return nil, "", usage, aerr
		}
		defer l.Limiter.Release()
	}
	ch, err := l.Transport.Stream(ctx, req)
	if err != nil {
		return nil, "", usage, err
	}
	var sb strings.Builder
	for ev := range ch {
		if ev.Err != nil {
			return nil, "", usage, ev.Err
		}
		for _, p := range ev.Parts {
			parts = append(parts, p)
			if p.Text != "" && !p.Thought {
				sb.WriteString(p.Text)
				if l.OnText != nil {
					l.OnText(p.Text)
				}
			}
		}
		if ev.Usage != nil {
			usage = usage.Add(*ev.Usage)
		}
	}
	// A stream cut off by cancellation ends without an error event; report the
	// interruption rather than treating the partial reply as a finished turn.
	if cerr := ctx.Err(); cerr != nil {
		return nil, "", usage, cerr
	}
	text = sb.String()
	if text != "" {
		l.record(session.EventModelDelta, map[string]any{"text": text})
	}
	if usage.Total() > 0 {
		l.record(session.EventUsage, map[string]any{"input": usage.InputTokens, "output": usage.OutputTokens, "cached": usage.CachedInputTokens})
		if l.OnUsage != nil {
			l.OnUsage(usage)
		}
	}
	return parts, text, usage, nil
}

// dispatch executes a turn's tool calls and returns their functionResponse parts,
// in the order the calls were emitted (LOOP-2: results return together, in
// order). Read-only calls could run concurrently; this runs them in order, which
// is a correct subset of the contract, and records each observation.
func (l *Loop) dispatch(ctx context.Context, calls []model.FunctionCall) ([]model.Part, string) {
	var responses []model.Part
	for _, c := range calls {
		l.record(session.EventToolCall, map[string]any{"name": c.Name, "args": c.Args})

		// Permission gate (§12.2) + policy (POL): never execute a call the mode or a
		// policy rule forbids; a deterministically destructive command needs approval
		// in every mode (POL-4).
		switch l.gateCall(c) {
		case Deny:
			res := ToolResult{Output: c.Name + " is not allowed in " + string(l.effectiveMode()) + " mode", IsError: true}
			if l.OnToolResult != nil {
				l.OnToolResult(c, res, 0)
			}
			responses = append(responses, l.responsePart(c, res))
			continue
		case NeedsApproval:
			if l.Approve == nil || !l.Approve(c) {
				cmd, _ := c.Args["command"].(string)
				suggest := policy.SuggestRule(policy.Action{Tool: c.Name, Command: cmd, Path: argString(c.Args, "path")})
				return nil, "approval required for " + c.Name + " " + summarizeArgs(c.Args) +
					" (permission mode " + string(l.effectiveMode()) + "). To allow it, add a policy rule: " + suggest.Describe()
			}
		}

		// pre_tool hook (EXT-9): a blocking hook skips the call and tells the model why.
		if l.Hooks != nil && l.Hooks.Any() {
			argsJSON, _ := json.Marshal(c.Args)
			d := l.Hooks.Run(ctx, ext.PreTool, ext.HookInput{
				Event: ext.PreTool, SessionID: l.SessionID, Turn: l.spent.Turns, Tool: c.Name, Args: argsJSON})
			if d.Blocked {
				res := ToolResult{Output: "blocked by a pre_tool hook: " + d.Output, IsError: true}
				if l.OnToolResult != nil {
					l.OnToolResult(c, res, 0)
				}
				responses = append(responses, l.responsePart(c, res))
				continue
			}
		}

		if l.OnToolStart != nil {
			l.OnToolStart(c)
		}
		started := time.Now()
		var res ToolResult
		if c.Name == "delegate" {
			res = l.runDelegate(ctx, c.Args)
		} else {
			res = l.Exec.Execute(ctx, c)
			l.noteGate(c)
		}
		took := time.Since(started)

		// post_tool hook (EXT-9): observe the result; a block is surfaced to the model.
		if l.Hooks != nil && l.Hooks.Any() {
			d := l.Hooks.Run(ctx, ext.PostTool, ext.HookInput{
				Event: ext.PostTool, SessionID: l.SessionID, Turn: l.spent.Turns, Tool: c.Name})
			if d.Blocked {
				res = ToolResult{Output: "flagged by a post_tool hook: " + d.Output, IsError: true}
			}
		}

		// Tool output is untrusted: wrap it so it cannot forge framing (PROMPT-1).
		wrapped, werr := untrusted.Wrap("untrusted_context", res.Output)
		if werr != nil {
			wrapped = res.Output
		}
		l.record(session.EventToolResult, map[string]any{"name": c.Name, "ok": !res.IsError, "bytes": len(res.Output)})
		if l.OnTool != nil {
			l.OnTool(c.Name, !res.IsError)
		}
		if l.OnToolResult != nil {
			l.OnToolResult(c, res, took)
		}
		responses = append(responses, model.Part{FunctionResponse: &model.FunctionResponse{
			Name:     c.Name,
			Response: map[string]any{"output": wrapped, "is_error": res.IsError},
		}})
	}
	return responses, ""
}

// responsePart builds a functionResponse part for a result, wrapping the output
// as untrusted (PROMPT-1). Used for a denied call, which is answered but not run.
func (l *Loop) responsePart(c model.FunctionCall, res ToolResult) model.Part {
	wrapped, err := untrusted.Wrap("untrusted_context", res.Output)
	if err != nil {
		wrapped = res.Output
	}
	return model.Part{FunctionResponse: &model.FunctionResponse{
		Name:     c.Name,
		Response: map[string]any{"output": wrapped, "is_error": res.IsError},
	}}
}

func (l *Loop) effectiveMode() PermissionMode {
	if ValidMode(l.Mode) {
		return l.Mode
	}
	return ModeAsk
}

// summarizeArgs renders a call's key argument for the needs-approval reason, so
// a headless caller sees the exact action that was stopped.
func summarizeArgs(args map[string]any) string {
	for _, k := range []string{"command", "path"} {
		if v, ok := args[k].(string); ok && v != "" {
			if len(v) > 200 {
				v = v[:200] + "…"
			}
			return "(" + k + ": " + v + ")"
		}
	}
	return ""
}

// noteGate updates the completion gate (LOOP-6): an edit makes the run need a
// verification before it can finish done; a verification command clears it.
func (l *Loop) noteGate(c model.FunctionCall) {
	switch c.Name {
	case "edit", "write_to_file":
		l.gate.RecordEdit()
	case "run_command":
		if cmd, _ := c.Args["command"].(string); isVerification(cmd) {
			l.gate.RecordVerification()
		}
	}
}

func (l *Loop) runDelegate(ctx context.Context, args map[string]any) ToolResult {
	if l.Delegate == nil {
		return ToolResult{Output: "delegation is not enabled for this run", IsError: true}
	}
	kind, _ := args["kind"].(string)
	prompt, _ := args["prompt"].(string)
	out, err := l.Delegate(ctx, kind, prompt)
	if err != nil {
		return ToolResult{Output: err.Error(), IsError: true}
	}
	return ToolResult{Output: out}
}

func (l *Loop) end(o outcome.Outcome, reason, text string) Result {
	l.record(session.EventOutcome, map[string]any{"outcome": string(o), "reason": reason})
	if l.Logger != nil {
		l.Logger.Info("run outcome", map[string]string{"outcome": string(o), "reason": reason, "turns": fmt.Sprintf("%d", l.spent.Turns)})
	}
	return Result{Outcome: o, Reason: reason, Text: text, Turns: l.spent.Turns, Usage: l.usage}
}

func (l *Loop) record(t session.EventType, data map[string]any) {
	if l.Session == nil {
		return
	}
	_ = l.Session.Append(session.Event{Type: t, Turn: l.spent.Turns, Data: data})
}

func functionCalls(parts []model.Part) []model.FunctionCall {
	var calls []model.FunctionCall
	for _, p := range parts {
		if p.IsCall() {
			calls = append(calls, *p.FunctionCall)
		}
	}
	return calls
}

// AssembleLoop builds a ready-to-run loop over a workspace root with the given
// transport (§5.3). It wires the workspace, edit engine, shell runner, job
// manager, plan and executor, and the assembled system instruction. The caller
// chooses the transport (real or fake) and the model id.
func AssembleLoop(root string, transport model.Transport, systemInstruction, modelID string, budget loop.Budget) (*Loop, error) {
	ws, err := workspace.New(root)
	if err != nil {
		return nil, err
	}
	run := shell.New()
	home, _ := os.UserHomeDir()
	exec := &Executor{
		WS:      ws,
		Edit:    edit.NewEngine(ws, edit.NewTracker()),
		Shell:   run,
		Jobs:    shell.NewJobManager(run),
		Plan:    &plan.Plan{},
		Ignore:  workspace.NewIgnorer(".git/", "node_modules/", ".gravity/"),
		Sandbox: DetectSandbox(),
		Home:    home,
	}
	cfgDir := config.ConfigDir()
	global, project := ctx.DiscoverInstructions(home, cfgDir, root)
	return &Loop{
		Transport:    transport,
		Exec:         exec,
		System:       systemInstruction,
		Model:        modelID,
		Budget:       budget,
		Instructions: ctx.AssembleInstructions(global, "", project),
	}, nil
}

// dataBearingParts keeps only parts the model API will accept back: a function
// call, a function response, or non-empty text. An empty or thought-only part is
// dropped, because Gemini requires every part to carry one data field.
func dataBearingParts(parts []model.Part) []model.Part {
	out := parts[:0:0]
	for _, p := range parts {
		if p.IsCall() || p.IsResult() || p.Text != "" {
			out = append(out, p)
		}
	}
	return out
}

// DetectSandbox picks the OS sandbox commands run under (SBX-1, SBX-5): the full
// sandbox when bubblewrap (Linux) or sandbox-exec (macOS) is present. With
// neither it returns StateNone, and the permission gate still decides whether a
// command runs at all.
func DetectSandbox() sandbox.State {
	for _, tool := range []string{"bwrap", "sandbox-exec"} {
		if _, err := exec.LookPath(tool); err == nil {
			out, _ := sandbox.Decide(sandbox.Availability{Full: true}, sandbox.Flags{})
			return out.State
		}
	}
	return sandbox.StateNone
}

// endsWithQuestion reports whether the model's reply ends by asking the user a
// question (LOOP-3): the last non-empty line ends with a question mark.
func endsWithQuestion(text string) bool {
	t := strings.TrimSpace(text)
	if t == "" {
		return false
	}
	lines := strings.Split(t, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if l := strings.TrimSpace(lines[i]); l != "" {
			return strings.HasSuffix(l, "?")
		}
	}
	return false
}

// gateCall combines the permission-mode gate (§12.2) with policy (POL): an
// explicit policy rule can deny or pre-approve an action (deny wins, POL-1/2), and
// a deterministically destructive run_command needs approval in every mode, even
// auto (POL-4), so a recursive delete or a force-push never runs unseen.
func (l *Loop) gateCall(c model.FunctionCall) Verdict {
	base := Gate(l.Mode, c.Name)
	cmd, _ := c.Args["command"].(string)
	// Policy rules, when a policy is loaded: an explicit Deny wins over everything;
	// an explicit Allow lifts an approval the mode would otherwise require.
	act := policy.Action{Tool: c.Name, Command: cmd, Path: argString(c.Args, "path")}
	if dec, ok := l.Policy.Evaluate(act); ok {
		switch dec {
		case policy.Deny:
			return Deny
		case policy.Allow:
			if base == NeedsApproval {
				base = Allow
			}
		}
	}
	// POL-4: a destructive command needs approval in every mode.
	if c.Name == "run_command" && cmd != "" {
		if destructive, _ := policy.IsDestructive(cmd); destructive && base == Allow {
			return NeedsApproval
		}
	}
	return base
}
