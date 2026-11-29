package runtime

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"encoding/json"

	"github.com/fledgeling-co/gravity/internal/account"
	"github.com/fledgeling-co/gravity/internal/codemode"
	"github.com/fledgeling-co/gravity/internal/config"
	gctx "github.com/fledgeling-co/gravity/internal/ctx"
	"github.com/fledgeling-co/gravity/internal/diag"
	"github.com/fledgeling-co/gravity/internal/edit"
	"github.com/fledgeling-co/gravity/internal/errs"
	"github.com/fledgeling-co/gravity/internal/ext"
	"github.com/fledgeling-co/gravity/internal/loop"
	"github.com/fledgeling-co/gravity/internal/model"
	"github.com/fledgeling-co/gravity/internal/outcome"
	"github.com/fledgeling-co/gravity/internal/plan"
	"github.com/fledgeling-co/gravity/internal/policy"
	"github.com/fledgeling-co/gravity/internal/sandbox"
	"github.com/fledgeling-co/gravity/internal/session"
	"github.com/fledgeling-co/gravity/internal/shell"
	"github.com/fledgeling-co/gravity/internal/tools"
	"github.com/fledgeling-co/gravity/internal/untrusted"
	"github.com/fledgeling-co/gravity/internal/workspace"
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
	// Reviewer is the structured POL-3 auto-mode reviewer consulted before
	// running commands that cross or run outside the sandbox in ModeAuto (or
	// every command when ReviewAll is true). When set, any transport or parse
	// error fails closed via policy.FailClosed() (Ask / needs_approval).
	Reviewer  func(ctx context.Context, call model.FunctionCall) (policy.Review, error)
	ReviewAll bool
	// ViewBudget is the working-view token budget that triggers compaction (CTX-4);
	// 0 uses ctx.DefaultViewBudgetTokens.
	ViewBudget int
	// CompactOpts configures auto-compaction thresholds and working-view budget
	// (`context.auto_compact`, `context.compact_threshold_pct`,
	// `context.working_view_tokens`, CTX-11). nil uses legacy ViewBudget.
	CompactOpts *gctx.CompactOptions
	// NestedInstructions discovers unseen nested GEMINI.md/AGENTS.md/CLAUDE.md
	// files as the agent reads or edits subdirectories and injects them strictly
	// into user-role turns without mutating System (CTX-1, CTX-10).
	NestedInstructions *gctx.NestedInstructionTracker
	// MemoryBlock is the bounded, redacted persistent-memory block placed in
	// user-turn 0 when `memory.enabled=true` (MEM-1, CTX-1).
	MemoryBlock string
	// AutoResume enables bounded cancellable rate-limit reset waiting when
	// `auth.auto_resume_on_reset=true` (MODEL-14).
	AutoResume *account.AutoResumeOptions
	// OnAutoResumeTick receives countdown updates while AutoResume is waiting.
	OnAutoResumeTick func(account.TickEvent)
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
	// OnTurnStart is called before each model call with the run's 1-based turn
	// number (CLI-6 turn_start); nil ignores it.
	OnTurnStart func(turn int)
	// OnToolCall receives every tool call the model makes, before the gate
	// decides it (CLI-6 tool_call); nil ignores it.
	OnToolCall func(call model.FunctionCall)
	// OnRetry is told each time a model call is retried after a retryable status,
	// so a renderer can say why the turn paused (MODEL-8); nil ignores it.
	OnRetry func(ev model.RetryEvent)
	// Price is the model's price, for the dollar budget (LOOP-4); nil when unknown,
	// and then a run with a dollar budget refuses to start rather than run unbounded.
	Price *model.Price
	// PhaseThinking is the thinking level per phase (LOOP-8); a phase absent from
	// it uses Thinking.
	PhaseThinking map[loop.Phase]model.ThinkingLevel
	// TimeSignals appends elapsed/total wall-clock to tool results when a
	// wall-clock budget is set (LOOP-9).
	TimeSignals bool
	// PromptHash is the hash of the system prompt version, recorded on every run
	// (PROMPT-6).
	PromptHash string
	// PendingUserParts carries validated non-text user parts (such as MM-1
	// inlineData PNG/JPEG/WebP/PDF attachments) attached to this turn's user
	// message without mutating the cached system prefix (CTX-1). Consumed once
	// by Run().
	PendingUserParts []model.Part

	gate        loop.Gate
	started     time.Time
	runTool     func(context.Context, model.FunctionCall) ToolResult // nil runs Exec.Execute; tests observe concurrency through it
	corrections int                                                  // LOOP-5 loop corrections sent this run
	spent       loop.Spent
	calls       []loop.Call // for loop detection (LOOP-5)
	usage       model.Usage // accumulated token usage across the run (reported in Result)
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

// IsVerification reports whether a command counts as verification for the
// completion gate (LOOP-6): an actual build, test, lint or type-check command,
// not an arbitrary shell command whose arguments happen to contain the word
// "test" (such as `echo running tests`).
func IsVerification(command string) bool { return isVerification(command) }

func isVerification(command string) bool {
	// Parse the command as a shell AST (the POL-7 walker) and inspect each real
	// command invocation's unquoted executable + subcommand words, so a quoted
	// argument such as `echo 'todo; go test ;'` is never mistaken for a
	// verification segment. Unparseable input verifies nothing (fail closed:
	// the completion gate stays open).
	an := policy.AnalyzeCompound(command)
	if !an.ParseOK {
		return false
	}
	for _, sub := range an.Commands {
		if segmentIsVerification(sub.RawArgv) || segmentIsVerification(sub.Argv) {
			return true
		}
	}
	return false
}

