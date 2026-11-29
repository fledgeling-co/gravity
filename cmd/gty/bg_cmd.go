package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	xterm "github.com/charmbracelet/x/term"

	"github.com/fledgeling-co/gravity/internal/account"
	"github.com/fledgeling-co/gravity/internal/cli"
	"github.com/fledgeling-co/gravity/internal/daemon"
	"github.com/fledgeling-co/gravity/internal/errs"
	"github.com/fledgeling-co/gravity/internal/model"
	"github.com/fledgeling-co/gravity/internal/outcome"
	"github.com/fledgeling-co/gravity/internal/redact"
	"github.com/fledgeling-co/gravity/internal/runtime"
	"github.com/fledgeling-co/gravity/internal/session"
	"github.com/fledgeling-co/gravity/internal/theme"
	"github.com/fledgeling-co/gravity/internal/tui"
)

// Wave 3B Opt-In Detached Sessions (`--bg`, `gty attach|logs|stop|queue`) and
// `gty agents` Active/Settled Inbox Dashboard (PRD v2 TUI-31, PERF-3).
//
// Zero background processes are ever started unless the user explicitly invokes
// `--bg` (`cmdBgStart`). Listing, inspecting, and opening `gty agents` never
// launch a daemon.

var (
	_ tui.BgSessionManager = (*bgSessionManager)(nil)
	_ tui.AgentsDashStore  = (*agentsDashAdapter)(nil)
)

// bgSessionManager implements the frozen Wave 0 tui.BgSessionManager contract
// backed by internal/daemon's opt-in Unix domain socket protocol.
type bgSessionManager struct {
	root string
	cwd  string
}

func newBgSessionManager(root, cwd string) *bgSessionManager {
	if strings.TrimSpace(root) == "" {
		root = daemon.DefaultRoot()
	}
	return &bgSessionManager{root: root, cwd: cwd}
}

func (m *bgSessionManager) List(_ context.Context) ([]tui.BgSessionInfo, error) {
	metas, err := daemon.List(m.root)
	if err != nil {
		return nil, err
	}
	out := make([]tui.BgSessionInfo, 0, len(metas))
	for _, meta := range metas {
		out = append(out, tui.BgSessionInfo{
			ID:        meta.ID,
			Title:     meta.Title,
			WorkDir:   meta.WorkDir,
			Status:    meta.Status,
			PID:       meta.PID,
			StartedAt: meta.StartedAt,
			UpdatedAt: meta.UpdatedAt,
			LastLine:  meta.LastLine,
		})
	}
	return out, nil
}

func (m *bgSessionManager) Attach(ctx context.Context, id string) (string, error) {
	resolved, err := daemon.Resolve(m.root, id)
	if err != nil {
		return "", err
	}
	live, err := daemon.Ping(ctx, m.root, resolved.ID)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("attached to %s (%s, pid %d)", live.ID, live.Status, live.PID), nil
}

func (m *bgSessionManager) Stop(ctx context.Context, id string) error {
	resolved, err := daemon.Resolve(m.root, id)
	if err != nil {
		return err
	}
	return daemon.Stop(ctx, m.root, resolved.ID)
}

func (m *bgSessionManager) Logs(ctx context.Context, id string, tail int) (string, error) {
	resolved, err := daemon.Resolve(m.root, id)
	if err != nil {
		return "", err
	}
	var buf bytes.Buffer
	red := workspaceRedactor(resolved.WorkDir, m.cwd)
	if err := daemon.Logs(ctx, m.root, resolved.ID, daemon.LogOptions{
		Tail:     tail,
		Redactor: red,
	}, &buf); err != nil {
		return "", err
	}
	return buf.String(), nil
}

// agentsDashAdapter implements tui.AgentsDashStore by merging opt-in detached
// background sessions (internal/daemon) with persisted sessions (internal/session)
// and extracting readable nested subagent audit threads from session events.
type agentsDashAdapter struct {
	bgRoot   string
	sessRoot string
	cwd      string
}

func newAgentsDashAdapter(bgRoot, sessRoot, cwd string) *agentsDashAdapter {
	if strings.TrimSpace(bgRoot) == "" {
		bgRoot = daemon.DefaultRoot()
	}
	if strings.TrimSpace(sessRoot) == "" {
		sessRoot = session.DefaultRoot()
	}
	return &agentsDashAdapter{
		bgRoot:   bgRoot,
		sessRoot: sessRoot,
		cwd:      cwd,
	}
}

func (a *agentsDashAdapter) List(_ context.Context) ([]tui.AgentSessionItem, error) {
	bgList, err := daemon.List(a.bgRoot)
	if err != nil {
		return nil, err
	}
	sessList, err := session.List(a.sessRoot, session.Query{IncludeArchived: false})
	if err != nil {
		return nil, err
	}

	// Track which persisted sessions are linked to a detached supervisor so we
	// don't emit duplicate cards for the same run.
	linkedSess := make(map[string]bool, len(bgList))
	out := make([]tui.AgentSessionItem, 0, len(bgList)+len(sessList))

	for _, b := range bgList {
		if b.SessionID != "" {
			linkedSess[b.SessionID] = true
		}
		var subs []tui.SubagentThread
		if b.SessionID != "" {
			subs, _ = loadSubagentThreads(a.sessRoot, b.SessionID, b.WorkDir, a.cwd)
		}
		out = append(out, tui.AgentSessionItem{
			ID:            b.ID,
			Title:         b.Title,
			WorkDir:       b.WorkDir,
			Branch:        b.Branch,
			Status:        b.Status,
			Detached:      true,
			PID:           b.PID,
			StartedAt:     b.StartedAt,
			UpdatedAt:     b.UpdatedAt,
			LastLine:      b.LastLine,
			NeedsApproval: b.NeedsApproval || b.Status == daemon.StatusNeedsApproval,
			Settled:       b.Settled,
			SnoozedUntil:  b.SnoozedUntil,
			Subagents:     subs,
		})
	}

	for _, s := range sessList {
		if linkedSess[s.ID] {
			continue
		}
		status := mapSessionOutcomeToDashStatus(s.Outcome, s.Locked)
		subs, _ := loadSubagentThreads(a.sessRoot, s.ID, s.WorkDir, a.cwd)
		out = append(out, tui.AgentSessionItem{
			ID:           s.ID,
			Title:        s.Title,
			WorkDir:      s.WorkDir,
			Branch:       s.GitBranch,
			Status:       status,
			Detached:     false,
			UpdatedAt:    s.UpdatedAt,
			Settled:      s.Settled,
			SnoozedUntil: s.SnoozedUntil,
			Subagents:    subs,
		})
	}
	return out, nil
}

