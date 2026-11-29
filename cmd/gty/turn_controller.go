package main

import (
	"context"
	"os"
	"sync"
	"time"

	gctx "github.com/fledgeling-co/gravity/internal/ctx"
	"github.com/fledgeling-co/gravity/internal/errs"
	"github.com/fledgeling-co/gravity/internal/model"
	"github.com/fledgeling-co/gravity/internal/prompt"
	"github.com/fledgeling-co/gravity/internal/runtime"
	"github.com/fledgeling-co/gravity/internal/tui"
)

// tuiTurnController implements tui.TurnController over Gravity's loop runtime,
// pairing mid-turn steering (TUI-25), FIFO follow-up queueing (TUI-25), and
// isolated read-only /btw side queries (TUI-26) with direct terminal event
// delivery so Esc/Ctrl+C cancellation can never drop EvErr and wedge the TUI.
type tuiTurnController struct {
	cwd          string
	newTransport func(id string, allowExternal bool) (model.Transport, error)
	mcpEnv       *runtime.Environment
	failover     func(error) (model.Transport, string)
	set          tuiSettings
	convo        *tuiConvo

	steer   *runtime.SteerController
	queue   *runtime.PromptQueue
	reg     *model.Registry
	limiter *model.Limiter
	envOnce sync.Once
	tuiEnv  string
}

var (
	_ tui.TurnController      = (*tuiTurnController)(nil)
	_ tui.MediaTurnController = (*tuiTurnController)(nil)
)

// newTUITurnController constructs a TurnController backed by convo and the live
// model transport factory.
func newTUITurnController(
	cwd string,
	newTransport func(id string, allowExternal bool) (model.Transport, error),
	mcpEnv *runtime.Environment,
	failover func(error) (model.Transport, string),
	set tuiSettings,
	convo *tuiConvo,
) *tuiTurnController {
	if cur, _ := convo.activeSession(); cur == nil {
		tuiSession, _ := startSession(cwd)
		convo.setSession(tuiSession)
	}
	return &tuiTurnController{
		cwd:          cwd,
		newTransport: newTransport,
		mcpEnv:       mcpEnv,
		failover:     failover,
		set:          set,
		convo:        convo,
		steer:        runtime.NewSteerController(),
		queue:        runtime.NewPromptQueue(),
		reg:          model.NewRegistry(),
		limiter:      concurrencyLimiterIn(cwd),
	}
}

// Queue exposes the FIFO follow-up prompt queue (TUI-25) for composer integration.
func (tc *tuiTurnController) Queue() *runtime.PromptQueue { return tc.queue }

// Steer injects a mid-turn redirection message into the active turn after the
// current tool batch finishes without breaking functionCall/Response pairing.
func (tc *tuiTurnController) Steer(msg string) error {
	return tc.steer.Steer(msg)
}

// Start begins a main conversation turn with live mid-turn steering support and
// streams events to the TUI. Terminal EvErr/EvDone events are written directly
// to ch without racing <-rctx.Done() so cancellation never wedges the UI.
func (tc *tuiTurnController) Start(rctx context.Context, promptText string) <-chan tui.SessionEvent {
	return tc.StartWithMedia(rctx, promptText, nil)
}