func segmentIsVerification(fields []string) bool {
	// Skip leading env assignments (FOO=bar) and common benign wrappers (env, time, timeout).
	i := 0
	for i < len(fields) {
		tok := fields[i]
		if strings.Contains(tok, "=") && !strings.HasPrefix(tok, "-") {
			i++
			continue
		}
		base := strings.ToLower(tok)
		if idx := strings.LastIndexByte(base, '/'); idx >= 0 {
			base = base[idx+1:]
		}
		if base == "env" || base == "time" || base == "nice" {
			i++
			continue
		}
		break
	}
	if i >= len(fields) {
		return false
	}
	cmd := strings.ToLower(fields[i])
	if idx := strings.LastIndexByte(cmd, '/'); idx >= 0 {
		cmd = cmd[idx+1:]
	}
	rest := fields[i+1:]
	sub := ""
	if len(rest) > 0 {
		sub = strings.ToLower(rest[0])
	}
	switch cmd {
	case "pytest", "jest", "vitest", "mocha", "rspec", "ctest", "tsc",
		"eslint", "golangci-lint", "staticcheck", "mypy", "ruff", "flake8", "pyright", "tsgo":
		return true
	case "make", "cmake":
		return true
	case "go":
		return sub == "test" || sub == "build" || sub == "vet"
	case "cargo":
		return sub == "test" || sub == "build" || sub == "check" || sub == "clippy"
	case "npm", "pnpm", "yarn", "bun":
		if sub == "test" || sub == "build" || sub == "lint" || sub == "typecheck" || sub == "check" || sub == "verify" {
			return true
		}
		if sub == "run" && len(rest) > 1 {
			s2 := strings.ToLower(rest[1])
			return s2 == "test" || s2 == "build" || s2 == "lint" || s2 == "typecheck" || s2 == "check" || s2 == "verify" ||
				strings.HasPrefix(s2, "test:") || strings.HasPrefix(s2, "verify:")
		}
	case "python", "python3":
		if sub == "-m" && len(rest) > 1 {
			mod := strings.ToLower(rest[1])
			return mod == "pytest" || mod == "unittest" || mod == "mypy" || mod == "ruff" || mod == "flake8"
		}
	case "mvn", "mvnw", "gradle", "gradlew":
		return sub == "test" || sub == "verify" || sub == "check" || sub == "compile" || sub == "build"
	case "dotnet", "swift", "zig", "bazel", "just":
		return sub == "test" || sub == "build" || sub == "check"
	case "npx":
		if sub != "" {
			return segmentIsVerification(rest)
		}
	}
	return false
}

// maxContinuationHops bounds how many times a reply cut off at the output limit
// is continued (MODEL-6).
const maxContinuationHops = 3