func isSessionMissingOrLocked(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, os.ErrNotExist) {
		return true
	}
	var ge *errs.Error
	return errors.As(err, &ge) && ge.Reason == errs.ReasonSessionLocked
}

func (a *agentsDashAdapter) SetSettled(_ context.Context, id string, settled bool) error {
	updated := false
	if m, err := daemon.Inspect(a.bgRoot, id); err == nil {
		if serr := daemon.SetSettled(a.bgRoot, m.ID, settled); serr != nil {
			return serr
		}
		updated = true
		if m.SessionID != "" {
			if serr := session.SetSettled(a.sessRoot, m.SessionID, settled); serr != nil {
				if diagLog != nil {
					diagLog.Warn("failed to sync settled state to linked session",
						map[string]string{"bg_id": m.ID, "session_id": m.SessionID, "error": serr.Error()})
				}
				if !isSessionMissingOrLocked(serr) {
					return fmt.Errorf("sync settled state to session %s: %w", m.SessionID, serr)
				}
			}
		}
	}
	if err := session.SetSettled(a.sessRoot, id, settled); err == nil {
		updated = true
	} else if !updated {
		return err
	}
	return nil
}

func (a *agentsDashAdapter) SetSnoozed(_ context.Context, id string, until time.Time) error {
	updated := false
	if m, err := daemon.Inspect(a.bgRoot, id); err == nil {
		if serr := daemon.SetSnoozed(a.bgRoot, m.ID, until); serr != nil {
			return serr
		}
		updated = true
		if m.SessionID != "" {
			if serr := session.SetSnoozed(a.sessRoot, m.SessionID, until); serr != nil {
				if diagLog != nil {
					diagLog.Warn("failed to sync snoozed state to linked session",
						map[string]string{"bg_id": m.ID, "session_id": m.SessionID, "error": serr.Error()})
				}
				if !isSessionMissingOrLocked(serr) {
					return fmt.Errorf("sync snoozed state to session %s: %w", m.SessionID, serr)
				}
			}
		}
	}
	if err := session.SetSnoozed(a.sessRoot, id, until); err == nil {
		updated = true
	} else if !updated {
		return err
	}
	return nil
}

func (a *agentsDashAdapter) Stop(ctx context.Context, id string) error {
	return daemon.Stop(ctx, a.bgRoot, id)
}

func (a *agentsDashAdapter) SubagentThreads(_ context.Context, id string) ([]tui.SubagentThread, error) {
	sessID := id
	workDir := ""
	if m, err := daemon.Inspect(a.bgRoot, id); err == nil {
		workDir = m.WorkDir
		if m.SessionID != "" {
			sessID = m.SessionID
		}
	}
	if sum, err := session.Inspect(a.sessRoot, sessID); err == nil && sum.WorkDir != "" {
		workDir = sum.WorkDir
	}
	return loadSubagentThreads(a.sessRoot, sessID, workDir, a.cwd)
}

func mapSessionOutcomeToDashStatus(out string, locked bool) string {
	if locked {
		return daemon.StatusRunning
	}
	switch strings.ToLower(strings.TrimSpace(out)) {
	case "done", "completed":
		return daemon.StatusCompleted
	case "error", "failed", "refused", "budget":
		return daemon.StatusFailed
	case "interrupted", "stopped", "cancelled":
		return daemon.StatusStopped
	default:
		return "open"
	}
}

type delegateHistCall struct {
	kind   string
	prompt string
}

type delegateHistResp struct {
	output  string
	isError bool
}

// loadDelegateHistory extracts persisted `delegate` function calls and
// function responses from session history.json (where internal/runtime/loop.go
// persists the full tool output and is_error flag).
func loadDelegateHistory(sessRoot, sessID string) ([]delegateHistCall, []delegateHistResp) {
	raw, ok := session.HistoryBytes(sessRoot, sessID)
	if !ok || len(raw) == 0 {
		return nil, nil
	}
	var hist []model.Content
	if err := json.Unmarshal(raw, &hist); err != nil {
		return nil, nil
	}
	var calls []delegateHistCall
	var resps []delegateHistResp
	for _, c := range hist {
		for _, p := range c.Parts {
			if p.FunctionCall != nil && p.FunctionCall.Name == "delegate" {
				kind, _ := p.FunctionCall.Args["kind"].(string)
				promptText, _ := p.FunctionCall.Args["prompt"].(string)
				calls = append(calls, delegateHistCall{kind: kind, prompt: promptText})
			}
			if p.FunctionResponse != nil && p.FunctionResponse.Name == "delegate" {
				out := extractEventOutput(p.FunctionResponse.Response)
				isErr, _ := p.FunctionResponse.Response["is_error"].(bool)
				if !isErr {
					if okVal, hasOK := p.FunctionResponse.Response["ok"].(bool); hasOK && !okVal {
						isErr = true
					}
				}
				resps = append(resps, delegateHistResp{output: stripUntrustedWrapper(out), isError: isErr})
			}
		}
	}
	return calls, resps
}

func stripUntrustedWrapper(s string) string {
	trimmed := strings.TrimSpace(s)
	if !strings.HasPrefix(trimmed, "<untrusted_context") {
		return s
	}
	openEnd := strings.IndexByte(trimmed, '>')
	if openEnd < 0 {
		return s
	}
	const closeTag = "</untrusted_context>"
	if strings.HasSuffix(trimmed, closeTag) {
		inner := trimmed[openEnd+1 : len(trimmed)-len(closeTag)]
		return strings.Trim(inner, "\n")
	}
	return s
}