// StartWithMedia begins a main conversation turn with optional validated
// multimodal attachments (MM-1) serialized as canonical Gemini inlineData
// parts on the user turn without mutating the cached system prefix (CTX-1).
func (tc *tuiTurnController) StartWithMedia(rctx context.Context, promptText string, attachments []tui.MediaAttachment) <-chan tui.SessionEvent {
	tc.envOnce.Do(func() { tc.tuiEnv = envSnapshot(tc.cwd) })
	ch := make(chan tui.SessionEvent, 64)
	mode := runtime.PermissionMode(tc.set.mode())
	modelID := tc.set.model()
	think := model.ThinkingLevel(tc.set.think())
	if tc.set.zdr != nil && tc.set.zdr() && tc.set.checkZDR != nil {
		if zerr := tc.set.checkZDR(); zerr != nil {
			go func() {
				defer close(ch)
				ch <- tui.EvErr{Err: zerr}
			}()
			return ch
		}
	}
	var mediaParts []model.Part
	if len(attachments) > 0 {
		home, _ := os.UserHomeDir()
		mp, merr := BuildModelParts("", attachments, MediaAttachOptions{
			MaxBytes:      MaxAttachmentBytesFromResolver(configResolverFor(tc.cwd)),
			Home:          home,
			WorkspaceRoot: tc.cwd,
		})
		if merr != nil {
			go func() {
				defer close(ch)
				ch <- tui.EvErr{Err: merr}
			}()
			return ch
		}
		mediaParts = mp
	}
	pol, perr := loadPolicy(tc.cwd)
	if perr != nil {
		go func() {
			defer close(ch)
			ch <- tui.EvErr{Err: perr}
		}()
		return ch
	}
	if tc.set.fast != nil && tc.set.fast() {
		modelID, think = resolveFastRouting(modelID, think, true)
	}

	transport, terr := tc.newTransport(modelID, mode.AllowsExternalTools())
	if terr != nil {
		go func() {
			defer close(ch)
			ch <- tui.EvErr{Err: terr}
		}()
		return ch
	}
	l, err := runtime.AssembleLoop(tc.cwd, transport, prompt.Assemble(false), modelID, applyAccountCeiling(runBudgetIn(tc.cwd), loadAccounts()))
	if err != nil {
		go func() {
			defer close(ch)
			ch <- tui.EvErr{Err: err}
		}()
		return ch
	}
	if len(mediaParts) > 0 {
		l.PendingUserParts = mediaParts
	}
	l.Mode = mode
	configureRun(l, runSurface(tc.mcpEnv, modelID), modelID, false)
	applySandboxIn(l.Exec, tc.cwd)
	l.Thinking = think
	l.Logger = diagLog
	l.Exec.Redactor = redactorFor(tc.cwd)
	l.Exec.Rescan = secretRescan(tc.cwd)
	l.Exec.GemAPIKey = resolveAPIKey()
	l.Exec.GemAPIBin = os.Getenv("GEMINI_API_BIN")
	curSess, curSessID := tc.convo.activeSession()
	if curSess != nil {
		l.Exec.SessionDir = curSess.Dir
	}
	l.Policy = pol
	l.Exec.Network = networkFor(l.Policy)
	if revMode := autoReviewerModeIn(tc.cwd); revMode != "false" {
		l.Reviewer = runtime.ModelReviewer(transport, modelID)
		l.ReviewAll = revMode == "all"
	}
	l.Limiter = tc.limiter // MODEL-13: share in-flight cap across loop and subagents
	hist, editHist, turn := tc.convo.begin()
	l.History = hist
	l.Exec.Edit.Hist = editHist
	l.Exec.Edit.Turn = turn
	tc.convo.shareTracker(l)
	l.Session, l.SessionID = curSess, curSessID
	l.EnvSnapshot = tc.tuiEnv
	l.Exec.LSP = lspServers()
	wave2Close, werr := wireWave2Loop(l, tc.cwd, tc.convo.getExtraDirs(), tc.convo.getLSPPool())
	if werr != nil {
		go func() {
			defer close(ch)
			ch <- tui.EvErr{Err: werr}
		}()
		return ch
	}
	if tc.mcpEnv != nil {
		tc.mcpEnv.ApplyTo(l)
	}
	if delegationEnabled() {
		l.Delegate = makeDelegate(transport, tc.cwd, modelID, l.Mode, l.Hooks, l.Limiter)
	}
	if tc.failover != nil {
		l.Failover = tc.failover
	}

	tr := &turnTracker{ws: l.Exec.WS, multiWS: l.Exec.MultiWS, before: map[string]string{}, pending: map[string]string{}}
	price, priced := model.Price{}, false
	if md, ok := tc.reg.Get(modelID); ok {
		price, priced = md.Price, true
	}
	budget := l.ViewBudget
	if budget == 0 {
		budget = gctx.DefaultViewBudgetTokens
	}

	sendEv := func(ev tui.SessionEvent) bool {
		select {
		case ch <- ev:
			return true
		case <-rctx.Done():
			return false
		}
	}

	l.Approve = func(call model.FunctionCall) bool {
		reply := make(chan tui.ApprovalDecision, 1)
		ev := tui.EvApproval{Tool: call.Name, Destructive: destructiveCall(call), Reply: reply}
		if _, label, ok := narrowRule(call); ok {
			ev.Rule = label
		}
		populateApprovalEvent(&ev, call, tc.cwd, tr)
		if !sendEv(ev) {
			return false
		}
		var d tui.ApprovalDecision
		select {
		case d = <-reply:
		case <-rctx.Done():
			return false
		}
		if d == tui.ApproveAndRule {
			if err := addAllowRule(call); err != nil {
				sendEv(tui.EvText{Text: "\n(could not write the allow rule: " + err.Error() + ")\n"})
			}
		}
		return d != tui.Decline
	}
	l.OnText = func(s string) { sendEv(tui.EvText{Text: s}) }
	l.OnToolStart = func(c model.FunctionCall) {
		tr.snapshot(c)
		sendEv(tui.EvToolStart{Name: c.Name, Args: c.Args})
	}
	l.OnToolResult = func(c model.FunctionCall, res runtime.ToolResult, d time.Duration) {
		sendEv(tui.EvTool{Name: c.Name, Args: c.Args, Output: res.Output, IsError: res.IsError, Dur: d,
			Diff: tr.diff(c, res)})
		tr.note(c, res)
	}
	l.OnUsage = func(u model.Usage) {
		tc.convo.recordUsage(u.InputTokens, u.CachedInputTokens)
		ev := tui.EvUsage{
			Tokens:            u.Total(),
			InputTokens:       u.InputTokens,
			CachedInputTokens: u.CachedInputTokens,
			ContextPct:        u.InputTokens * 100 / budget,
		}
		if priced {
			ev.Cost, ev.Priced = u.Cost(price), true
		}
		sendEv(ev)
	}
	l.OnRetry = func(ev model.RetryEvent) {
		sendEv(tui.EvRetry{Attempt: ev.Attempt, Max: ev.Max, Status: ev.Status, Delay: ev.Delay, Message: ev.Message})
	}

	// Mark steering active synchronously before returning ch so a caller invoking
	// Steer immediately after Start observes the active turn without a race.
	tc.steer.SetActive(true)
	go func() {
		defer wave2Close()
		defer close(ch)
		res, runErr := runtime.RunWithSteer(rctx, l, promptText, tc.steer)
		tc.convo.commit(l.History)
		// Deliver terminal events directly without racing <-rctx.Done().
		if runErr != nil {
			ch <- tui.EvErr{Err: runErr}
			return
		}
		if res.Err != nil {
			ch <- tui.EvErr{Err: res.Err}
			return
		}
		files, added, removed := tr.totals()
		ch <- tui.EvDone{
			Outcome:  string(res.Outcome),
			Reason:   res.Reason,
			Text:     res.Text,
			Tokens:   res.Usage.Total(),
			Verified: tr.verified,
			Files:    files,
			Added:    added,
			Removed:  removed,
		}
	}()
	return ch
}