// Run executes the agent loop for one user prompt and returns the outcome
// (§7.2). It stops when the model replies without a tool call and nothing is
// left to continue, when a budget is hit, when a loop persists past one
// correction, or on an error.
func (l *Loop) Run(ctx context.Context, userPrompt string) (Result, error) {
	l.started = time.Now()
	l.spent = loop.Spent{}
	l.corrections = 0
	// Usage and loop-detection history are per run: a reused loop (TUI, steer
	// hops) must not report the previous run's tokens again (b3-008).
	l.usage = model.Usage{}
	l.calls = nil
	if l.Budget.MaxDollars > 0 && l.Price == nil {
		// An unpriced model cannot be held to a dollar budget; running anyway would
		// be an unenforced budget presented as an enforced one.
		return l.end(outcome.Error, "budget.dollars is set, but the price of "+l.Model+
			" is unknown, so the dollar budget cannot be enforced; unset budget.dollars or choose a priced model", ""), nil
	}
	if l.Budget.MaxWall > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, l.started.Add(l.Budget.MaxWall))
		defer cancel()
	}

	var userParts []model.Part
	if len(l.History) == 0 {
		// First turn only: the instructions, persistent memory, and environment
		// snapshot sit once at the head of the conversation (CTX-1/CTX-7, MEM-1,
		// LOOP-7), never mutating the cached system prefix.
		if strings.TrimSpace(l.Instructions) != "" {
			userParts = append(userParts, model.Part{Text: l.Instructions})
		}
		if strings.TrimSpace(l.MemoryBlock) != "" {
			userParts = append(userParts, model.Part{Text: l.MemoryBlock})
		}
		if strings.TrimSpace(l.EnvSnapshot) != "" {
			userParts = append(userParts, model.Part{Text: "<environment>\n" + l.EnvSnapshot + "\n</environment>"})
		}
	}
	userParts = append(userParts, model.Part{Text: "<user_request>\n" + userPrompt + "\n</user_request>"})
	if len(l.PendingUserParts) > 0 {
		userParts = append(userParts, l.PendingUserParts...)
		l.PendingUserParts = nil
	}
	contents := append(append([]model.Content{}, l.History...), model.Content{Role: model.RoleUser, Parts: userParts})
	// Persist the whole exchange back as history so the next prompt continues it (SESS-1).
	defer func() { l.History = contents }()
	l.record(session.EventUserTurn, map[string]any{"text": userPrompt, "model": l.Model, "prompt_hash": l.PromptHash,
		"sandbox": string(l.Exec.Sandbox)}) // SBX-5: the boundary is recorded on every run
	if l.Logger != nil {
		l.Logger.Info("run start", map[string]string{"model": l.Model, "mode": string(l.Mode),
			"prompt_bytes": fmt.Sprintf("%d", len(userPrompt)), "prompt_hash": l.PromptHash})
	}

	var finalText, carry, pendingTextSep string
	autoContinues := 0 // LOOP-3 auto-continuations used, bounded by MaxAutoContinuations
	hops := 0          // MODEL-6 continuation hops for a reply cut off at the output limit
	for {
		// Budgets (LOOP-4): turns, tokens, dollars and wall-clock, checked before
		// every model call.
		l.spent.Wall = time.Since(l.started)
		if name := l.Budget.Exceeded(l.spent); name != "" {
			return l.end(outcome.BudgetExhausted, name, finalText), nil
		}
		l.spent.Turns++
		if l.OnTurnStart != nil {
			l.OnTurnStart(l.spent.Turns)
		}

		// Keep the working view under budget (CTX-3/4/5): mask old tool observations
		// to placeholders, then compact the middle of the transcript when it would
		// still exceed the budget, keeping the first turn and the most recent portion
		// verbatim.
		if masked := maskOldObservations(contents); masked > 0 {
			l.record(session.EventCompaction, map[string]any{"masked": masked})
		}
		if l.CompactOpts != nil {
			if compacted, dropped := gctx.CompactWithOptions(contents, *l.CompactOpts, false); dropped > 0 {
				contents = compacted
				l.record(session.EventCompaction, map[string]any{"turns": len(contents), "dropped": dropped})
			}
		} else if compacted, did := compactIfNeeded(contents, l.ViewBudget); did {
			contents = compacted
			l.record(session.EventCompaction, map[string]any{"turns": len(contents)})
		}

		req := model.Request{Model: l.Model, System: l.System, Contents: contents,
			Config: model.GenerationConfig{Thinking: l.thinkingFor(len(contents))}}
		modelParts, text, finish, usage, err := l.callModel(ctx, req, pendingTextSep)
		if err != nil {
			if l.wallExpired(err) {
				return l.end(outcome.BudgetExhausted, "wall-clock", finalText), nil
			}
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
			if l.AutoResume != nil && l.AutoResume.Enabled {
				wres, werr := account.WaitForReset(ctx, err, *l.AutoResume, l.OnAutoResumeTick)
				if werr == nil && wres.Resumed {
					l.spent.Turns--
					l.record(session.EventModelRetry, map[string]any{
						"auto_resume": true,
						"waited_ms":   wres.Waited.Milliseconds(),
						"source":      wres.Source,
					})
					continue
				}
				if werr != nil {
					err = werr
				}
			}
			res := l.end(outcome.Error, err.Error(), finalText)
			res.Err = err
			return res, nil
		}
		pendingTextSep = ""
		l.spent.Tokens += usage.Total()
		if l.Price != nil {
			l.spent.Dollars += usage.Cost(*l.Price)
		}
		l.usage = l.usage.Add(usage)
		if text != "" {
			finalText = carry + text
		}
		if err := model.ValidateSignatures(modelParts); err != nil {
			return l.end(outcome.Error, err.Error(), finalText), nil
		}
		// Only data-bearing parts may be echoed back: Gemini rejects a part with no
		// text, call or response (an empty or thought-only part the stream may
		// include). Never append an empty model turn (parts: []), which Gemini rejects
		// with HTTP 400 on the next request.
		if kept := dataBearingParts(modelParts); len(kept) > 0 {
			contents = append(contents, model.Content{Role: model.RoleModel, Parts: kept})
		}

		calls := functionCalls(modelParts)
		if len(calls) == 0 {
			// A reply cut off at the output limit is continued, and the pieces are
			// joined, before anything decides the turn is over (MODEL-6).
			if isMaxTokensFinish(finish) {
				if hops < maxContinuationHops {
					hops++
					carry = finalText
					contents = append(contents, noteTurn("Your previous reply reached the output limit. Continue exactly where it stopped, without repeating anything."))
					l.record(session.EventUserTurn, map[string]any{"continuation_hop": hops})
					continue
				}
				return l.end(outcome.Error, fmt.Sprintf("model output truncated (%s) after %d continuation hops", finish, maxContinuationHops), finalText), nil
			}
			carry, hops = "", 0

			// Never treat an incomplete stream (no finish reason) or abnormal stop
			// (SAFETY, MALFORMED_FUNCTION_CALL, etc.) as a completed turn.
			if finish == "" {
				return l.end(outcome.Error, "model stream ended without a finish reason", finalText), nil
			}
			if isBlockedFinish(finish) {
				return l.end(outcome.Blocked, fmt.Sprintf("model stopped due to %s", finish), finalText), nil
			}
			if !isNormalFinish(finish) {
				return l.end(outcome.Error, fmt.Sprintf("model stopped with finish reason %s", finish), finalText), nil
			}

			// Who speaks next (LOOP-3). A question to the user returns control.
			// Otherwise an open plan item with no blocker named, or an edit not yet
			// verified (LOOP-6), earns a continuation, at most MaxAutoContinuations.
			if loop.DeterministicNextSpeaker(false, text, endsWithQuestion(text)) != loop.SpeakerUser {
				open := l.openPlanItems()
				var note string
				switch {
				case len(open) > 0 && !namesBlocker(text):
					note = "The plan still has open items:\n" + strings.Join(open, "\n") +
						"\nContinue with the next one, or say what blocks it."
				case !l.gate.Verified():
					note = "Continue. If the task is complete and a verification command has passed since your last edit, say so and stop. Otherwise take the next step."
				}
				if note != "" {
					if autoContinues < loop.MaxAutoContinuations {
						autoContinues++
						if text != "" {
							switch {
							case strings.HasSuffix(text, "\n\n"):
								pendingTextSep = ""
							case strings.HasSuffix(text, "\n"):
								pendingTextSep = "\n"
							default:
								pendingTextSep = "\n\n"
							}
						}
						contents = append(contents, noteTurn(note))
						l.record(session.EventUserTurn, map[string]any{"auto_continue": autoContinues})
						continue
					}
					if len(open) > 0 && !namesBlocker(text) {
						return l.end(outcome.Stalled, fmt.Sprintf("the plan still has %d open items after %d continuations",
							len(open), loop.MaxAutoContinuations), finalText), nil
					}
				}
			}
			// The completion gate decides done vs done_unverified (LOOP-6).
			if l.gate.Verified() {
				return l.end(outcome.Done, "", finalText), nil
			}
			return l.end(outcome.DoneUnverified, "", finalText), nil
		}

		// Loop detection (LOOP-5): five identical consecutive tool calls (a), or the
		// same 50-character chunk of model text ten times (b). The first detection
		// sends one correction naming the loop; a second ends the run as stalled.
		for _, c := range calls {
			l.calls = append(l.calls, loop.Call{Tool: c.Name, Args: fmt.Sprint(c.Args)})
		}
		var loopNote string
		switch {
		case loop.IdenticalCalls(l.calls, 5):
			loopNote = "five identical tool calls in a row (" + calls[len(calls)-1].Name + " with the same arguments)"
		case loop.RepeatedChunk(text, 50, 10):
			loopNote = "the same text repeated over and over in your reply"
		}
		if loopNote != "" {
			if l.corrections > 0 {
				contents = dropUnansweredCalls(contents)
				return l.end(outcome.Stalled, loopNote, finalText), nil
			}
			l.corrections++
			l.calls = nil // the correction resets the count
		}

		// Dispatch: consecutive read-only calls run together, writes in order (LOOP-2).
		responses, needs := l.dispatch(ctx, calls)
		if needs != "" {
			// A call needed approval and none was available (or the user declined):
			// strip the unanswered functionCall turn from history before returning
			// so the next prompt or /resume never resends an unpaired call to Gemini.
			contents = dropUnansweredCalls(contents)
			return l.end(outcome.NeedsApproval, needs, finalText), nil
		}
		// CTX-10: discover any unseen nested GEMINI.md/AGENTS.md/CLAUDE.md files
		// under subdirectories touched by this tool batch and inject them into the
		// user-role response turn (never mutating System, preserving CTX-1).
		if l.NestedInstructions != nil {
			if nested := l.discoverNestedForCalls(calls); nested != "" {
				responses = append(responses, gctx.NestedInstructionsPart(nested))
			}
		}
		// Per-turn notes go after the tool results, in the same turn, and stay
		// there, so the cached prefix keeps matching (CTX-8).
		if loopNote != "" {
			responses = append(responses, model.Part{Text: gctx.AppendSystemNote("You are in a loop: " + loopNote +
				". Stop repeating it. Try a different approach, or say what blocks you.")})
			l.record(session.EventUserTurn, map[string]any{"loop_correction": loopNote})
		}
		if l.TimeSignals && l.Budget.MaxWall > 0 {
			responses = append(responses, model.Part{Text: gctx.AppendSystemNote(loop.TimeSignal(time.Since(l.started), l.Budget.MaxWall))})
		}
		contents = append(contents, model.Content{Role: model.RoleUser, Parts: responses})
	}
}