// loadSubagentThreads reads persisted session events and history.json read-only
// and extracts every `delegate` subagent invocation and its tool/output audit
// log, scrubbing all text through Gravity's secret redactor (`t3code#538`,
// `codex#28058`).
func loadSubagentThreads(sessRoot, sessID string, dirs ...string) ([]tui.SubagentThread, error) {
	if strings.TrimSpace(sessID) == "" {
		return nil, nil
	}
	s, err := session.Open(sessRoot, sessID)
	if err != nil {
		return nil, nil
	}
	defer s.Close()

	evs, err := s.Events()
	if err != nil {
		return nil, err
	}
	histCalls, histResps := loadDelegateHistory(sessRoot, sessID)

	if sum, ierr := session.Inspect(sessRoot, sessID); ierr == nil && sum.WorkDir != "" {
		dirs = append([]string{sum.WorkDir}, dirs...)
	}
	red := workspaceRedactor(dirs...)
	scrub := func(v string) string {
		if v == "" {
			return ""
		}
		if red != nil {
			v = red.Redact(v)
		}
		return redact.Redact(v)
	}

	var threads []tui.SubagentThread
	pendingIdx := map[string]int{} // call_id -> index in threads
	seqNum := 0
	histRespIdx := 0

	for _, ev := range evs {
		switch ev.Type {
		case session.EventToolCall:
			name, _ := ev.Data["name"].(string)
			if name != "delegate" {
				continue
			}
			seqNum++
			args, _ := ev.Data["args"].(map[string]any)
			kind, _ := args["kind"].(string)
			promptText, _ := args["prompt"].(string)
			if kind == "" && seqNum-1 < len(histCalls) {
				kind = histCalls[seqNum-1].kind
			}
			if promptText == "" && seqNum-1 < len(histCalls) {
				promptText = histCalls[seqNum-1].prompt
			}
			if kind == "" {
				kind = "subagent"
			}
			callID, _ := ev.Data["id"].(string)
			if callID == "" {
				callID = fmt.Sprintf("sub-%d", seqNum)
			}
			th := tui.SubagentThread{
				ID:        callID,
				Kind:      scrub(kind),
				Prompt:    scrub(promptText),
				Status:    "running",
				StartedAt: ev.Time,
				UpdatedAt: ev.Time,
				Steps: []tui.SubagentStep{{
					Seq:     1,
					Time:    ev.Time,
					Tool:    "delegate(" + scrub(kind) + ")",
					Summary: session.SanitizeWindowTitle(scrub(promptText)),
				}},
			}
			pendingIdx[callID] = len(threads)
			threads = append(threads, th)

		case session.EventToolResult:
			name, _ := ev.Data["name"].(string)
			callID, _ := ev.Data["id"].(string)
			idx, ok := pendingIdx[callID]
			if !ok && name == "delegate" {
				// Match earliest still-running delegate thread when call ID wasn't stamped
				// (internal/runtime/loop.go writes {"name":"delegate","ok":bool,"bytes":n}).
				for i := range threads {
					if threads[i].Status == "running" {
						idx = i
						ok = true
						break
					}
				}
			}
			if !ok {
				continue
			}
			outText := extractEventOutput(ev.Data)
			errText, _ := ev.Data["error"].(string)
			isErr := errText != ""
			if b, has := ev.Data["is_error"].(bool); has && b {
				isErr = true
			}
			if okVal, hasOK := ev.Data["ok"].(bool); hasOK && !okVal {
				isErr = true
			}
			// Hydrate full output and error status from history.json when the JSONL
			// event only recorded the compact metadata summary (loop.go:812).
			if histRespIdx < len(histResps) {
				hr := histResps[histRespIdx]
				histRespIdx++
				if outText == "" && hr.output != "" {
					outText = hr.output
				}
				if hr.isError {
					isErr = true
				}
			}
			threads[idx].UpdatedAt = ev.Time
			if isErr {
				threads[idx].Status = "failed"
				msg := scrub(errText)
				if msg == "" {
					msg = scrub(outText)
				}
				threads[idx].Output = msg
				threads[idx].Steps = append(threads[idx].Steps, tui.SubagentStep{
					Seq:     len(threads[idx].Steps) + 1,
					Time:    ev.Time,
					Tool:    "result",
					Summary: "subagent failed",
					Output:  msg,
					IsError: true,
				})
			} else {
				threads[idx].Status = "done"
				cleanOut := scrub(outText)
				threads[idx].Output = cleanOut
				threads[idx].Steps = append(threads[idx].Steps, tui.SubagentStep{
					Seq:     len(threads[idx].Steps) + 1,
					Time:    ev.Time,
					Tool:    "result",
					Summary: "completed",
					Output:  cleanOut,
				})
			}
		}
	}

	// Fallback: if events.jsonl had no delegate records yet, hydrate from history.json.
	if len(threads) == 0 && len(histCalls) > 0 {
		for i, hc := range histCalls {
			kind := hc.kind
			if kind == "" {
				kind = "subagent"
			}
			th := tui.SubagentThread{
				ID:     fmt.Sprintf("sub-%d", i+1),
				Kind:   scrub(kind),
				Prompt: scrub(hc.prompt),
				Status: "running",
				Steps: []tui.SubagentStep{{
					Seq:     1,
					Tool:    "delegate(" + scrub(kind) + ")",
					Summary: session.SanitizeWindowTitle(scrub(hc.prompt)),
				}},
			}
			if i < len(histResps) {
				hr := histResps[i]
				cleanOut := scrub(hr.output)
				th.Output = cleanOut
				if hr.isError {
					th.Status = "failed"
					th.Steps = append(th.Steps, tui.SubagentStep{
						Seq: 2, Tool: "result", Summary: "subagent failed", Output: cleanOut, IsError: true,
					})
				} else {
					th.Status = "done"
					th.Steps = append(th.Steps, tui.SubagentStep{
						Seq: 2, Tool: "result", Summary: "completed", Output: cleanOut,
					})
				}
			}
			threads = append(threads, th)
		}
	}
	return threads, nil
}

