package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/fledgeling-co/gravity/internal/codemode"
	"github.com/fledgeling-co/gravity/internal/config"
	"github.com/fledgeling-co/gravity/internal/ctx"
	"github.com/fledgeling-co/gravity/internal/edit"
	"github.com/fledgeling-co/gravity/internal/model"
	"github.com/fledgeling-co/gravity/internal/policy"
	"github.com/fledgeling-co/gravity/internal/prompt"
	"github.com/fledgeling-co/gravity/internal/runtime"
	"github.com/fledgeling-co/gravity/internal/tui"
	"github.com/fledgeling-co/gravity/internal/workspace"
)

// The TUI's loop runner: one loop per prompt over a conversation that persists
// across prompts, with the loop's hooks translated into the TUI's events — tool
// calls as they start and finish (with the diff an edit made), each model call's
// usage against the context budget and its cost, approvals with the four scopes
// (POL-6) and an edit's diff preview, and the outcome with what verified it and
// what changed (design main-done).

// tuiSettings are the per-turn session settings the TUI controls.
type tuiSettings struct {
	mode, model, think func() string
	fast, zdr          func() bool
	checkZDR           func() error
}

func tuiRunner(cwd string, newTransport func(id string, allowExternal bool) (model.Transport, error), mcpEnv *runtime.Environment, failover func(error) (model.Transport, string), set tuiSettings, convo *tuiConvo) tui.Runner {
	tuiSession, _ := startSession(cwd)
	convo.setSession(tuiSession) // save the conversation for resume (TUI-15), closing any prior session
	var (
		envOnce sync.Once
		tuiEnv  string
	)
	reg := model.NewRegistry()
	return func(rctx context.Context, promptText string) <-chan tui.SessionEvent {
		envOnce.Do(func() { tuiEnv = envSnapshot(cwd) }) // lazy so TUI frame 1 is not stalled by a shell subprocess (PERF-1, LOOP-7)
		ch := make(chan tui.SessionEvent, 64)
		mode := runtime.PermissionMode(set.mode())
		modelID := set.model()
		think := model.ThinkingLevel(set.think())
		if set.zdr != nil && set.zdr() && set.checkZDR != nil {
			if zerr := set.checkZDR(); zerr != nil {
				go func() { ch <- tui.EvErr{Err: zerr}; close(ch) }()
				return ch
			}
		}
		if set.fast != nil && set.fast() {
			modelID, think = resolveFastRouting(modelID, think, true)
		}
		// Rebuild the transport for the current model and mode, so /model applies and
		// a switch to plan drops the server-side web tools (TOOL-3, §12.2).
		transport, terr := newTransport(modelID, mode.AllowsExternalTools())
		if terr != nil {
			go func() { ch <- tui.EvErr{Err: terr}; close(ch) }()
			return ch
		}
		l, err := runtime.AssembleLoop(cwd, transport, prompt.Assemble(false), modelID, applyAccountCeiling(runBudget(), loadAccounts())) // LOOP-4, AUTH-14
		if err != nil {
			go func() { ch <- tui.EvErr{Err: err}; close(ch) }()
			return ch
		}
		l.Mode = mode // the mode the user chose (TUI-11)
		configureRun(l, runSurface(mcpEnv, modelID), modelID, false)
		applySandbox(l.Exec)               // sandbox.mode (SBX-5)
		l.Thinking = think                 // the thinking level the user chose (MODEL-5 / MODEL-14)
		l.Logger = diagLog                 // diagnostic log (LOG-1)
		l.Exec.Redactor = redactorFor(cwd) // WS-6/SEC-2: one redaction path
		l.Exec.Rescan = secretRescan(cwd)
		l.Exec.GemAPIKey = resolveAPIKey() // GAPI-2
		l.Exec.GemAPIBin = os.Getenv("GEMINI_API_BIN")
		curSess, curSessID := convo.activeSession()
		if curSess != nil {
			l.Exec.SessionDir = curSess.Dir
		}
		l.Policy = loadPolicy(cwd)            // POL-1
		l.Exec.Network = networkFor(l.Policy) // SBX-4: host allowlist via the loopback proxy
		if revMode := autoReviewerMode(); revMode != "false" {
			l.Reviewer = runtime.ModelReviewer(transport, modelID) // POL-3
			l.ReviewAll = revMode == "all"
		}
		hist, editHist, turn := convo.begin()
		l.History = hist            // continue the conversation (SESS-1)
		l.Exec.Edit.Hist = editHist // record edits so /rewind can undo them (EDIT-10)
		l.Exec.Edit.Turn = turn
		// The edit tracker persists across prompts, so a file read on one turn may be
		// edited on the next without a re-read (EDIT-1 still catches a change on disk).
		convo.shareTracker(l)
		l.Session, l.SessionID = curSess, curSessID
		l.EnvSnapshot = tuiEnv    // turn-0 environment context (LOOP-7)
		l.Exec.LSP = lspServers() // EDIT-8/11
		wave2Close, werr := wireWave2Loop(l, cwd, convo.getExtraDirs(), convo.getLSPPool())
		if werr != nil {
			go func() { ch <- tui.EvErr{Err: werr}; close(ch) }()
			return ch
		}
		if mcpEnv != nil {
			mcpEnv.ApplyTo(l)
		}
		if delegationEnabled() {
			l.Delegate = makeDelegate(transport, cwd, modelID, l.Mode, l.Hooks, l.Limiter) // AGENT-1/2/4
		}
		if failover != nil {
			l.Failover = failover
		}

		tr := &turnTracker{ws: l.Exec.WS, multiWS: l.Exec.MultiWS, before: map[string]string{}, pending: map[string]string{}}
		price, priced := model.Price{}, false
		if md, ok := reg.Get(modelID); ok {
			price, priced = md.Price, true
		}
		budget := l.ViewBudget
		if budget == 0 {
			budget = ctx.DefaultViewBudgetTokens
		}

		sendEv := func(ev tui.SessionEvent) bool {
			select {
			case ch <- ev:
				return true
			case <-rctx.Done():
				return false
			}
		}

		// Approval bridges to the UI (TUI-10): the loop blocks until the user answers
		// or the turn context is cancelled so a cancelled prompt never leaks a goroutine.
		l.Approve = func(call model.FunctionCall) bool {
			reply := make(chan tui.ApprovalDecision, 1)
			ev := tui.EvApproval{Tool: call.Name, Destructive: destructiveCall(call), Reply: reply}
			if _, label, ok := narrowRule(call); ok {
				ev.Rule = label
			}
			populateApprovalEvent(&ev, call, cwd, tr)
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
			convo.recordUsage(u.InputTokens, u.CachedInputTokens)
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
		go func() {
			defer wave2Close()
			defer close(ch)
			res, runErr := l.Run(rctx, promptText)
			convo.commit(l.History) // retain the exchange for the next prompt and /rewind
			// Deliver terminal events directly without racing <-rctx.Done(): when Esc
			// or Ctrl+C cancels rctx, a select against rctx.Done() would drop EvErr
			// ~50% of the time and leave the TUI wedged in running state.
			if runErr != nil {
				ch <- tui.EvErr{Err: runErr}
				return
			}
			if res.Err != nil { // an error outcome with its structured cause (ERR-4), or an interruption
				ch <- tui.EvErr{Err: res.Err}
				return
			}
			files, added, removed := tr.totals()
			ch <- tui.EvDone{Outcome: string(res.Outcome), Reason: res.Reason, Text: res.Text,
				Tokens: res.Usage.Total(), Verified: tr.verified, Files: files, Added: added, Removed: removed}
		}()
		return ch
	}
}

func argOf(c model.FunctionCall, k string) string {
	s, _ := c.Args[k].(string)
	return s
}

// populateApprovalEvent fills EvApproval's Subject, Detail, and Preview for
// every approvable tool class (run_command, code_mode_exec, and file tools) so
// approval cards always display what will execute (TUI-10, POL-4, EXT-14a).
func populateApprovalEvent(ev *tui.EvApproval, call model.FunctionCall, cwd string, tr *turnTracker) {
	switch call.Name {
	case "run_command":
		ev.Subject = sanitizeApproval(argOf(call, "command"))
		ev.Detail = commandDetail(call, cwd)
	case codemode.ToolName:
		ev.Subject = sanitizeApproval(codeModeApprovalSubject(call))
		ev.Detail = codeModeApprovalDetail(call, cwd)
	default:
		ev.Subject = sanitizeApproval(argOf(call, "path"))
		if tr != nil {
			ev.Preview = tr.preview(call)
		}
	}
}

func codeModeApprovalSubject(c model.FunctionCall) string {
	mode := strings.TrimSpace(argOf(c, "mode"))
	if script := strings.TrimSpace(argOf(c, "script")); script != "" {
		if mode == "" {
			mode = "shell"
		}
		return mode + ": " + script
	}
	if rawSteps, ok := c.Args["steps"]; ok {
		var names []string
		switch s := rawSteps.(type) {
		case []any:
			for _, item := range s {
				if m, ok := item.(map[string]any); ok {
					if tn, _ := m["tool"].(string); strings.TrimSpace(tn) != "" {
						names = append(names, strings.TrimSpace(tn))
					}
				}
			}
		case []map[string]any:
			for _, m := range s {
				if tn, _ := m["tool"].(string); strings.TrimSpace(tn) != "" {
					names = append(names, strings.TrimSpace(tn))
				}
			}
		}
		if len(names) > 0 {
			return fmt.Sprintf("pipeline (%d steps: %s)", len(names), strings.Join(names, ", "))
		}
		return "pipeline (0 steps)"
	}
	if mode != "" {
		return mode
	}
	return codemode.ToolName
}

func codeModeApprovalDetail(c model.FunctionCall, cwd string) string {
	var parts []string
	if d, why := destructiveCallReason(c); d {
		parts = append(parts, "destructive: "+why)
	}
	dir := displayDir(cwd)
	if r := []rune(dir); len(r) > 48 {
		dir = string(r[:20]) + "…" + string(r[len(r)-27:])
	}
	if dir != "" {
		parts = append(parts, "runs in "+dir)
	}
	return strings.Join(parts, " · ")
}

// commandDetail is the dim line under a command being approved: what is known
// deterministically about it (the reviewer's fields, POL-3, when it runs).
func commandDetail(c model.FunctionCall, cwd string) string {
	var parts []string
	if d, why := policy.IsDestructiveCompound(argOf(c, "command")); d {
		parts = append(parts, "destructive: "+why) // the reason it is asked first
	}
	dir := displayDir(cwd)
	if r := []rune(dir); len(r) > 48 {
		dir = string(r[:20]) + "…" + string(r[len(r)-27:])
	}
	parts = append(parts, "runs in "+dir)
	if cwdArg := argOf(c, "cwd"); cwdArg != "" {
		parts = append(parts, "cwd "+sanitizeApproval(cwdArg))
	}
	return strings.Join(parts, " · ")
}

func displayDir(dir string) string {
	if home, err := os.UserHomeDir(); err == nil && home != "" && strings.HasPrefix(dir, home) {
		return "~" + strings.TrimPrefix(dir, home)
	}
	return dir
}

// narrowRule is the allow rule an approval may write (POL-6), only when it is
// narrow: the exact command for run_command, or the tool on the exact path for
// an edit. Other tools (MCP, delegation) get no rule, so option 3 is not
// offered for them. A destructive command is still asked every time whatever a
// rule says (POL-4).
func narrowRule(c model.FunctionCall) (policy.Rule, string, bool) {
	switch c.Name {
	case "run_command":
		cmd := strings.TrimSpace(argOf(c, "command"))
		if cmd == "" {
			return policy.Rule{}, "", false
		}
		return policy.Rule{Effect: policy.Allow, CommandPrefix: cmd}, "the command " + sanitizeApproval(cmd), true
	case "edit", "write_to_file":
		path := strings.TrimSpace(argOf(c, "path"))
		if path == "" {
			return policy.Rule{}, "", false
		}
		return policy.Rule{Effect: policy.Allow, Tool: c.Name, PathPrefix: path}, "edits to " + sanitizeApproval(path), true
	}
	return policy.Rule{}, "", false
}

// addAllowRule writes the narrow rule for this call to the user policy file.
func addAllowRule(c model.FunctionCall) error {
	rule, _, ok := narrowRule(c)
	if !ok {
		return fmt.Errorf("no narrow rule exists for %s", c.Name)
	}
	return policy.AppendRule(filepath.Join(config.ConfigDir(), "policy.json"), rule)
}

// turnTracker follows one turn's edits and commands: it snapshots a file before
// an edit runs so the receipt can show the change as a diff, totals the files
// and lines changed, and records the last verification command that passed.
type turnTracker struct {
	ws       *workspace.Workspace
	multiWS  *workspace.MultiWorkspace
	mu       sync.Mutex
	before   map[string]string // path → content before this turn's first edit
	pending  map[string]string // per-turn call key → pre-edit content
	existed  map[string]bool   // path → whether the file existed before this turn
	changed  []string
	verified string
}

func (t *turnTracker) read(path string) (string, bool) {
	var (
		abs string
		err error
	)
	if t.multiWS != nil {
		abs, err = t.multiWS.Resolve(path)
	} else if t.ws != nil {
		abs, err = t.ws.Resolve(path)
	} else {
		return "", false
	}
	if err != nil {
		return "", false
	}
	b, err := os.ReadFile(abs)
	if err != nil {
		return "", false
	}
	return string(b), true
}

func (t *turnTracker) snapshot(c model.FunctionCall) {
	if c.Name != "edit" && c.Name != "write_to_file" {
		return
	}
	path := argOf(c, "path")
	cur, ok := t.read(path)
	t.mu.Lock()
	if t.pending == nil {
		t.pending = map[string]string{}
	}
	t.pending[t.key(c)] = cur
	if t.existed == nil {
		t.existed = map[string]bool{}
	}
	if _, seen := t.before[path]; !seen {
		t.before[path] = cur
		t.existed[path] = ok
		t.changed = append(t.changed, path)
	}
	t.mu.Unlock()
}

// recordEdits records pre-edit snapshots and post-edit content hashes into
// editHist so /rewind restores files edited in a MODEL-9 drive-agy turn too
// (EDIT-10, SESS-3).
func (t *turnTracker) recordEdits(h *edit.History, turn int) {
	if h == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, p := range t.changed {
		after, existsAfter := t.read(p)
		pre := t.before[p]
		existedBefore := t.existed[p]
		if existedBefore == existsAfter && after == pre {
			continue
		}
		h.Record(p, turn, []byte(pre), existedBefore)
		if existsAfter {
			h.NoteWrite(p, []byte(after))
		}
	}
}

func (t *turnTracker) key(c model.FunctionCall) string {
	return argOf(c, "path") + "\x00" + c.Name
}

// diff is the change an edit or write made, for its receipt. Always removes
// the pending snapshot even when the tool errored so snapshots never leak.
func (t *turnTracker) diff(c model.FunctionCall, res runtime.ToolResult) []tui.DiffLine {
	if c.Name != "edit" && c.Name != "write_to_file" {
		return nil
	}
	t.mu.Lock()
	v, ok := t.pending[t.key(c)]
	delete(t.pending, t.key(c))
	t.mu.Unlock()
	if res.IsError || !ok {
		return nil
	}
	after, _ := t.read(argOf(c, "path"))
	return tui.LineDiff(v, after)
}

// preview is the diff an edit or write would make, for the approval (TUI-10).
func (t *turnTracker) preview(c model.FunctionCall) []tui.DiffLine {
	path := argOf(c, "path")
	cur, _ := t.read(path)
	switch c.Name {
	case "write_to_file":
		return tui.LineDiff(cur, argOf(c, "content"))
	case "edit":
		raw, _ := c.Args["edits"].([]any)
		var edits []edit.Edit
		for _, r := range raw {
			mm, _ := r.(map[string]any)
			tgt, _ := mm["target"].(string)
			rep, _ := mm["replacement"].(string)
			all, _ := mm["allow_multiple"].(bool)
			edits = append(edits, edit.Edit{Target: tgt, Replacement: rep, AllowMultiple: all})
		}
		next, _, err := edit.ApplyEditsRepair(cur, edits)
		if err != nil {
			return nil
		}
		return tui.LineDiff(cur, next)
	}
	return nil
}

// note records a verification command that passed (LOOP-6's sense of it).
func (t *turnTracker) note(c model.FunctionCall, res runtime.ToolResult) {
	if c.Name != "run_command" || res.IsError {
		return
	}
	cmd := argOf(c, "command")
	if runtime.IsVerification(cmd) {
		t.mu.Lock()
		t.verified = cmd
		t.mu.Unlock()
	}
}

// totals counts the files this turn changed and their lines added and removed.
func (t *turnTracker) totals() (files, added, removed int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, p := range t.changed {
		after, _ := t.read(p)
		if after == t.before[p] {
			continue
		}
		files++
		a, r := tui.DiffStats(tui.LineDiff(t.before[p], after))
		added += a
		removed += r
	}
	return
}