// noteTurn is a user turn holding one system note (CTX-8), for a continuation
// when there are no tool results to append it to.
func noteTurn(note string) model.Content {
	return model.Content{Role: model.RoleUser, Parts: []model.Part{{Text: gctx.AppendSystemNote(note)}}}
}

// wallExpired reports whether err is the run's own wall-clock deadline firing.
func (l *Loop) wallExpired(err error) bool {
	return l.Budget.MaxWall > 0 && errors.Is(err, context.DeadlineExceeded) && time.Since(l.started) >= l.Budget.MaxWall
}

// thinkingFor picks the request's thinking level by phase (LOOP-8): plan for the
// run's first call or in plan mode, verify while an edit is unverified, act
// otherwise. A phase with no level configured uses the session's.
func (l *Loop) thinkingFor(contentCount int) model.ThinkingLevel {
	if len(l.PhaseThinking) == 0 {
		return l.Thinking
	}
	phase := loop.PhaseAct
	switch {
	case l.effectiveMode() == ModePlan || l.spent.Turns == 1:
		phase = loop.PhasePlan
	case !l.gate.Verified():
		phase = loop.PhaseVerify
	}
	if lvl, ok := l.PhaseThinking[phase]; ok && lvl != "" {
		return lvl
	}
	return l.Thinking
}

// openPlanItems lists the plan's unfinished items as "- title" lines (LOOP-3).
func (l *Loop) openPlanItems() []string {
	if l.Exec == nil || l.Exec.Plan == nil {
		return nil
	}
	var out []string
	for _, it := range l.Exec.Plan.OpenItems() {
		out = append(out, "- "+it.Text)
	}
	return out
}

// namesBlocker reports whether a reply says what stops it (LOOP-3), so open
// plan items do not earn a continuation the model has already explained.
func namesBlocker(text string) bool {
	t := strings.ToLower(text)
	for _, w := range []string{"blocked", "blocker", "cannot proceed", "can't proceed", "unable to proceed",
		"cannot continue", "can't continue", "waiting on", "waiting for you", "need you to", "needs your"} {
		if strings.Contains(t, w) {
			return true
		}
	}
	return false
}

// textSeparationNeeded returns the minimal newline prefix needed to create a
// clean paragraph break between consecutive LOOP-3 auto-continuation replies
// without producing redundant blank lines.
func textSeparationNeeded(pendingSep, nextChunk string) string {
	switch pendingSep {
	case "\n\n":
		if strings.HasPrefix(nextChunk, "\n\n") {
			return ""
		}
		if strings.HasPrefix(nextChunk, "\n") {
			return "\n"
		}
		return "\n\n"
	case "\n":
		if strings.HasPrefix(nextChunk, "\n") {
			return ""
		}
		return "\n"
	default:
		return ""
	}
}