func extractEventOutput(data map[string]any) string {
	for _, k := range []string{"output", "result", "text", "content"} {
		if s, ok := data[k].(string); ok && s != "" {
			return s
		}
	}
	if res, ok := data["response"].(map[string]any); ok {
		for _, k := range []string{"output", "result", "text"} {
			if s, ok := res[k].(string); ok && s != "" {
				return s
			}
		}
	}
	return ""
}

func workspaceRedactor(dirs ...string) *redact.Redactor {
	primary := ""
	for _, d := range dirs {
		if d = strings.TrimSpace(d); d != "" {
			primary = d
			break
		}
	}
	r := redactorFor(primary)
	seen := map[string]bool{}
	for _, d := range dirs {
		d = strings.TrimSpace(d)
		if d == "" || seen[d] {
			continue
		}
		seen[d] = true
		rescanSecrets(d, r)
	}
	return r
}

// --- CLI Subcommand Handlers (TUI-31) ---------------------------------------

// bgSupervisorFlags carries the complete set of run flags forwarded from
// `gty --bg` to the detached `gty __bg-supervise` child process.
type bgSupervisorFlags struct {
	Prompt             string
	Permission         string
	Backend            string
	Model              string
	Config             string
	MaxTurns           string
	MaxBudgetUSD       string
	AppendSystemPrompt string
	SystemPromptFile   string
	AllowedTools       []string
	DisallowedTools    []string
	AddDirs            []string
	Fast               *bool
	ZDR                *bool
	NoSandbox          bool
	HostIsSandboxed    bool
	KeepIdle           bool
}

func bgFlagsFromTopFlags(tf TopFlags, promptText, permission string) bgSupervisorFlags {
	f := bgSupervisorFlags{
		Prompt:             strings.TrimSpace(promptText),
		Permission:         strings.TrimSpace(permission),
		Backend:            strings.TrimSpace(tf.Backend),
		Model:              strings.TrimSpace(tf.Model),
		Config:             strings.TrimSpace(tf.Config),
		AppendSystemPrompt: tf.AppendSystemPrompt,
		SystemPromptFile:   strings.TrimSpace(tf.SystemPromptFile),
		AllowedTools:       append([]string(nil), tf.AllowedTools...),
		DisallowedTools:    append([]string(nil), tf.DisallowedTools...),
		AddDirs:            append([]string(nil), tf.AddDirs...),
		Fast:               tf.Fast,
		ZDR:                tf.ZDR,
		NoSandbox:          tf.NoSandbox,
		HostIsSandboxed:    tf.HostIsSandboxed,
	}
	if tf.HasMaxTurns {
		f.MaxTurns = strconv.Itoa(tf.MaxTurns)
	}
	if tf.HasMaxBudgetUSD {
		f.MaxBudgetUSD = strconv.FormatFloat(tf.MaxBudgetUSD, 'f', -1, 64)
	}
	return f
}

func bgFlagsFromInvocation(inv cli.Invocation, promptText string) bgSupervisorFlags {
	f := bgSupervisorFlags{
		Prompt:             strings.TrimSpace(promptText),
		Permission:         strings.TrimSpace(inv.Flags["permission"]),
		Backend:            strings.TrimSpace(inv.Flags["backend"]),
		Model:              strings.TrimSpace(inv.Flags["model"]),
		Config:             strings.TrimSpace(inv.Flags["config"]),
		MaxTurns:           strings.TrimSpace(inv.Flags["max-turns"]),
		MaxBudgetUSD:       strings.TrimSpace(inv.Flags["max-budget-usd"]),
		AppendSystemPrompt: inv.Flags["append-system-prompt"],
		SystemPromptFile:   strings.TrimSpace(inv.Flags["system-prompt-file"]),
		NoSandbox:          inv.Bools["no-sandbox"],
		HostIsSandboxed:    inv.Bools["host-is-sandboxed"],
		KeepIdle:           inv.Bools["keep-idle"],
	}
	if v := strings.TrimSpace(inv.Flags["allowed-tools"]); v != "" {
		for _, tok := range strings.Split(v, ",") {
			if tok = strings.TrimSpace(tok); tok != "" {
				f.AllowedTools = append(f.AllowedTools, tok)
			}
		}
	}
	if v := strings.TrimSpace(inv.Flags["disallowed-tools"]); v != "" {
		for _, tok := range strings.Split(v, ",") {
			if tok = strings.TrimSpace(tok); tok != "" {
				f.DisallowedTools = append(f.DisallowedTools, tok)
			}
		}
	}
	if v := strings.TrimSpace(inv.Flags["add-dir"]); v != "" {
		f.AddDirs = append(f.AddDirs, v)
	}
	if inv.Bools["fast"] {
		b := true
		f.Fast = &b
	} else if inv.Bools["no-fast"] {
		b := false
		f.Fast = &b
	}
	if inv.Bools["zdr"] {
		b := true
		f.ZDR = &b
	} else if inv.Bools["no-zdr"] {
		b := false
		f.ZDR = &b
	}
	return f
}

func buildBgSupervisorArgs(f bgSupervisorFlags) []string {
	args := []string{"__bg-supervise", "--prompt", f.Prompt}
	if f.Permission != "" {
		args = append(args, "--permission", f.Permission)
	}
	if f.Backend != "" {
		args = append(args, "--backend", f.Backend)
	}
	if f.Model != "" {
		args = append(args, "--model", f.Model)
	}
	if f.Config != "" {
		args = append(args, "--config", f.Config)
	}
	if f.MaxTurns != "" {
		args = append(args, "--max-turns", f.MaxTurns)
	}
	if f.MaxBudgetUSD != "" {
		args = append(args, "--max-budget-usd", f.MaxBudgetUSD)
	}
	if f.AppendSystemPrompt != "" {
		args = append(args, "--append-system-prompt", f.AppendSystemPrompt)
	}
	if f.SystemPromptFile != "" {
		args = append(args, "--system-prompt-file", f.SystemPromptFile)
	}
	if len(f.AllowedTools) > 0 {
		args = append(args, "--allowed-tools", strings.Join(f.AllowedTools, ","))
	}
	if len(f.DisallowedTools) > 0 {
		args = append(args, "--disallowed-tools", strings.Join(f.DisallowedTools, ","))
	}
	for _, d := range f.AddDirs {
		if strings.TrimSpace(d) != "" {
			args = append(args, "--add-dir", d)
		}
	}
	if f.Fast != nil {
		if *f.Fast {
			args = append(args, "--fast")
		} else {
			args = append(args, "--no-fast")
		}
	}
	if f.ZDR != nil {
		if *f.ZDR {
			args = append(args, "--zdr")
		} else {
			args = append(args, "--no-zdr")
		}
	}
	if f.NoSandbox {
		args = append(args, "--no-sandbox")
	}
	if f.HostIsSandboxed {
		args = append(args, "--host-is-sandboxed")
	}
	if f.KeepIdle {
		args = append(args, "--keep-idle")
	}
	return args
}

