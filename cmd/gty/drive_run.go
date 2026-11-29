package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/fledgeling-co/gravity/internal/agydrive"
	"github.com/fledgeling-co/gravity/internal/config"
	"github.com/fledgeling-co/gravity/internal/ctx"
	"github.com/fledgeling-co/gravity/internal/errs"
	"github.com/fledgeling-co/gravity/internal/model"
	"github.com/fledgeling-co/gravity/internal/outcome"
	"github.com/fledgeling-co/gravity/internal/protocol"
	"github.com/fledgeling-co/gravity/internal/runtime"
	"github.com/fledgeling-co/gravity/internal/session"
	"github.com/fledgeling-co/gravity/internal/tui"
)

// driveAgyEnabled reports whether the subscription path drives the real agy binary
// (MODEL-9) — the default — rather than the reconstruct transport.
// subscription.drive_agy=false selects the reconstruct fallback explicitly.
func driveAgyEnabled() bool { return driveAgyEnabledIn("") }

// driveAgyEnabledIn resolves subscription.drive_agy against workspace dir.
func driveAgyEnabledIn(dir string) bool { return settingIn(dir, "subscription.drive_agy") != "false" }

// unsupportedDriveAgyFlagsIn lists the active loop-only Wave 2 flags/settings
// for workspace dir that cannot be enforced by the driven agy ACP child
// (MODEL-9, CLI-9, LOOP-4, AUTH-14). fastActive reflects live TUI `/fast`
// toggles when provided.
func unsupportedDriveAgyFlagsIn(dir string, fastActive bool) []string {
	var names []string
	if strings.TrimSpace(runAppendSystemPrompt) != "" {
		names = append(names, "--append-system-prompt")
	}
	if strings.TrimSpace(runSystemPromptFile) != "" {
		names = append(names, "--system-prompt-file")
	}
	if len(runAllowedTools) > 0 {
		names = append(names, "--allowed-tools")
	}
	if len(runDisallowedTools) > 0 {
		names = append(names, "--disallowed-tools")
	}
	if fastActive {
		names = append(names, "--fast / routing.fast")
	}
	r := configResolverFor(dir)
	if CodeModeEnabled(r) {
		names = append(names, "codemode.enabled")
	}
	b := applyAccountCeiling(runBudgetIn(dir), loadAccounts())
	if b.MaxTurns > 0 {
		// budget.turns has a built-in default (50); treat it as a driven-agy
		// blocker only when explicitly configured via flag/env/repo/user config.
		if res, err := r.Resolve("budget.turns"); err == nil && res.Source != config.LayerDefault {
			names = append(names, "--max-turns / budget.turns")
		}
	}
	if b.MaxTokens > 0 {
		names = append(names, "budget.tokens")
	}
	if b.MaxDollars > 0 {
		names = append(names, "--max-budget-usd / budget.dollars / account ceiling")
	}
	if b.MaxWall > 0 {
		names = append(names, "budget.wall_minutes")
	}
	return names
}

// hasLoopOnlyWave2FlagsIn reports whether CLI flags or routing settings for dir
// that cannot be enforced by the driven agy ACP child are active.
func hasLoopOnlyWave2FlagsIn(dir string) bool {
	return len(unsupportedDriveAgyFlagsIn(dir, fastRoutingEnabledIn(dir))) > 0
}

// canDriveAgy reports whether the current run may use the driven agy ACP path
// without bypassing ZDR fail-closed enforcement (MODEL-14) or silently dropping
// loop-only Wave 2 flags or budgets (CLI-9, LOOP-4, AUTH-14).
func canDriveAgy(backend string) bool {
	return canDriveAgyIn("", backend)
}

// canDriveAgyIn is canDriveAgy resolved against workspace dir's settings (CFG-3).
func canDriveAgyIn(dir, backend string) bool {
	return backend != "gateway" && driveAgyEnabledIn(dir) && !zdrOnlyEnabledIn(dir) && !hasLoopOnlyWave2FlagsIn(dir)
}

// coreToolNames is the names of gravity's core action surface: what __acp-tools
// offers to the driven agy and what the permission allowlist admits.
func coreToolNames() []string {
	decls := runtime.ToolSurface{}.Declarations()
	names := make([]string, 0, len(decls))
	for _, d := range decls {
		names = append(names, d.Name)
	}
	return names
}