// callModel streams one model response, accumulating parts, text and usage.
func (l *Loop) callModel(ctx context.Context, req model.Request, pendingSep string) (parts []model.Part, text, finish string, usage model.Usage, err error) {
	if l.Logger != nil {
		// The request's shape only — never its content (LOG-1).
		l.Logger.Debug("model request", map[string]string{"model": req.Model, "contents": fmt.Sprintf("%d", len(req.Contents))})
	}
	// Concurrency cap across the main loop, subagents and helper models (MODEL-13):
	// a wide fan-out waits for a slot rather than bursting past the account's limit.
	if l.Limiter != nil {
		if aerr := l.Limiter.Acquire(ctx); aerr != nil {
			return nil, "", "", usage, aerr
		}
		defer l.Limiter.Release()
	}
	// Each retry of this call is recorded as its own event (MODEL-8).
	ctx = model.WithRetryObserver(ctx, func(ev model.RetryEvent) {
		l.record(session.EventModelRetry, map[string]any{"attempt": ev.Attempt, "max": ev.Max, "status": ev.Status,
			"delay_ms": ev.Delay.Milliseconds(), "message": ev.Message})
		if l.Logger != nil {
			l.Logger.Warn("model call retried", map[string]string{"status": fmt.Sprintf("%d", ev.Status),
				"attempt": fmt.Sprintf("%d/%d", ev.Attempt, ev.Max), "delay": ev.Delay.String()})
		}
		if l.OnRetry != nil {
			l.OnRetry(ev)
		}
	})
	ch, err := l.Transport.Stream(ctx, req)
	if err != nil {
		return nil, "", "", usage, err
	}
	var sb strings.Builder
	for ev := range ch {
		if ev.Err != nil {
			return nil, "", "", usage, ev.Err
		}
		for _, p := range ev.Parts {
			parts = append(parts, p)
			if p.Text != "" && !p.Thought {
				sb.WriteString(p.Text)
				if l.OnText != nil {
					if pendingSep != "" {
						if sep := textSeparationNeeded(pendingSep, p.Text); sep != "" {
							l.OnText(sep)
						}
						pendingSep = ""
					}
					l.OnText(p.Text)
				}
			}
		}
		if ev.Usage != nil {
			usage = usage.Add(*ev.Usage)
		}
		if ev.FinishReason != "" {
			finish = ev.FinishReason
		}
	}
	// A stream cut off by cancellation ends without an error event; report the
	// interruption rather than treating the partial reply as a finished turn.
	if cerr := ctx.Err(); cerr != nil {
		return nil, "", "", usage, cerr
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
	return parts, text, finish, usage, nil
}

// readOnlyTools are the calls that only read the workspace, so consecutive ones
// in a response run concurrently (LOOP-2).
var readOnlyTools = map[string]bool{"view_file": true, "view_file_outline": true, "grep_search": true,
	"find_by_name": true, "list_dir": true, "tool_search": true, "lsp_query": true, "recall_memory": true}

// toolRun is one call moving through dispatch.
type toolRun struct {
	call model.FunctionCall
	res  ToolResult
	took time.Duration
	done bool // answered without running (denied, or blocked by a hook)
}

// dispatch executes a turn's tool calls and returns their functionResponse parts
// in the order the calls were emitted, after every call has finished (LOOP-2).
// Consecutive read-only calls run concurrently; anything that writes or runs a
// command runs alone, in order, so a read after a write sees the write.
func (l *Loop) dispatch(ctx context.Context, calls []model.FunctionCall) ([]model.Part, string) {
	var responses []model.Part
	for i := 0; i < len(calls); {
		j := i + 1
		if readOnlyTools[calls[i].Name] {
			for j < len(calls) && readOnlyTools[calls[j].Name] {
				j++
			}
		}
		group := make([]*toolRun, 0, j-i)
		for _, c := range calls[i:j] {
			tr := &toolRun{call: c}
			if needs := l.prepare(ctx, tr); needs != "" {
				return nil, needs
			}
			group = append(group, tr)
		}
		l.execute(ctx, group)
		for _, tr := range group {
			responses = append(responses, l.finish(ctx, tr))
		}
		i = j
	}
	return responses, ""
}

// prepare records a call and runs it through the permission gate, policy and
// the pre_tool hook. It returns a needs-approval reason when the call needs an
// approval no one can give; a denied or blocked call is answered, not run.
func (l *Loop) prepare(ctx context.Context, tr *toolRun) string {
	c := tr.call
	l.record(session.EventToolCall, map[string]any{"name": c.Name, "args": c.Args})
	if l.OnToolCall != nil {
		l.OnToolCall(c)
	}

	// Permission gate (§12.2) + policy (POL): never execute a call the mode or a
	// policy rule forbids; a deterministically destructive command needs approval
	// in every mode (POL-4). In auto mode, non-explicitly-allowed shell commands
	// also pass through the structured POL-3 reviewer when wired, failing closed
	// on any reviewer error.
	verdict := l.gateCall(c)
	reviewReason := ""
	if verdict == Allow && l.effectiveMode() == ModeAuto && l.Reviewer != nil && l.needsAutoReview(c) {
		rev, rerr := l.Reviewer(ctx, c)
		dec := policy.FailClosed()
		if rerr == nil {
			dec = rev.Decide()
			reviewReason = rev.Reasoning
		} else {
			reviewReason = "auto-mode reviewer unavailable: " + rerr.Error()
		}
		switch dec {
		case policy.Deny:
			verdict = Deny
		case policy.Ask:
			verdict = NeedsApproval
		}
	}
	switch verdict {
	case Deny:
		msg := c.Name + " is not allowed in " + string(l.effectiveMode()) + " mode"
		if reviewReason != "" {
			msg = "denied by auto-mode reviewer (POL-3): " + reviewReason
		}
		tr.res, tr.done = ToolResult{Output: msg, IsError: true}, true
		return ""
	case NeedsApproval:
		if l.Approve == nil || !l.Approve(c) {
			cmd, _ := c.Args["command"].(string)
			suggest := policy.SuggestRule(policy.Action{Tool: c.Name, Command: cmd, Path: argString(c.Args, "path")})
			detail := "permission mode " + string(l.effectiveMode())
			if reviewReason != "" {
				detail = "POL-3 reviewer: " + reviewReason
			}
			return "approval required for " + c.Name + " " + summarizeArgs(c.Args) +
				" (" + detail + "). To allow it, add a policy rule: " + suggest.Describe()
		}
	}

	// pre_tool hook (EXT-9): a blocking hook skips the call and tells the model why.
	if l.Hooks != nil && l.Hooks.Any() {
		if refusal := l.hookRefusal(); refusal != nil {
			// SBX-5: hooks are executables too; with no sandbox (and none waived)
			// they must not spawn unconfined, and a gate that cannot run fails closed.
			tr.res, tr.done = ToolResult{Output: "pre_tool hooks cannot run: " + refusal.Error(), IsError: true}, true
			return ""
		}
		argsJSON, _ := json.Marshal(c.Args)
		d := l.Hooks.Run(ctx, ext.PreTool, ext.HookInput{
			Event: ext.PreTool, SessionID: l.SessionID, Turn: l.spent.Turns, Tool: c.Name, Args: argsJSON})
		if d.Blocked {
			tr.res, tr.done = l.sanitizeResult(c.Name, ToolResult{Output: "blocked by a pre_tool hook: " + d.Output, IsError: true}), true
		}
	}
	return ""
}

// hookRefusal is the SBX-5 command refusal that also stops hook executables.
func (l *Loop) hookRefusal() error {
	if l.Exec != nil && l.Exec.CommandRefusal != nil {
		return l.Exec.CommandRefusal
	}
	return nil
}

// sanitizeResult applies the executor's one redaction path (WS-6, SEC-2) and the
// 32 KB output cap (TOOL-4) to a result produced outside Executor.Execute — hook
// messages and delegate output — so neither reaches the model or UI raw.
func (l *Loop) sanitizeResult(tool string, res ToolResult) ToolResult {
	if l.Exec == nil {
		c := tools.CapOutput(res.Output, tools.DefaultOutputCap)
		res.Output = c.Shown
		return res
	}
	if l.Exec.Redactor != nil {
		res.Output = l.Exec.Redactor.Redact(res.Output)
	}
	return l.Exec.capResult(tool, res)
}

// needsAutoReview reports whether an auto-mode call that the gate allowed must
// also pass the POL-3 reviewer: a run_command crossing (or running outside) the
// sandbox, or a code_mode_exec whose shell script, pipeline run_command steps,
// or (outside a full sandbox / with ReviewAll) script would. An explicit policy
// Allow for the exact command skips review, as before.
func (l *Loop) needsAutoReview(c model.FunctionCall) bool {
	switch c.Name {
	case "run_command":
		cmd, _ := c.Args["command"].(string)
		return l.commandNeedsReview(cmd, argString(c.Args, "path"))
	case codemode.ToolName:
		script, _ := c.Args["script"].(string)
		mode, _ := c.Args["mode"].(string)
		if strings.TrimSpace(script) != "" {
			if mode == "" || mode == "shell" {
				if l.commandNeedsReview(script, "") {
					return true
				}
			} else if l.ReviewAll || l.Exec == nil || l.Exec.Sandbox != sandbox.StateBwrap || containsCrossingSubstring(script) {
				return true
			}
		}
		for _, st := range codeModeSteps(c.Args) {
			if st.tool != "run_command" {
				continue
			}
			cmd, _ := st.args["command"].(string)
			if l.commandNeedsReview(cmd, argString(st.args, "path")) {
				return true
			}
		}
	}
	return false
}

func (l *Loop) commandNeedsReview(cmd, path string) bool {
	if dec, ok := l.Policy.EvaluateCompound(policy.Action{Tool: "run_command", Command: cmd, Path: path}); ok && dec == policy.Allow {
		return false
	}
	return ShouldReviewAutoCommand(l.Exec, l.ReviewAll, cmd)
}

type codeModeStep struct {
	tool string
	args map[string]any
}

// codeModeSteps decodes a code_mode_exec call's pipeline steps from either the
// JSON-decoded ([]any) or the programmatic ([]map[string]any) shape.
func codeModeSteps(args map[string]any) []codeModeStep {
	var maps []map[string]any
	switch s := args["steps"].(type) {
	case []any:
		for _, item := range s {
			if m, ok := item.(map[string]any); ok {
				maps = append(maps, m)
			}
		}
	case []map[string]any:
		maps = s
	}
	out := make([]codeModeStep, 0, len(maps))
	for _, m := range maps {
		name, _ := m["tool"].(string)
		a, _ := m["args"].(map[string]any)
		out = append(out, codeModeStep{tool: name, args: a})
	}
	return out
}

// attachCodeModeReviewer binds the POL-3 auto-mode reviewer into ctx for nested
// run_command calls issued over the Code Mode RPC bridge (b3-003).
func (l *Loop) attachCodeModeReviewer(ctx context.Context) context.Context {
	if l.effectiveMode() != ModeAuto || l.Reviewer == nil {
		return ctx
	}
	return codemode.WithCommandReviewer(ctx, func(rctx context.Context, command string) error {
		if !l.commandNeedsReview(command, "") {
			return nil
		}
		nestedCall := model.FunctionCall{
			Name: "run_command",
			Args: map[string]any{"command": command},
		}
		rev, rerr := l.Reviewer(rctx, nestedCall)
		dec := policy.FailClosed()
		if rerr == nil {
			dec = rev.Decide()
		}
		switch dec {
		case policy.Allow:
			return nil
		case policy.Deny:
			if strings.TrimSpace(rev.Reasoning) != "" {
				return fmt.Errorf("denied by POL-3 reviewer: %s", rev.Reasoning)
			}
			return errors.New("denied by POL-3 reviewer")
		default: // policy.Ask
			if l.Approve != nil && l.Approve(nestedCall) {
				return nil
			}
			if rerr != nil {
				return fmt.Errorf("auto-mode reviewer unavailable: %w", rerr)
			}
			if strings.TrimSpace(rev.Reasoning) != "" {
				return fmt.Errorf("approval required by POL-3 reviewer: %s", rev.Reasoning)
			}
			return errors.New("approval required by POL-3 reviewer")
		}
	})
}

// execute runs the group's runnable calls: one alone, several (all read-only)
// at once. Start callbacks fire in call order before any runs.
func (l *Loop) execute(ctx context.Context, group []*toolRun) {
	var runnable []*toolRun
	for _, tr := range group {
		if !tr.done {
			runnable = append(runnable, tr)
			if l.OnToolStart != nil {
				l.OnToolStart(tr.call)
			}
		}
	}
	run := func(tr *toolRun) {
		started := time.Now()
		callCtx := ctx
		if tr.call.Name == codemode.ToolName {
			callCtx = l.attachCodeModeReviewer(ctx)
		}
		switch {
		case tr.call.Name == "delegate":
			tr.res = l.sanitizeResult("delegate", l.runDelegate(callCtx, tr.call.Args))
		case l.runTool != nil:
			tr.res = l.runTool(callCtx, tr.call)
		default:
			tr.res = l.Exec.Execute(callCtx, tr.call)
		}
		tr.took = time.Since(started)
	}
	if len(runnable) == 1 {
		run(runnable[0])
		return
	}
	var wg sync.WaitGroup
	for _, tr := range runnable {
		wg.Add(1)
		go func(tr *toolRun) {
			defer wg.Done()
			run(tr)
		}(tr)
	}
	wg.Wait()
}

// finish runs the post_tool hook, updates the completion gate, records the
// observation, reports it, and returns the call's functionResponse part.
func (l *Loop) finish(ctx context.Context, tr *toolRun) model.Part {
	c := tr.call
	if !tr.done {
		// post_tool hook (EXT-9): observe the result; a block is surfaced to the model.
		if l.Hooks != nil && l.Hooks.Any() {
			if refusal := l.hookRefusal(); refusal != nil {
				tr.res = ToolResult{Output: "post_tool hooks cannot run: " + refusal.Error(), IsError: true}
			} else {
				d := l.Hooks.Run(ctx, ext.PostTool, ext.HookInput{
					Event: ext.PostTool, SessionID: l.SessionID, Turn: l.spent.Turns, Tool: c.Name})
				if d.Blocked {
					tr.res = l.sanitizeResult(c.Name, ToolResult{Output: "flagged by a post_tool hook: " + d.Output, IsError: true})
				}
			}
		}
		l.noteGate(c, tr.res)
		l.record(session.EventToolResult, map[string]any{"name": c.Name, "ok": !tr.res.IsError, "bytes": len(tr.res.Output)})
		if l.OnTool != nil {
			l.OnTool(c.Name, !tr.res.IsError)
		}
	}
	if l.OnToolResult != nil {
		l.OnToolResult(c, tr.res, tr.took)
	}
	return l.responsePart(c, tr.res)
}

// responsePart builds a functionResponse part for a result, wrapping the output
// as untrusted (PROMPT-1) and annotating provenance if suspicious hidden control
// or zero-width characters are present (SEC-3, excluding normal ANSI sequences).
func (l *Loop) responsePart(c model.FunctionCall, res ToolResult) model.Part {
	hidden := untrusted.HiddenCharCount(res.Output)
	wrapped, err := untrusted.Wrap("untrusted_context", res.Output)
	if err != nil {
		wrapped = res.Output
	}
	resp := map[string]any{"output": wrapped, "is_error": res.IsError}
	if hidden > 0 {
		resp["hidden_chars"] = hidden
		resp["output"] = fmt.Sprintf("[PROVENANCE: %d hidden control/zero-width characters detected in untrusted output]\n%s", hidden, wrapped)
	}
	return model.Part{FunctionResponse: &model.FunctionResponse{
		Name:     c.Name,
		Response: resp,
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

// dropUnansweredCalls removes any FunctionCall parts from the trailing model
// turn (dropping the turn entirely if no text remains) so an early exit before
// tool responses never leaves an unanswered functionCall in persisted history.
func dropUnansweredCalls(contents []model.Content) []model.Content {
	if len(contents) == 0 {
		return contents
	}
	last := contents[len(contents)-1]
	if last.Role != model.RoleModel {
		return contents
	}
	var kept []model.Part
	for _, p := range last.Parts {
		if !p.IsCall() {
			kept = append(kept, p)
		}
	}
	if len(kept) == 0 {
		return contents[:len(contents)-1]
	}
	out := append([]model.Content{}, contents[:len(contents)-1]...)
	return append(out, model.Content{Role: last.Role, Parts: kept})
}

// noteGate updates the completion gate (LOOP-6): a successful edit makes the
// run need verification before it can finish done; only a successful
// verification command clears it.
func (l *Loop) noteGate(c model.FunctionCall, res ToolResult) {
	if res.IsError {
		return
	}
	switch c.Name {
	case "edit", "write_to_file":
		l.gate.RecordEdit()
	case codemode.ToolName:
		// Code Mode can edit over RPC (edit / write_to_file) or write files
		// directly from its script, so a successful run needs verification unless
		// it was a pipeline of read-only steps only.
		if codeModeMayWrite(c.Args) {
			l.gate.RecordEdit()
		}
	case "run_command":
		if cmd, _ := c.Args["command"].(string); isVerification(cmd) {
			l.gate.RecordVerification()
		}
	}
}

func codeModeMayWrite(args map[string]any) bool {
	mode, _ := args["mode"].(string)
	if mode != "pipeline" {
		return true
	}
	steps := codeModeSteps(args)
	if len(steps) == 0 {
		return true
	}
	for _, st := range steps {
		if !readOnlyTools[st.tool] {
			return true
		}
	}
	return false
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
		WS:     ws,
		Edit:   edit.NewEngine(ws, edit.NewTracker()),
		Shell:  run,
		Jobs:   shell.NewJobManager(run),
		Plan:   &plan.Plan{},
		Ignore: workspace.NewIgnorer(".git/", "node_modules/", ".gravity/"),
		Home:   home,
	}
	exec.SetSandbox(DecideSandbox("auto")) // the caller re-decides with the user's sandbox.mode
	cfgDir := config.ConfigDir()
	global, project := gctx.DiscoverInstructions(home, cfgDir, root)
	nestedTracker, _ := gctx.NewNestedInstructionTracker(root)
	return &Loop{
		Transport:          transport,
		Exec:               exec,
		System:             systemInstruction,
		Model:              modelID,
		Budget:             budget,
		Instructions:       gctx.AssembleInstructions(global, "", project),
		NestedInstructions: nestedTracker,
	}, nil
}

// discoverNestedForCalls inspects paths touched by read/edit/LSP calls in a
// batch and returns formatted <directory_instructions> blocks for any unseen
// nested instruction files (CTX-10). Errors (e.g. outside-workspace paths) are
// ignored here because the tool executor already enforces containment.
func (l *Loop) discoverNestedForCalls(calls []model.FunctionCall) string {
	var blocks []string
	for _, c := range calls {
		switch c.Name {
		case "view_file", "view_file_outline", "edit", "write_to_file", "list_dir", "grep_search", "lsp_query":
			p := argString(c.Args, "path")
			if p == "" {
				continue
			}
			if formatted, err := l.NestedInstructions.DiscoverAndFormat(p); err == nil && formatted != "" {
				blocks = append(blocks, formatted)
			}
		}
	}
	return strings.Join(blocks, "\n\n")
}

// dataBearingParts keeps only parts the model API will accept back: a function
// call, a function response, or non-empty text. An empty or thought-only part is
// dropped, because Gemini requires every part to carry one data field.
func dataBearingParts(parts []model.Part) []model.Part {
	out := parts[:0:0]
	for _, p := range parts {
		if p.IsCall() || p.IsResult() || p.Text != "" || p.InlineData != nil {
			out = append(out, p)
		}
	}
	return out
}

func isMaxTokensFinish(reason string) bool {
	switch strings.ToUpper(strings.TrimSpace(reason)) {
	case "MAX_TOKENS", "LENGTH":
		return true
	}
	return false
}

func isNormalFinish(reason string) bool {
	switch strings.ToUpper(strings.TrimSpace(reason)) {
	case "STOP", "TOOL_CALLS":
		return true
	}
	return false
}

func isBlockedFinish(reason string) bool {
	switch strings.ToUpper(strings.TrimSpace(reason)) {
	case "SAFETY", "PROHIBITED_CONTENT", "BLOCKLIST", "SPII", "RECITATION", "IMAGE_SAFETY", "CONTENT_FILTER":
		return true
	}
	return false
}

// DetectSandbox picks the OS sandbox commands run under by detection alone
// (SBX-1): the full sandbox when bubblewrap (Linux) or sandbox-exec (macOS) is
// present, else StateNone. The run's real decision, with the user's setting and
// the refusal when there is no boundary, is DecideSandbox.
func DetectSandbox() sandbox.State {
	st, _ := DecideSandbox("auto")
	return st
}

// DecideSandbox applies sandbox.mode to what this machine offers (SBX-5). auto
// uses the best boundary available; none and host are the explicit, recorded
// overrides ("I accept no boundary", "an external one exists"); bwrap and
// partial demand at least that boundary. With no boundary and no override it
// fails closed: the returned refusal stops model commands from running at all,
// while read-only work continues. It never downgrades on detection.
func DecideSandbox(mode string) (sandbox.State, *errs.Error) {
	avail := sandbox.Availability{}
	for _, tool := range []string{"bwrap", "sandbox-exec"} {
		if _, err := exec.LookPath(tool); err == nil {
			avail.Full = true
		}
	}
	flags := sandbox.Flags{}
	switch mode {
	case "none":
		flags.NoSandbox = true
	case "host":
		flags.HostIsSandboxed = true
	case "bwrap":
		if !avail.Full {
			return sandbox.StateNone, errs.New(errs.ReasonSandboxUnavailable,
				"sandbox.mode is bwrap, but no full OS sandbox is available, so model commands were not run",
				map[string]string{"fix": "install bubblewrap, or set sandbox.mode to auto"})
		}
	case "partial":
		if !avail.Full && !avail.Partial {
			return sandbox.StateNone, errs.New(errs.ReasonSandboxUnavailable,
				"sandbox.mode is partial, but no sandbox is available, so model commands were not run",
				map[string]string{"fix": "install bubblewrap, or set sandbox.mode to auto"})
		}
	}
	out, refusal := sandbox.Decide(avail, flags)
	if !out.CommandsAllowed {
		return out.State, refusal
	}
	return out.State, nil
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

// gateCall combines the permission-mode gate (§12.2) with policy (POL) via the
// shared GateCall, so the loop and the agy-drive tool server gate identically.
func (l *Loop) gateCall(c model.FunctionCall) Verdict {
	return GateCall(l.Mode, l.Policy, c)
}