func parseBgSupervisorArgs(args []string) bgSupervisorFlags {
	var f bgSupervisorFlags
	for i := 0; i < len(args); i++ {
		tok := args[i]
		if i == 0 && tok == "__bg-supervise" {
			continue
		}
		name, eqVal, hasEq := strings.Cut(tok, "=")
		nextVal := func() (string, bool) {
			if hasEq {
				return eqVal, true
			}
			if i+1 < len(args) {
				i++
				return args[i], true
			}
			return "", false
		}
		switch name {
		case "--prompt":
			if v, ok := nextVal(); ok {
				f.Prompt = v
			}
		case "--permission":
			if v, ok := nextVal(); ok {
				f.Permission = v
			}
		case "--backend":
			if v, ok := nextVal(); ok {
				f.Backend = v
			}
		case "--model":
			if v, ok := nextVal(); ok {
				f.Model = v
			}
		case "--config":
			if v, ok := nextVal(); ok {
				f.Config = v
			}
		case "--max-turns":
			if v, ok := nextVal(); ok {
				f.MaxTurns = v
			}
		case "--max-budget-usd":
			if v, ok := nextVal(); ok {
				f.MaxBudgetUSD = v
			}
		case "--append-system-prompt":
			if v, ok := nextVal(); ok {
				f.AppendSystemPrompt = v
			}
		case "--system-prompt-file":
			if v, ok := nextVal(); ok {
				f.SystemPromptFile = v
			}
		case "--allowed-tools":
			if v, ok := nextVal(); ok {
				for _, t := range strings.Split(v, ",") {
					if t = strings.TrimSpace(t); t != "" {
						f.AllowedTools = append(f.AllowedTools, t)
					}
				}
			}
		case "--disallowed-tools":
			if v, ok := nextVal(); ok {
				for _, t := range strings.Split(v, ",") {
					if t = strings.TrimSpace(t); t != "" {
						f.DisallowedTools = append(f.DisallowedTools, t)
					}
				}
			}
		case "--add-dir":
			if v, ok := nextVal(); ok && strings.TrimSpace(v) != "" {
				f.AddDirs = append(f.AddDirs, v)
			}
		case "--fast":
			b := true
			f.Fast = &b
		case "--no-fast":
			b := false
			f.Fast = &b
		case "--zdr":
			b := true
			f.ZDR = &b
		case "--no-zdr":
			b := false
			f.ZDR = &b
		case "--no-sandbox":
			f.NoSandbox = true
		case "--host-is-sandboxed":
			f.HostIsSandboxed = true
		case "--keep-idle":
			f.KeepIdle = true
		}
	}
	return f
}

func applyBgSupervisorFlags(f bgSupervisorFlags) {
	selectedConfig = f.Config
	selectedBackend = f.Backend
	fl := map[string]string{}
	if f.Permission != "" {
		fl["permission.mode"] = f.Permission
	}
	if f.Model != "" {
		fl["model.default"] = f.Model
	}
	if f.MaxTurns != "" {
		fl["budget.turns"] = f.MaxTurns
	}
	if f.MaxBudgetUSD != "" {
		fl["budget.dollars"] = f.MaxBudgetUSD
	}
	if f.Fast != nil {
		if *f.Fast {
			fl["routing.fast"] = "true"
		} else {
			fl["routing.fast"] = "false"
		}
	}
	if f.ZDR != nil {
		if *f.ZDR {
			fl["routing.zdr_only"] = "true"
		} else {
			fl["routing.zdr_only"] = "false"
		}
	}
	if f.NoSandbox {
		fl["sandbox.mode"] = "none"
	} else if f.HostIsSandboxed {
		fl["sandbox.mode"] = "host"
	}
	flagLayer = fl
	runAllowedTools = append([]string(nil), f.AllowedTools...)
	runDisallowedTools = append([]string(nil), f.DisallowedTools...)
	runAddDirs = append([]string(nil), f.AddDirs...)
	runAppendSystemPrompt = f.AppendSystemPrompt
	runSystemPromptFile = f.SystemPromptFile
}

// validateBgStartZDR enforces MODEL-14 fail-closed BEFORE spawning any detached
// background supervisor process when ZDR routing is active.
func validateBgStartZDR(f bgSupervisorFlags) error {
	zdrOn := zdrOnlyEnabled()
	if f.ZDR != nil {
		zdrOn = *f.ZDR
	}
	if !zdrOn {
		return nil
	}
	store, _ := account.Load(accountsPath())
	active, hasActive := account.Account{}, false
	if store != nil {
		active, hasActive = store.Active()
	}
	choice := resolveBackend(active, hasActive, f.Backend)
	gwURL, _, gwOpenAI := "", "", false
	if f.Backend == "gateway" {
		gwURL, _, gwOpenAI = resolveGatewayEndpoint()
	}
	return checkZDRForBackend(true, f.Backend, choice.Mode, gwURL, gwOpenAI)
}

// cmdBgStart launches a strictly opt-in detached background session supervisor
// (`gty --bg -p "<prompt>"`, TUI-31, PERF-3).
func cmdBgStart(inv cli.Invocation, w io.Writer) int {
	cwd, _ := os.Getwd()
	return cmdBgStartIn(daemon.DefaultRoot(), cwd, inv, "", nil, w, os.Stderr)
}