// stripGravityToolName strips agy's MCP server namespace prefix so Gravity's
// renderers (TUI, stream-json, session log) show Gravity's own tool names.
func stripGravityToolName(name string) string {
	for _, prefix := range []string{"mcp_gravity_", "gravity__", "gravity/", "gravity."} {
		if strings.HasPrefix(name, prefix) {
			return strings.TrimPrefix(name, prefix)
		}
	}
	return name
}

// driveJSONResult mirrors runtime's headless JSON result shape so callers
// consuming --output-format=json get identical fields on MODEL-9 and direct runs.
type driveJSONResult struct {
	Outcome  string   `json:"outcome"`
	ExitCode int      `json:"exit_code"`
	Model    string   `json:"model,omitempty"`
	Text     string   `json:"text,omitempty"`
	Reason   string   `json:"reason,omitempty"`
	Turns    int      `json:"turns"`
	CostUSD  *float64 `json:"cost_usd,omitempty"`
	Usage    struct {
		Input   int `json:"input"`
		Output  int `json:"output"`
		Cached  int `json:"cached"`
		Thought int `json:"thought,omitempty"`
	} `json:"usage"`
}

// runDriveAgy carries out a headless run by driving the real agy binary over ACP
// (MODEL-9). agy makes the model calls, so the request to Google is genuinely
// agy's — real transport, real telemetry, nothing reconstructed. It drives agy
// against its real ~/.gemini (so auth, folder trust and MCP work natively) and
// adds gravity's tools over the ACP session, steering agy to them with the prompt
// addendum. Skip-permissions stays off, NewSession enforces ACP "default" ask
// mode fail-closed, and AllowOnly admits only gravity's own tools. Supports text,
// json and stream-json output formats, session persistence (SESS-1), and --review
// (VER-2).
func runDriveAgy(cwd, userPrompt, mode string, format runtime.OutputFormat, review bool, w io.Writer) int {
	agyPath := agyBinaryPath()
	if agyPath == "" {
		return emitDriveError(format, w, "cannot drive agy: the agy binary was not found (set subscription.drive_agy=false to use the reconstruct path)")
	}
	gtyPath, err := os.Executable()
	if err != nil {
		return emitDriveError(format, w, err.Error())
	}

	ctx := context.Background()
	sess, err := agydrive.SpawnWithOptions(ctx, agyPath, "", false, agydrive.SpawnOptions{
		OnPermission: agydrive.AllowOnly("gravity", coreToolNames()...),
	})
	if err != nil {
		return emitDriveError(format, w, err.Error())
	}
	defer func() { _ = sess.Close() }()

	recSess, _ := startSession(cwd)
	if recSess != nil {
		defer recSess.Close()
	}

	servers := []agydrive.MCPServer{{
		Name:    "gravity",
		Command: gtyPath,
		Args:    buildACPToolsArgs(cwd, mode, "", runAddDirs),
	}}
	code := runDriveAgyClient(ctx, sess.Client, cwd, servers, userPrompt, format, w, recSess)
	if review && code == outcome.ExitDone {
		out := runDriveReview(ctx, agyPath, gtyPath, cwd, userPrompt)
		if format == runtime.FormatText {
			fmt.Fprintln(w, out)
		}
	}
	return code
}

