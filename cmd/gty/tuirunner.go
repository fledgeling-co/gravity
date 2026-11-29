package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/fledgeling-co/gravity/internal/codemode"
	"github.com/fledgeling-co/gravity/internal/config"
	"github.com/fledgeling-co/gravity/internal/edit"
	"github.com/fledgeling-co/gravity/internal/model"
	"github.com/fledgeling-co/gravity/internal/policy"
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

// tuiRunner adapts the canonical tuiTurnController to the legacy tui.Runner
// signature so tests and callers share one loop-wiring implementation.
func tuiRunner(cwd string, newTransport func(id string, allowExternal bool) (model.Transport, error), mcpEnv *runtime.Environment, failover func(error) (model.Transport, string), set tuiSettings, convo *tuiConvo) tui.Runner {
	return newTUITurnController(cwd, newTransport, mcpEnv, failover, set, convo).Start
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