func cmdBgStartWithFlags(tf TopFlags, promptText, permission string, w io.Writer) int {
	cwd, _ := os.Getwd()
	f := bgFlagsFromTopFlags(tf, promptText, permission)
	return cmdBgStartFlagsIn(daemon.DefaultRoot(), cwd, f, "", "", tf.OutputFormat == "json", "", nil, w, os.Stderr)
}

func cmdBgStartIn(bgRoot, cwd string, inv cli.Invocation, bin string, customArgs []string, w, errW io.Writer) int {
	promptText := strings.TrimSpace(inv.Flags["prompt"])
	if promptText == "" {
		parts := leafArgs(inv)
		promptText = strings.TrimSpace(strings.Join(parts, " "))
	}
	f := bgFlagsFromInvocation(inv, promptText)
	return cmdBgStartFlagsIn(bgRoot, cwd, f, inv.Flags["id"], inv.Flags["title"], inv.Bools["json"], bin, customArgs, w, errW)
}

func cmdBgStartFlagsIn(bgRoot, cwd string, f bgSupervisorFlags, id, title string, asJSON bool, bin string, customArgs []string, w, errW io.Writer) int {
	if strings.TrimSpace(f.Prompt) == "" {
		fmt.Fprintln(errW, "gty --bg: a prompt is required (use -p \"<prompt>\" or pass prompt text)")
		return outcome.ExitUsage
	}
	if err := validateBgStartZDR(f); err != nil {
		return writeBgError(errW, "gty --bg", err)
	}

	args := customArgs
	if len(args) == 0 {
		args = buildBgSupervisorArgs(f)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	meta, err := daemon.StartDetached(ctx, bgRoot, daemon.StartOptions{
		ID:       id,
		Title:    title,
		WorkDir:  cwd,
		Prompt:   f.Prompt,
		Binary:   bin,
		Args:     args,
		Redactor: workspaceRedactor(cwd),
	})
	if err != nil {
		return writeBgError(errW, "gty --bg", err)
	}

	if asJSON {
		enc := json.NewEncoder(w)
		_ = enc.Encode(meta)
		return outcome.ExitDone
	}
	fmt.Fprintf(w, "started background session %s (pid %d, status %s)\n", meta.ID, meta.PID, meta.Status)
	return outcome.ExitDone
}

// cmdBgAttach connects to a running detached background session (`gty attach <id|title>`).
func cmdBgAttach(inv cli.Invocation, w io.Writer) int {
	return cmdBgAttachIn(daemon.DefaultRoot(), inv, os.Stdin, w, os.Stderr)
}

func cmdBgAttachIn(bgRoot string, inv cli.Invocation, in io.Reader, w, errW io.Writer) int {
	args := leafArgs(inv)
	if len(args) == 0 {
		fmt.Fprintln(errW, "usage: gty attach <id|title>")
		return outcome.ExitUsage
	}
	target := strings.Join(args, " ")
	m, err := daemon.Resolve(bgRoot, target)
	if err != nil {
		return writeBgError(errW, "gty attach", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := daemon.Attach(ctx, bgRoot, m.ID, in, w); err != nil {
		return writeBgError(errW, "gty attach", err)
	}
	return outcome.ExitDone
}

// cmdBgLogs streams redacted output from a detached session (`gty logs <id|title> [--tail N] [--follow]`).
func cmdBgLogs(inv cli.Invocation, w io.Writer) int {
	cwd, _ := os.Getwd()
	return cmdBgLogsIn(daemon.DefaultRoot(), cwd, inv, w, os.Stderr)
}

func cmdBgLogsIn(bgRoot, cwd string, inv cli.Invocation, w, errW io.Writer) int {
	args := leafArgs(inv)
	if len(args) == 0 {
		fmt.Fprintln(errW, "usage: gty logs <id|title> [--tail N] [--follow]")
		return outcome.ExitUsage
	}
	target := strings.Join(args, " ")
	m, err := daemon.Resolve(bgRoot, target)
	if err != nil {
		return writeBgError(errW, "gty logs", err)
	}

	tail := 0
	rawTail := strings.TrimSpace(inv.Flags["tail"])
	if rawTail == "" {
		rawTail = strings.TrimSpace(inv.Flags["n"])
	}
	if rawTail != "" {
		n, perr := strconv.Atoi(rawTail)
		if perr != nil || n < 0 {
			fmt.Fprintf(errW, "gty logs: --tail must be a non-negative integer, got %q\n", rawTail)
			return outcome.ExitUsage
		}
		tail = n
	}

	follow := inv.Bools["follow"] || inv.Bools["f"]
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := daemon.Logs(ctx, bgRoot, m.ID, daemon.LogOptions{
		Tail:     tail,
		Follow:   follow,
		Redactor: workspaceRedactor(m.WorkDir, cwd),
	}, w); err != nil {
		return writeBgError(errW, "gty logs", err)
	}
	return outcome.ExitDone
}

// cmdBgStop terminates a detached background session (`gty stop <id|title>`).
func cmdBgStop(inv cli.Invocation, w io.Writer) int {
	return cmdBgStopIn(daemon.DefaultRoot(), inv, w, os.Stderr)
}

func cmdBgStopIn(bgRoot string, inv cli.Invocation, w, errW io.Writer) int {
	args := leafArgs(inv)
	if len(args) == 0 {
		fmt.Fprintln(errW, "usage: gty stop <id|title>")
		return outcome.ExitUsage
	}
	target := strings.Join(args, " ")
	m, err := daemon.Resolve(bgRoot, target)
	if err != nil {
		return writeBgError(errW, "gty stop", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if err := daemon.Stop(ctx, bgRoot, m.ID); err != nil {
		return writeBgError(errW, "gty stop", err)
	}
	fmt.Fprintf(w, "stopped %s\n", m.ID)
	return outcome.ExitDone
}

// cmdBgQueue enqueues a follow-up prompt into a running detached session
// (`gty queue <id|title> "<msg>"`).
func cmdBgQueue(inv cli.Invocation, w io.Writer) int {
	return cmdBgQueueIn(daemon.DefaultRoot(), inv, w, os.Stderr)
}

func cmdBgQueueIn(bgRoot string, inv cli.Invocation, w, errW io.Writer) int {
	args := leafArgs(inv)
	if len(args) < 2 {
		fmt.Fprintln(errW, "usage: gty queue <id|title> \"<prompt>\"")
		return outcome.ExitUsage
	}
	target := args[0]
	promptText := strings.TrimSpace(strings.Join(args[1:], " "))
	if promptText == "" {
		fmt.Fprintln(errW, "gty queue: prompt cannot be empty")
		return outcome.ExitUsage
	}
	m, err := daemon.Resolve(bgRoot, target)
	if err != nil {
		return writeBgError(errW, "gty queue", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	updated, err := daemon.Queue(ctx, bgRoot, m.ID, promptText)
	if err != nil {
		return writeBgError(errW, "gty queue", err)
	}
	fmt.Fprintf(w, "queued prompt into %s (queue depth: %d)\n", updated.ID, updated.QueuedCount)
	return outcome.ExitDone
}

// standaloneAgentsDash adapts tui.AgentsDash for standalone `tea.NewProgram`
// execution (`gty agents` in a TTY), exiting cleanly with tea.Quit on
// AgentsDashOpenMsg or AgentsDashClosedMsg (TUI-31).
type standaloneAgentsDash struct {
	dash tui.AgentsDash
}

func (s standaloneAgentsDash) Init() tea.Cmd { return s.dash.Init() }
func (s standaloneAgentsDash) View() string  { return s.dash.View() }
func (s standaloneAgentsDash) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg.(type) {
	case tui.AgentsDashOpenMsg, tui.AgentsDashClosedMsg:
		return s, tea.Quit
	}
	next, cmd := s.dash.Update(msg)
	if ad, ok := next.(tui.AgentsDash); ok {
		s.dash = ad
	}
	return s, cmd
}

// cmdAgentsDash opens the interactive `gty agents` Active/Settled Inbox
// Dashboard on a TTY, or prints a concise Active/Settled listing when piped or
// passed `--list` / `--json` (TUI-31).
func cmdAgentsDash(inv cli.Invocation, w io.Writer) int {
	cwd, _ := os.Getwd()
	interactive := xterm.IsTerminal(os.Stdin.Fd()) && xterm.IsTerminal(os.Stdout.Fd())
	runProg := func(d tui.AgentsDash) (tui.AgentsDash, error) {
		p := tea.NewProgram(standaloneAgentsDash{dash: d})
		final, err := p.Run()
		if err != nil {
			return d, err
		}
		if out, ok := final.(standaloneAgentsDash); ok {
			return out.dash, nil
		}
		return d, nil
	}
	onOpen := func(item tui.AgentSessionItem) int {
		if item.Detached {
			return cmdBgAttachIn(daemon.DefaultRoot(), cli.Invocation{Command: item.ID}, os.Stdin, w, os.Stderr)
		}
		if sum, err := session.Inspect(session.DefaultRoot(), item.ID); err == nil {
			return launchResumedSessionTUI(session.DefaultRoot(), cwd, sum)
		}
		fmt.Fprintf(os.Stderr, "gty agents: unable to open session %q\n", item.ID)
		return outcome.ExitError
	}
	return cmdAgentsDashIn(daemon.DefaultRoot(), session.DefaultRoot(), cwd, inv, interactive, w, os.Stderr, runProg, onOpen)
}

func cmdAgentsDashIn(
	bgRoot, sessRoot, cwd string,
	inv cli.Invocation,
	interactive bool,
	w, errW io.Writer,
	runProgram func(tui.AgentsDash) (tui.AgentsDash, error),
	onOpen func(tui.AgentSessionItem) int,
) int {
	store := newAgentsDashAdapter(bgRoot, sessRoot, cwd)
	if !interactive || inv.Bools["list"] || inv.Bools["json"] {
		items, err := store.List(context.Background())
		if err != nil {
			fmt.Fprintln(errW, "gty agents:", err)
			return outcome.ExitError
		}
		if inv.Bools["json"] {
			enc := json.NewEncoder(w)
			_ = enc.Encode(items)
			return outcome.ExitDone
		}
		if len(items) == 0 {
			fmt.Fprintln(w, "no active or settled sessions")
			return outcome.ExitDone
		}
		now := time.Now()
		for _, it := range items {
			bucket := "active"
			if it.Settled || (!it.SnoozedUntil.IsZero() && it.SnoozedUntil.After(now)) ||
				(!it.NeedsApproval && !it.Unread && (it.Status == daemon.StatusCompleted || it.Status == daemon.StatusStopped || it.Status == daemon.StatusFailed)) {
				bucket = "settled"
			}
			kind := "session"
			if it.Detached {
				kind = "bg"
			}
			title := session.SanitizeWindowTitle(it.Title)
			if title == "" {
				title = "-"
			}
			branch := session.SanitizeWindowTitle(it.Branch)
			if branch == "" {
				branch = "-"
			}
			fmt.Fprintf(w, "%-7s  %-7s  %-10s  %-24s  %-14s  %s\n",
				bucket, kind, it.Status, it.ID, branch, title)
		}
		return outcome.ExitDone
	}

	caps := theme.Detect()
	dash := tui.NewAgentsDash(store,
		tui.WithDashTheme(caps, theme.Mode(setting("theme"))),
		tui.WithDashBgManager(newBgSessionManager(bgRoot, cwd)),
	)
	final, err := runProgram(dash)
	if err != nil {
		fmt.Fprintln(errW, "gty agents:", err)
		return outcome.ExitError
	}
	if chosen, ok := final.Opened(); ok && onOpen != nil {
		return onOpen(chosen)
	}
	return outcome.ExitDone
}

// liveLineEmitter flushes streamed text chunks line-by-line to emit as soon as
// newlines arrive, so `gty logs --follow` and `gty attach` see live output
// while a background turn is executing rather than waiting for turn completion.
type liveLineEmitter struct {
	emit func(string)
	buf  strings.Builder
}

func (e *liveLineEmitter) WriteChunk(s string) {
	if s == "" {
		return
	}
	e.buf.WriteString(s)
	cur := e.buf.String()
	for {
		nl := strings.IndexByte(cur, '\n')
		if nl < 0 {
			break
		}
		line := strings.TrimRight(cur[:nl], "\r")
		if line != "" {
			e.emit(line)
		}
		cur = cur[nl+1:]
	}
	e.buf.Reset()
	e.buf.WriteString(cur)
}

func (e *liveLineEmitter) Flush() {
	if rem := strings.TrimRight(e.buf.String(), "\r\n"); rem != "" {
		e.emit(rem)
	}
	e.buf.Reset()
}

// runBgLoopTurn executes one queued prompt on a persistent runtime.Loop +
// session.Session, threading conversation history across queued turns and
// streaming text/tool progress live into emit.
func runBgLoopTurn(ctx context.Context, l *runtime.Loop, sess *session.Session, history *[]model.Content, promptText string, emit func(string)) error {
	emitter := &liveLineEmitter{emit: emit}
	streamedAny := false
	l.History = *history
	l.OnText = func(chunk string) {
		streamedAny = true
		emitter.WriteChunk(chunk)
	}
	l.OnToolCall = func(c model.FunctionCall) {
		emitter.Flush()
		emit("[tool] " + c.Name)
	}
	l.OnTool = func(name string, ok bool) {
		status := "ok"
		if !ok {
			status = "error"
		}
		emit(fmt.Sprintf("[tool] %s (%s)", name, status))
	}

	res, err := l.Run(ctx, promptText)
	emitter.Flush()
	*history = l.History
	if sess != nil && len(l.History) > 0 {
		if raw, merr := json.Marshal(l.History); merr != nil {
			emit(fmt.Sprintf("[warn] could not encode conversation history: %v", merr))
			if diagLog != nil {
				diagLog.Warn("failed to encode bg session history", map[string]string{"error": merr.Error()})
			}
		} else if serr := sess.SaveHistory(raw); serr != nil {
			emit(fmt.Sprintf("[warn] could not save conversation history: %v", serr))
			if diagLog != nil {
				diagLog.Warn("failed to save bg session history", map[string]string{"error": serr.Error()})
			}
		}
	}
	if err != nil {
		return err
	}
	// If the transport returned final text without invoking OnText deltas, emit it now.
	if !streamedAny && strings.TrimSpace(res.Text) != "" {
		for _, ln := range strings.Split(strings.TrimRight(res.Text, "\n"), "\n") {
			if ln != "" {
				emit(ln)
			}
		}
	}
	if res.Reason != "" && res.Outcome != outcome.Done {
		emit(fmt.Sprintf("[%s] %s", res.Outcome, res.Reason))
	}
	if code := res.Outcome.ExitCode(); code != outcome.ExitDone {
		return fmt.Errorf("turn finished with exit code %d (%s)", code, res.Outcome)
	}
	return nil
}

// runBgSupervisor executes inside an explicitly spawned `--bg` child process
// (`gty __bg-supervise`), wiring daemon.Supervisor to Gravity's real headless
// agent loop and a single persistent session across queued turns.
func runBgSupervisor(args []string) int {
	return runBgSupervisorWithTurn(args, nil)
}

func runBgSupervisorWithTurn(args []string, turnOverride daemon.TurnFunc) int {
	f := parseBgSupervisorArgs(args)
	if turnOverride == nil {
		applyBgSupervisorFlags(f)
		if !reportConfigProblems(os.Stderr) {
			return outcome.ExitUsage
		}
	}
	promptText := f.Prompt
	permission := f.Permission
	backend := f.Backend
	keepIdle := f.KeepIdle
	if permission == "" {
		permission = defaultPermission()
	}

	cwd, _ := os.Getwd()
	bgRoot := strings.TrimSpace(os.Getenv("GRAVITY_BG_ROOT"))
	if bgRoot == "" {
		bgRoot = daemon.DefaultRoot()
	}
	bgID := strings.TrimSpace(os.Getenv("GRAVITY_BG_ID"))
	sockPath := strings.TrimSpace(os.Getenv("GRAVITY_BG_SOCK"))
	red := workspaceRedactor(cwd)

	var (
		sup     *daemon.Supervisor
		loop    *runtime.Loop
		mcpEnv  *runtime.Environment
		sess    *session.Session
		history []model.Content
	)
	defer func() {
		if sess != nil {
			_ = sess.Close()
		}
		if mcpEnv != nil {
			mcpEnv.Close()
		}
	}()

	turnFn := turnOverride
	if turnFn == nil {
		turnFn = func(ctx context.Context, p string, emit func(line string)) error {
			if loop == nil {
				mode := runtime.PermissionMode(permission)
				if !runtime.ValidMode(mode) {
					return fmt.Errorf("unknown permission mode %q", permission)
				}
				l, env, code := prepareLoop(cwd, defaultModelID(), mode, backend)
				if code != 0 {
					return fmt.Errorf("failed to initialize model loop (exit %d)", code)
				}
				loop = l
				mcpEnv = env
				if s, sid := startSession(cwd); s != nil {
					sess = s
					loop.Session = s
					loop.SessionID = sid
					if sup != nil {
						sup.SetSessionID(sid)
					}
				}
			}
			return runBgLoopTurn(ctx, loop, sess, &history, p, emit)
		}
	}

	var err error
	sup, err = daemon.NewSupervisor(daemon.SupervisorOptions{
		Root:          bgRoot,
		ID:            bgID,
		WorkDir:       cwd,
		SocketPath:    sockPath,
		InitialPrompt: promptText,
		KeepIdle:      keepIdle,
		Redactor:      red,
		RunTurn:       turnFn,
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "gty __bg-supervise:", err)
		return outcome.ExitError
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := sup.Serve(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "gty __bg-supervise:", err)
		return outcome.ExitError
	}
	return outcome.ExitDone
}

func writeBgError(errW io.Writer, prefix string, err error) int {
	var e *errs.Error
	if errors.As(err, &e) {
		fmt.Fprintf(errW, "%s: [%s] %s\n", prefix, e.Reason, e.Message)
		return outcome.ExitError
	}
	fmt.Fprintf(errW, "%s: %v\n", prefix, err)
	return outcome.ExitError
}