// runDriveAgyClient drives an already-wired ACP client through initialize,
// session/new, and session/prompt, rendering text, json or stream-json to w and
// recording events to recSess when non-nil. Separated from Spawn so tests drive
// it end-to-end against a fake ACP agent.
func runDriveAgyClient(ctx context.Context, c *agydrive.Client, cwd string, servers []agydrive.MCPServer, userPrompt string, format runtime.OutputFormat, w io.Writer, recSess *session.Session) int {
	c.SetOnPermission(agydrive.AllowOnly("gravity", coreToolNames()...))

	var pw *protocol.Writer
	if format == runtime.FormatStreamJSON {
		pw = protocol.NewWriter(w)
		_ = pw.TurnStart(1)
	}
	if recSess != nil {
		_ = recSess.Append(session.Event{Type: session.EventUserTurn, Turn: 1, Data: map[string]any{"text": userPrompt, "backend": "agy-drive"}})
	}

	var mu sync.Mutex
	reported := map[string]bool{}
	c.SetOnUpdate(func(u agydrive.Update) {
		switch u.Kind {
		case "agent_message_chunk":
			if pw != nil && u.Text != "" {
				_ = pw.ModelDelta(1, u.Text)
			}
		case "tool_call":
			name := stripGravityToolName(u.ToolName)
			if pw != nil {
				_ = pw.ToolCall(1, name, u.ToolArgs)
			}
			if recSess != nil {
				_ = recSess.Append(session.Event{Type: session.EventToolCall, Turn: 1, Data: map[string]any{"name": name, "args": u.ToolArgs}})
			}
		case "tool_call_update":
			if u.ToolStatus != "completed" && u.ToolStatus != "failed" {
				return
			}
			mu.Lock()
			if u.ToolCallID != "" && reported[u.ToolCallID] {
				mu.Unlock()
				return
			}
			if u.ToolCallID != "" {
				reported[u.ToolCallID] = true
			}
			mu.Unlock()
			name := stripGravityToolName(u.ToolName)
			ok := u.ToolStatus == "completed"
			if pw != nil {
				_ = pw.ToolResult(1, name, ok, 0, "")
			}
			if recSess != nil {
				_ = recSess.Append(session.Event{Type: session.EventToolResult, Turn: 1, Data: map[string]any{"name": name, "ok": ok}})
			}
		}
	})
	defer c.SetOnUpdate(nil)

	if _, err := c.Initialize(ctx); err != nil {
		return emitDriveErrorStream(format, w, pw, recSess, "agy initialize failed: "+err.Error())
	}
	sid, err := c.NewSession(ctx, cwd, servers, agydrive.ToolGuidance)
	if err != nil {
		return emitDriveErrorStream(format, w, pw, recSess, "agy session failed: "+err.Error())
	}
	res, err := c.PromptFull(ctx, sid, userPrompt)
	if err != nil {
		return emitDriveErrorStream(format, w, pw, recSess, "agy prompt failed: "+err.Error())
	}

	if recSess != nil {
		if res.Text != "" {
			_ = recSess.Append(session.Event{Type: session.EventModelDelta, Turn: 1, Data: map[string]any{"text": res.Text}})
		}
		if res.Usage.TotalTokens > 0 {
			_ = recSess.Append(session.Event{Type: session.EventUsage, Turn: 1, Data: map[string]any{
				"input": res.Usage.InputTokens, "output": res.Usage.OutputTokens, "cached": res.Usage.CachedReadTokens,
			}})
		}
		_ = recSess.Append(session.Event{Type: session.EventOutcome, Turn: 1, Data: map[string]any{"outcome": string(outcome.Done)}})
	}

	modelID := defaultModelID()
	var costUSD *float64
	if res.Usage.TotalTokens > 0 {
		if m, ok := model.NewRegistry().Get(modelID); ok {
			u := model.Usage{
				InputTokens:       res.Usage.InputTokens,
				CachedInputTokens: res.Usage.CachedReadTokens,
				OutputTokens:      res.Usage.OutputTokens,
				ThoughtTokens:     res.Usage.ThoughtTokens,
			}
			c := u.Cost(m.Price)
			costUSD = &c
		}
	}

	switch format {
	case runtime.FormatStreamJSON:
		if res.Usage.TotalTokens > 0 {
			dollars := 0.0
			if costUSD != nil {
				dollars = *costUSD
			}
			_ = pw.Usage(1, res.Usage.InputTokens, res.Usage.CachedReadTokens, res.Usage.OutputTokens, res.Usage.ThoughtTokens, dollars)
		}
		_ = pw.Outcome(1, string(outcome.Done), outcome.ExitDone, "")
	case runtime.FormatJSON:
		var out driveJSONResult
		out.Outcome = string(outcome.Done)
		out.ExitCode = outcome.ExitDone
		out.Model = modelID
		out.Text = res.Text
		out.Turns = 1
		out.CostUSD = costUSD
		out.Usage.Input = res.Usage.InputTokens
		out.Usage.Output = res.Usage.OutputTokens
		out.Usage.Cached = res.Usage.CachedReadTokens
		out.Usage.Thought = res.Usage.ThoughtTokens
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		_ = enc.Encode(out)
	default:
		fmt.Fprintln(w, res.Text)
	}
	return outcome.ExitDone
}

func emitDriveError(format runtime.OutputFormat, w io.Writer, msg string) int {
	return emitDriveErrorStream(format, w, nil, nil, msg)
}