// RunSideQuery executes an isolated, non-blocking read-only /btw question
// against a deep-copied snapshot of the current conversation history (TUI-26).
// It never writes to the workspace and never mutates convo.history or session logs.
func (tc *tuiTurnController) RunSideQuery(rctx context.Context, question string) <-chan tui.SessionEvent {
	ch := make(chan tui.SessionEvent, 32)
	modelID := tc.set.model()

	// MODEL-14: enforce ZDR fail-closed on /btw side queries too.
	if tc.set.zdr != nil && tc.set.zdr() {
		var zerr error
		if tc.set.checkZDR != nil {
			zerr = tc.set.checkZDR()
		} else {
			zerr = errs.New(errs.ReasonZDRUnavailable, "ZDR routing is not available for the active backend", nil)
		}
		if zerr != nil {
			go func() {
				defer close(ch)
				ch <- tui.EvErr{Err: zerr}
			}()
			return ch
		}
	}

	sysPrompt, serr := applySystemPromptOverrides(prompt.Assemble(false), runSystemPromptFile, runAppendSystemPrompt)
	if serr != nil {
		go func() {
			defer close(ch)
			ch <- tui.EvErr{Err: serr}
		}()
		return ch
	}

	// Disable server-side external tools for read-only /btw side queries.
	transport, terr := tc.newTransport(modelID, false)
	if terr != nil {
		go func() {
			defer close(ch)
			ch <- tui.EvErr{Err: terr}
		}()
		return ch
	}

	historySnap := snapshotConvoHistory(tc.convo)
	price, priced := model.Price{}, false
	if md, ok := tc.reg.Get(modelID); ok {
		price, priced = md.Price, true
	}

	sendEv := func(ev tui.SessionEvent) bool {
		select {
		case ch <- ev:
			return true
		case <-rctx.Done():
			return false
		}
	}

	pol, perr := loadPolicy(tc.cwd)
	if perr != nil {
		go func() {
			defer close(ch)
			ch <- tui.EvErr{Err: perr}
		}()
		return ch
	}

	cfg := runtime.BtwConfig{
		WorkDir:   tc.cwd,
		Transport: transport,
		System:    sysPrompt,
		Model:     modelID,
		Thinking:  model.ThinkingLevel(tc.set.think()),
		History:   historySnap,
		Redactor:  redactorFor(tc.cwd),
		Policy:    pol,
		OnText:    func(s string) { sendEv(tui.EvText{Text: s}) },
		OnToolStart: func(c model.FunctionCall) {
			sendEv(tui.EvToolStart{Name: c.Name, Args: c.Args})
		},
		OnToolResult: func(c model.FunctionCall, res runtime.ToolResult, d time.Duration) {
			sendEv(tui.EvTool{Name: c.Name, Args: c.Args, Output: res.Output, IsError: res.IsError, Dur: d})
		},
		OnUsage: func(u model.Usage) {
			ev := tui.EvUsage{Tokens: u.Total(), ContextPct: u.InputTokens * 100 / gctx.DefaultViewBudgetTokens}
			if priced {
				ev.Cost, ev.Priced = u.Cost(price), true
			}
			sendEv(ev)
		},
		OnRetry: func(ev model.RetryEvent) {
			sendEv(tui.EvRetry{Attempt: ev.Attempt, Max: ev.Max, Status: ev.Status, Delay: ev.Delay, Message: ev.Message})
		},
	}

	go func() {
		defer close(ch)
		res, runErr := runtime.RunSideQuery(rctx, cfg, question)
		// Deliver terminal events directly without racing <-rctx.Done().
		if runErr != nil {
			ch <- tui.EvErr{Err: runErr}
			return
		}
		if res.Err != nil {
			ch <- tui.EvErr{Err: res.Err}
			return
		}
		ch <- tui.EvDone{
			Outcome: string(res.Outcome),
			Reason:  res.Reason,
			Text:    res.Text,
			Tokens:  res.Usage.Total(),
		}
	}()
	return ch
}

// snapshotConvoHistory takes a thread-safe deep copy of convo.history without
// modifying main conversation state.
func snapshotConvoHistory(convo *tuiConvo) []model.Content {
	if convo == nil {
		return nil
	}
	convo.mu.Lock()
	snap := runtime.CloneHistory(convo.history)
	convo.mu.Unlock()
	return snap
}