func emitDriveErrorStream(format runtime.OutputFormat, w io.Writer, pw *protocol.Writer, recSess *session.Session, msg string) int {
	if recSess != nil {
		_ = recSess.Append(session.Event{Type: session.EventOutcome, Turn: 1, Data: map[string]any{"outcome": string(outcome.Error), "reason": msg}})
	}
	switch format {
	case runtime.FormatStreamJSON:
		if pw == nil {
			pw = protocol.NewWriter(w)
		}
		_ = pw.Outcome(1, string(outcome.Error), outcome.ExitError, msg)
	case runtime.FormatJSON:
		var out driveJSONResult
		out.Outcome = string(outcome.Error)
		out.ExitCode = outcome.ExitError
		out.Reason = msg
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		_ = enc.Encode(out)
	default:
		fmt.Fprintln(os.Stderr, "gty:", msg)
	}
	return outcome.ExitError
}

// runDriveReview runs VER-2's `--review` in a read-only (plan-mode) driven agy
// session so --review works on MODEL-9 without touching wire-reconstruction.
func runDriveReview(parent context.Context, agyPath, gtyPath, cwd, task string) string {
	diff := workingDiff(cwd)
	if strings.TrimSpace(diff) == "" {
		return "review: no changes to review"
	}
	prompt, red, err := prepareReviewPrompt(cwd, task, diff)
	if err != nil {
		return "review failed: " + red.Redact(err.Error())
	}
	rctx, cancel := context.WithTimeout(parent, 5*time.Minute)
	defer cancel()
	sess, err := agydrive.SpawnWithOptions(rctx, agyPath, "", false, agydrive.SpawnOptions{
		OnPermission: agydrive.AllowOnly("gravity", coreToolNames()...),
	})
	if err != nil {
		return "review failed: " + red.Redact(err.Error())
	}
	defer func() { _ = sess.Close() }()
	if _, err := sess.Client.Initialize(rctx); err != nil {
		return "review failed: " + red.Redact(err.Error())
	}
	servers := []agydrive.MCPServer{{
		Name:    "gravity",
		Command: gtyPath,
		Args:    buildACPToolsArgs(cwd, string(runtime.ModePlan), "", runAddDirs),
	}}
	sid, err := sess.Client.NewSession(rctx, cwd, servers, agydrive.ToolGuidance)
	if err != nil {
		return "review failed: " + red.Redact(err.Error())
	}
	out, _, err := sess.Client.Prompt(rctx, sid, prompt)
	if err != nil {
		return "review failed: " + red.Redact(err.Error())
	}
	return "--- review ---\n" + red.Redact(out)
}

// tuiDriveRunner wires the interactive TUI to MODEL-9 (driving the real agy
// binary over ACP). agy is spawned lazily on the first prompt so TUI launch stays
// single-process at idle (PERF-3). Interactive approvals (TUI-10, POL-4/6) bridge
// from `gty __acp-tools` back to the TUI over an owner-only Unix socket; changing
// /mode starts a fresh ACP session with the new mode so the gate stays in sync.
// The returned cleanup closes any spawned agy child, Unix approval socket, and
// session log when the TUI exits so no orphan processes or sockets remain.
func tuiDriveRunner(cwd string, set tuiSettings, convo *tuiConvo) (tui.Runner, func()) {
	return tuiDriveRunnerWithSpawner(cwd, set, convo, nil)
}

// driveTurnState coordinates a single TUI driven-agy turn's event channel so
// trailing OnUpdate notifications and in-flight ApprovalServer callbacks can
// neither panic sending on a closed channel nor deadlock when rctx is
// cancelled. closeMu.RLock guards every send while finish() signals done
// (unblocking all in-flight sends and approval waits) before taking
// closeMu.Lock to close ch exactly once.
type driveTurnState struct {
	closeMu   sync.RWMutex
	closed    bool
	ch        chan tui.SessionEvent
	ctx       context.Context
	done      chan struct{}
	doneOnce  sync.Once
	closeOnce sync.Once
	tracker   *turnTracker
}

func newDriveTurnState(ctx context.Context, ch chan tui.SessionEvent, tr *turnTracker) *driveTurnState {
	if ctx == nil {
		ctx = context.Background()
	}
	return &driveTurnState{
		ch:      ch,
		ctx:     ctx,
		done:    make(chan struct{}),
		tracker: tr,
	}
}

func (ts *driveTurnState) signalDone() {
	if ts != nil {
		ts.doneOnce.Do(func() { close(ts.done) })
	}
}

func (ts *driveTurnState) finish() {
	if ts == nil {
		return
	}
	ts.signalDone()
	ts.closeOnce.Do(func() {
		ts.closeMu.Lock()
		ts.closed = true
		close(ts.ch)
		ts.closeMu.Unlock()
	})
}

func (ts *driveTurnState) send(ev tui.SessionEvent) bool {
	if ts == nil {
		return false
	}
	ts.closeMu.RLock()
	defer ts.closeMu.RUnlock()
	if ts.closed {
		return false
	}
	select {
	case ts.ch <- ev:
		return true
	case <-ts.done:
		return false
	case <-ts.ctx.Done():
		return false
	}
}

func (ts *driveTurnState) sendFinal(ev tui.SessionEvent) {
	if ts == nil {
		return
	}
	ts.closeMu.RLock()
	defer ts.closeMu.RUnlock()
	if ts.closed {
		return
	}
	if ts.ctx.Err() != nil {
		select {
		case ts.ch <- ev:
		default:
		}
		return
	}
	select {
	case ts.ch <- ev:
	case <-ts.done:
	case <-ts.ctx.Done():
	}
}

func tuiDriveRunnerWithSpawner(cwd string, set tuiSettings, convo *tuiConvo, spawner func(ctx context.Context, mode, approvalSock string) (*agydrive.Client, string, func(), error)) (tui.Runner, func()) {
	if cur, _ := convo.activeSession(); cur == nil {
		tuiSession, _ := startSession(cwd)
		convo.setSession(tuiSession)
	}

	if spawner == nil {
		spawner = func(rctx context.Context, mode, approvalSock string) (*agydrive.Client, string, func(), error) {
			agyPath := agyBinaryPath()
			if agyPath == "" {
				return nil, "", nil, fmt.Errorf("cannot drive agy: the agy binary was not found (set subscription.drive_agy=false to use the reconstruct path)")
			}
			gtyPath, err := os.Executable()
			if err != nil {
				return nil, "", nil, err
			}
			s, err := agydrive.SpawnWithOptions(context.Background(), agyPath, "", false, agydrive.SpawnOptions{
				OnPermission: agydrive.AllowOnly("gravity", coreToolNames()...),
			})
			if err != nil {
				return nil, "", nil, err
			}
			if _, err := s.Client.Initialize(rctx); err != nil {
				_ = s.Close()
				return nil, "", nil, fmt.Errorf("agy initialize failed: %w", err)
			}
			servers := []agydrive.MCPServer{{
				Name:    "gravity",
				Command: gtyPath,
				Args:    buildACPToolsArgs(cwd, mode, approvalSock, convo.getExtraDirs()),
			}}
			id, err := s.Client.NewSession(rctx, cwd, servers, agydrive.ToolGuidance)
			if err != nil {
				_ = s.Close()
				return nil, "", nil, fmt.Errorf("agy session failed: %w", err)
			}
			return s.Client, id, func() { _ = s.Close() }, nil
		}
	}

	var (
		mu          sync.Mutex
		client      *agydrive.Client
		closeSess   func()
		sid         string
		curMode     string
		curGen      int
		curExtraKey string
		apprSrv     *agydrive.ApprovalServer
		// activeTurn points to the currently running turn so the persistent
		// ApprovalServer routes each prompt to the live TUI channel and wakes
		// cleanly on cancel or turn completion.
		activeMu   sync.Mutex
		activeTurn *driveTurnState
	)

	handleApproval := func(call model.FunctionCall) bool {
		activeMu.Lock()
		ts := activeTurn
		activeMu.Unlock()
		if ts == nil {
			return false
		}
		reply := make(chan tui.ApprovalDecision, 1)
		ev := tui.EvApproval{Tool: call.Name, Destructive: destructiveCall(call), Reply: reply}
		if _, label, ok := narrowRule(call); ok {
			ev.Rule = label
		}
		populateApprovalEvent(&ev, call, cwd, ts.tracker)
		if !ts.send(ev) {
			return false
		}
		var d tui.ApprovalDecision
		select {
		case d = <-reply:
		case <-ts.done:
			return false
		case <-ts.ctx.Done():
			return false
		}
		if d == tui.ApproveAndRule {
			if err := addAllowRule(call); err != nil {
				ts.send(tui.EvText{Text: "\n(could not write the allow rule: " + err.Error() + ")\n"})
			}
		}
		return d != tui.Decline
	}

	resetDrive := func() {
		activeMu.Lock()
		ts := activeTurn
		activeMu.Unlock()
		ts.signalDone()

		mu.Lock()
		if closeSess != nil {
			closeSess()
			client, closeSess, sid = nil, nil, ""
		}
		if apprSrv != nil {
			_ = apprSrv.Close()
			apprSrv = nil
		}
		curMode = ""
		curExtraKey = ""
		mu.Unlock()
	}
	convo.addOnClear(resetDrive)

	ensureSession := func(rctx context.Context, mode string) (*agydrive.Client, string, error) {
		mu.Lock()
		defer mu.Unlock()
		gen := convo.generation()
		extraKey := strings.Join(convo.getExtraDirs(), "\x00")
		if client != nil && curMode == mode && curGen == gen && curExtraKey == extraKey {
			return client, sid, nil
		}
		if closeSess != nil {
			closeSess()
			client, closeSess, sid = nil, nil, ""
		}
		if apprSrv != nil {
			_ = apprSrv.Close()
			apprSrv = nil
		}
		srv, err := agydrive.StartApprovalServer(handleApproval)
		if err != nil {
			return nil, "", fmt.Errorf("%s", agydrive.FormatApprovalError(err))
		}
		c, closeFn, id := (*agydrive.Client)(nil), (func())(nil), ""
		c, id, closeFn, err = spawner(rctx, mode, srv.SocketPath())
		if err != nil {
			_ = srv.Close()
			return nil, "", err
		}
		client, closeSess, sid, curMode, curGen, curExtraKey, apprSrv = c, closeFn, id, mode, gen, extraKey, srv
		return client, sid, nil
	}

	cleanup := func() {
		resetDrive()
		convo.closeSession()
	}

	return func(rctx context.Context, promptText string) <-chan tui.SessionEvent {
		ch := make(chan tui.SessionEvent, 64)
		// MODEL-14: fail closed before launching or prompting agy when ZDR is enabled.
		if set.zdr != nil && set.zdr() {
			var zerr error
			if set.checkZDR != nil {
				zerr = set.checkZDR()
			} else {
				zerr = errs.New(errs.ReasonZDRUnavailable, "ZDR routing is not supported on the driven agy subscription path", nil)
			}
			if zerr != nil {
				go func() {
					defer close(ch)
					ch <- tui.EvErr{Err: zerr}
				}()
				return ch
			}
		}
		// MODEL-9 / CLI-9: fail closed before launching or prompting agy when
		// loop-only Wave 2 flags or /fast are active, rather than silently
		// dropping them or falling back to wire-reconstruction.
		fastOn := false
		if set.fast != nil {
			fastOn = set.fast()
		} else {
			fastOn = fastRoutingEnabledIn(cwd)
		}
		if unsupported := unsupportedDriveAgyFlagsIn(cwd, fastOn); len(unsupported) > 0 {
			msg := fmt.Sprintf(
				"%s cannot be enforced on the driven agy subscription path (subscription.drive_agy=true); use --backend=api-key, set subscription.drive_agy=false explicitly, or run /fast off",
				strings.Join(unsupported, ", "),
			)
			go func() {
				defer close(ch)
				ch <- tui.EvErr{Err: fmt.Errorf("%s", msg)}
			}()
			return ch
		}
		mode := set.mode()
		if mode == "" {
			mode = defaultPermissionIn(cwd)
		}
		go func() {
			tr := &turnTracker{ws: convo.ws, multiWS: convo.multiWorkspace(), before: map[string]string{}, existed: map[string]bool{}}
			ts := newDriveTurnState(rctx, ch, tr)
			// LIFO defer order: first detach OnUpdate and activeTurn, then signal
			// done and close ch under closeMu so no callback can ever send on closed ch.
			defer ts.finish()

			c, sessionID, err := ensureSession(rctx, mode)
			if err != nil {
				ts.sendFinal(tui.EvErr{Err: err})
				return
			}
			hist, editHist, turn := convo.begin()
			activeMu.Lock()
			activeTurn = ts
			activeMu.Unlock()
			defer func() {
				activeMu.Lock()
				if activeTurn == ts {
					activeTurn = nil
				}
				activeMu.Unlock()
				ts.signalDone()
			}()

			if curSess, _ := convo.activeSession(); curSess != nil {
				_ = curSess.Append(session.Event{Type: session.EventUserTurn, Turn: turn, Data: map[string]any{"text": promptText, "backend": "agy-drive"}})
			}

			var updMu sync.Mutex
			startedAt := map[string]time.Time{}
			callByID := map[string]model.FunctionCall{}
			finished := map[string]bool{}
			c.SetOnUpdate(func(u agydrive.Update) {
				switch u.Kind {
				case "agent_message_chunk":
					if u.Text != "" {
						ts.send(tui.EvText{Text: u.Text})
					}
				case "tool_call":
					name := stripGravityToolName(u.ToolName)
					call := model.FunctionCall{Name: name, Args: u.ToolArgs}
					tr.snapshot(call)
					updMu.Lock()
					if u.ToolCallID != "" {
						startedAt[u.ToolCallID] = time.Now()
						callByID[u.ToolCallID] = call
					}
					updMu.Unlock()
					ts.send(tui.EvToolStart{Name: name, Args: u.ToolArgs})
				case "tool_call_update":
					if u.ToolStatus != "completed" && u.ToolStatus != "failed" {
						return
					}
					updMu.Lock()
					if u.ToolCallID != "" && finished[u.ToolCallID] {
						updMu.Unlock()
						return
					}
					var dur time.Duration
					prevCall := model.FunctionCall{}
					if u.ToolCallID != "" {
						finished[u.ToolCallID] = true
						if st, ok := startedAt[u.ToolCallID]; ok {
							dur = time.Since(st)
						}
						prevCall = callByID[u.ToolCallID]
					}
					updMu.Unlock()
					name := stripGravityToolName(u.ToolName)
					if name == "" {
						name = prevCall.Name
					}
					args := u.ToolArgs
					if len(args) == 0 {
						args = prevCall.Args
					}
					isErr := u.ToolStatus == "failed"
					call := model.FunctionCall{Name: name, Args: args}
					res := runtime.ToolResult{Output: u.ToolOutput, IsError: isErr}
					ts.send(tui.EvTool{Name: name, Args: args, Output: u.ToolOutput, IsError: isErr, Dur: dur, Diff: tr.diff(call, res)})
					tr.note(call, res)
				case "usage_update":
					if u.UsageUsed > 0 {
						denom := u.UsageSize
						if denom <= 0 {
							denom = ctx.DefaultViewBudgetTokens
						}
						ts.send(tui.EvUsage{ContextPct: u.UsageUsed * 100 / denom})
					}
				}
			})
			defer c.SetOnUpdate(nil)

			// Forward Ctrl+C / Esc cancellation as ACP session/cancel.
			stopCancel := context.AfterFunc(rctx, func() {
				_ = c.Cancel(sessionID)
			})
			defer stopCancel()

			res, perr := c.PromptFull(rctx, sessionID, promptText)
			// Always record any file edits made before exit/error so /rewind can undo them.
			tr.recordEdits(editHist, turn)
			if perr != nil {
				convo.commit(hist)
				ts.sendFinal(tui.EvErr{Err: perr})
				return
			}
			nextHist := append(append([]model.Content{}, hist...),
				model.Content{Role: model.RoleUser, Parts: []model.Part{{Text: promptText}}},
				model.Content{Role: model.RoleModel, Parts: []model.Part{{Text: res.Text}}},
			)
			convo.commit(nextHist)
			if res.Usage.TotalTokens > 0 {
				ts.sendFinal(tui.EvUsage{
					Tokens:     res.Usage.TotalTokens,
					ContextPct: res.Usage.InputTokens * 100 / ctx.DefaultViewBudgetTokens,
				})
			}
			files, added, removed := tr.totals()
			ts.sendFinal(tui.EvDone{
				Outcome:  string(outcome.Done),
				Text:     res.Text,
				Tokens:   res.Usage.TotalTokens,
				Verified: tr.verified,
				Files:    files,
				Added:    added,
				Removed:  removed,
			})
		}()
		return ch
	}, cleanup
}
