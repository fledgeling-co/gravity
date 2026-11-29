package tui

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/fledgeling-co/gravity/internal/redact"
	"github.com/fledgeling-co/gravity/internal/runtime"
	"github.com/fledgeling-co/gravity/internal/sandbox"
	"github.com/fledgeling-co/gravity/internal/theme"
)

// --- Test doubles implementing frozen Phase 0 contracts ---------------------

type integrationSessionMgr struct {
	id         string
	title      string
	summaries  []SessionSummary
	turns      []ForkTurnItem
	resumedArg string
	forkTurn   int
	forkName   string
	exportFmt  string
	exportDst  string
	cleared    bool
	stats      ContextStats
}

func (s *integrationSessionMgr) CurrentID() string { return s.id }
func (s *integrationSessionMgr) Title() string     { return s.title }
func (s *integrationSessionMgr) Rename(t string) error {
	s.title = strings.TrimSpace(t)
	return nil
}
func (s *integrationSessionMgr) Clear() error {
	s.cleared = true
	s.title = ""
	return nil
}
func (s *integrationSessionMgr) List(_ bool, _ string) ([]SessionSummary, error) {
	return append([]SessionSummary(nil), s.summaries...), nil
}
func (s *integrationSessionMgr) Resume(idOrTitle string) (string, error) {
	s.resumedArg = idOrTitle
	for _, sum := range s.summaries {
		if sum.ID == idOrTitle || sum.Title == idOrTitle {
			s.id = sum.ID
			s.title = sum.Title
			return "resumed " + sum.ID, nil
		}
	}
	return "resumed " + idOrTitle, nil
}
func (s *integrationSessionMgr) Fork(atTurn int, name string) (string, error) {
	s.forkTurn = atTurn
	s.forkName = name
	return "forked session " + s.id + " → " + name, nil
}
func (s *integrationSessionMgr) Turns() ([]ForkTurnItem, error) {
	return append([]ForkTurnItem(nil), s.turns...), nil
}
func (s *integrationSessionMgr) Export(format, dest string) (string, error) {
	s.exportFmt = format
	s.exportDst = dest
	if dest == "" {
		dest = s.id + "." + format
	}
	return dest, nil
}
func (s *integrationSessionMgr) ContextBreakdown() ContextStats { return s.stats }

type integrationCompletionProvider struct {
	skills map[string]InvokedSkill
	files  []CompletionItem
}

func (p *integrationCompletionProvider) CompleteSlash(prefix string, atStart bool) []CompletionItem {
	var out []CompletionItem
	if atStart {
		for _, c := range allCommands {
			if strings.HasPrefix(c, "/"+prefix) {
				out = append(out, CompletionItem{
					Label:       c,
					InsertText:  c,
					Description: commandHelp[c],
					Kind:        CompletionCommand,
					Source:      "built-in",
				})
			}
		}
	}
	for tok, sk := range p.skills {
		if strings.HasPrefix(strings.TrimPrefix(tok, "/"), prefix) {
			out = append(out, CompletionItem{
				Label:       tok,
				InsertText:  tok,
				Description: sk.Description,
				Kind:        CompletionSkill,
				Source:      sk.Namespace,
			})
		}
	}
	return out
}

func (p *integrationCompletionProvider) CompleteFile(prefix string, _ bool) []CompletionItem {
	var out []CompletionItem
	for _, f := range p.files {
		if strings.Contains(strings.ToLower(f.Label), strings.ToLower(prefix)) {
			out = append(out, f)
		}
	}
	return out
}

func (p *integrationCompletionProvider) ResolveInvokedSkills(prompt string) ([]InvokedSkill, error) {
	var out []InvokedSkill
	for _, tok := range strings.Fields(prompt) {
		if sk, ok := p.skills[tok]; ok {
			out = append(out, sk)
		}
	}
	return out, nil
}

type integrationTurnCtrl struct {
	mu       sync.Mutex
	prompts  []string
	steers   []string
	btwQs    []string
	turn1Ch  chan SessionEvent
	turnCall int
}

func (tc *integrationTurnCtrl) Start(_ context.Context, prompt string) <-chan SessionEvent {
	tc.mu.Lock()
	tc.prompts = append(tc.prompts, prompt)
	tc.turnCall++
	call := tc.turnCall
	tc.mu.Unlock()

	if call == 1 && tc.turn1Ch != nil {
		return tc.turn1Ch
	}
	ch := make(chan SessionEvent, 4)
	ch <- EvText{Text: "reply to: " + prompt}
	ch <- EvDone{Outcome: "done", Text: "reply to: " + prompt}
	close(ch)
	return ch
}

func (tc *integrationTurnCtrl) Steer(msg string) error {
	tc.mu.Lock()
	tc.steers = append(tc.steers, msg)
	tc.mu.Unlock()
	return nil
}

func (tc *integrationTurnCtrl) RunSideQuery(_ context.Context, question string) <-chan SessionEvent {
	tc.mu.Lock()
	tc.btwQs = append(tc.btwQs, question)
	tc.mu.Unlock()
	ch := make(chan SessionEvent, 3)
	ch <- EvText{Text: "Side answer for " + question}
	ch <- EvDone{Outcome: "done", Text: "Side answer for " + question}
	close(ch)
	return ch
}

type integrationMCPMgr struct {
	servers []MCPServerStatus
}

func (m *integrationMCPMgr) Snapshot(_ context.Context, _ bool) []MCPServerStatus {
	return append([]MCPServerStatus(nil), m.servers...)
}
func (m *integrationMCPMgr) SetEnabled(string, bool) error           { return nil }
func (m *integrationMCPMgr) Reconnect(context.Context, string) error { return nil }
func (m *integrationMCPMgr) ApproveProjectServer(string, bool) error { return nil }
func (m *integrationMCPMgr) Login(context.Context, string) (string, error) {
	return "logged in", nil
}
func (m *integrationMCPMgr) Doctor(context.Context) []DoctorCheck { return nil }

type integrationExtV2 struct {
	snap    ExtensionSnapshot
	catalog []CatalogEntry
}

func (e *integrationExtV2) Snapshot() ExtensionSnapshot                     { return e.snap }
func (e *integrationExtV2) SearchCatalog(string) []CatalogEntry             { return e.catalog }
func (e *integrationExtV2) Install(context.Context, string) (string, error) { return "installed", nil }
func (e *integrationExtV2) Uninstall(string) error                          { return nil }
func (e *integrationExtV2) SetEnabled(string, bool) error                   { return nil }
func (e *integrationExtV2) Details(name string) (PluginDetails, error) {
	return PluginDetails{Name: name}, nil
}
func (e *integrationExtV2) UpdateAll(context.Context) (string, error) { return "up to date", nil }
func (e *integrationExtV2) ToggleAutoUpdate() (bool, error) {
	e.snap.AutoUpdate = !e.snap.AutoUpdate
	return e.snap.AutoUpdate, nil
}
func (e *integrationExtV2) Doctor(bool) ([]DoctorCheck, error) {
	return []DoctorCheck{{Name: "store", Status: DoctorOK, Summary: "healthy"}}, nil
}

// --- End-to-end Wave 1 TUI Integration Tests --------------------------------

func TestWave1_SessionRenameResumeForkExportContextCopyTheme(t *testing.T) {
	sm := &integrationSessionMgr{
		id:    "sess-1",
		title: "initial",
		summaries: []SessionSummary{
			{ID: "sess-old", Title: "Auth Refactor", WorkDir: "/repo", Branch: "feat/auth", Turns: 4, Outcome: "done", UpdatedAt: time.Now()},
		},
		turns: []ForkTurnItem{
			{Turn: 1, Prompt: "inspect auth", Outcome: "done"},
			{Turn: 2, Prompt: "refactor middleware", Outcome: "done"},
		},
		stats: ContextStats{
			SystemTokens:   2000,
			CoreToolTokens: 1500,
			HistoryTokens:  3000,
			TotalTokens:    6500,
			BudgetTokens:   128000,
			AutoCompact:    true,
		},
	}

	var oscBuf bytes.Buffer
	var persistedTheme string
	m := New(true,
		WithContext("gemini-test", "ask", "/repo"),
		WithGitBranch("feat/prd-v2"),
		WithSessionManager(sm),
		WithWindowTitle(true, "gravity"),
		WithCopyOptions(CopyOptions{
			TermWriter:   &oscBuf,
			GOOS:         "darwin",
			LookPath:     func(string) (string, error) { return "", os.ErrNotExist },
			RunClipboard: func(context.Context, string, []string, string) error { return nil },
		}),
		WithThemePersist(func(mode string) error {
			persistedTheme = mode
			return nil
		}),
	)
	m = upd(m, tea.WindowSizeMsg{Width: 100, Height: 30})

	// Init emits window title command when enabled.
	if initCmd := m.Init(); initCmd == nil {
		t.Fatal("Init() returned nil when window title enabled")
	}

	// Persistent statusline chrome shows git branch and session title even while idle.
	view := m.View()
	if !strings.Contains(view, "git:feat/prd-v2") || !strings.Contains(view, "initial") {
		t.Fatalf("statusline chrome missing branch/title:\n%s", view)
	}

	// 1. /rename updates SessionManager and returns WindowTitleCmd.
	m = typeStr(m, "/rename Auth Cleanup")
	m, renameCmd := updC(m, tea.KeyMsg{Type: tea.KeyEnter})
	if sm.title != "Auth Cleanup" {
		t.Fatalf("sm.title = %q, want Auth Cleanup", sm.title)
	}
	if renameCmd == nil {
		t.Fatal("/rename did not emit WindowTitleCmd")
	}

	// 2. /resume (no arg) opens ResumePicker; Enter picks & resumes session.
	m = typeStr(m, "/resume")
	m, _ = updC(m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.phase != phaseResumePicker || m.resumePicker == nil {
		t.Fatalf("/resume did not open ResumePicker: phase=%d", m.phase)
	}
	if !strings.Contains(m.View(), "Auth Refactor") {
		t.Fatalf("ResumePicker view missing seeded session:\n%s", m.View())
	}
	m, pickCmd := updC(m, tea.KeyMsg{Type: tea.KeyEnter})
	if pickCmd == nil {
		t.Fatal("Enter in ResumePicker did not emit ResumePickedMsg cmd")
	}
	m, _ = updC(m, pickCmd())
	if m.phase != phaseFirstRun || sm.resumedArg != "sess-old" {
		t.Fatalf("ResumePickedMsg not applied: phase=%d resumedArg=%q", m.phase, sm.resumedArg)
	}

	// 3. /fork --pick branch-x opens ForkTurnPicker; Up+Enter forks at turn 1.
	m = typeStr(m, "/fork --pick branch-x")
	m, _ = updC(m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.phase != phaseForkPicker || m.forkPicker == nil {
		t.Fatalf("/fork --pick did not open ForkTurnPicker: phase=%d", m.phase)
	}
	m, _ = updC(m, tea.KeyMsg{Type: tea.KeyUp}) // turn 2 -> turn 1
	m, forkCmd := updC(m, tea.KeyMsg{Type: tea.KeyEnter})
	if forkCmd == nil {
		t.Fatal("Enter in ForkTurnPicker did not emit ForkTurnPickedMsg cmd")
	}
	m, _ = updC(m, forkCmd())
	if m.phase != phaseFirstRun || sm.forkTurn != 1 || sm.forkName != "branch-x" {
		t.Fatalf("ForkTurnPickedMsg not applied: phase=%d turn=%d name=%q", m.phase, sm.forkTurn, sm.forkName)
	}

	// 4. /export zip /tmp/session.zip calls SessionManager.Export.
	m = typeStr(m, "/export zip /tmp/session.zip")
	m, _ = updC(m, tea.KeyMsg{Type: tea.KeyEnter})
	if sm.exportFmt != "zip" || sm.exportDst != "/tmp/session.zip" {
		t.Fatalf("export = (%q, %q), want (zip, /tmp/session.zip)", sm.exportFmt, sm.exportDst)
	}

	// 5. /context renders bucketed ContextBreakdown.
	m = typeStr(m, "/context")
	m, _ = updC(m, tea.KeyMsg{Type: tea.KeyEnter})
	if !strings.Contains(m.transcriptText(), "context breakdown") || !strings.Contains(m.transcriptText(), "6,500") {
		t.Fatalf("/context missing breakdown:\n%s", m.transcriptText())
	}

	// 6. /copy copies last assistant reply asynchronously via OSC 52.
	m.entries = append(m.entries, entry{kind: entText, text: "Final assistant answer"})
	m = typeStr(m, "/copy")
	m, copyCmd := updC(m, tea.KeyMsg{Type: tea.KeyEnter})
	if copyCmd == nil {
		t.Fatal("/copy did not return async copy cmd")
	}
	m, _ = updC(m, copyCmd())
	if !strings.Contains(oscBuf.String(), "\x1b]52;c;") {
		t.Fatalf("/copy did not write OSC 52 sequence: %q", oscBuf.String())
	}

	// 7. /theme light switches theme live and persists preference.
	m = typeStr(m, "/theme light")
	m, _ = updC(m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.themeMode != theme.ModeLight || persistedTheme != "light" {
		t.Fatalf("/theme light: mode=%q persisted=%q", m.themeMode, persistedTheme)
	}
}

func TestWave1_ComposerV2MultiSkillFileMentionShellEscapeAndCtrlR(t *testing.T) {
	wsDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(wsDir, "README.md"), []byte("# Gravity\nhello world\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	histPath := filepath.Join(t.TempDir(), "prompt_history.jsonl")

	prov := &integrationCompletionProvider{
		skills: map[string]InvokedSkill{
			"/design-craft":      {Token: "/design-craft", Name: "design-craft", Description: "Design polish", Path: "/skills/design/SKILL.md"},
			"/pkg:security-scan": {Token: "/pkg:security-scan", Name: "security-scan", Namespace: "pkg", Description: "Audit code", Path: "/skills/sec/SKILL.md"},
		},
		files: []CompletionItem{
			{Label: "@README.md", InsertText: "@README.md", Description: ".", Kind: CompletionFile, Source: "file"},
		},
	}

	var sentPrompts []string
	runner := func(_ context.Context, prompt string) <-chan SessionEvent {
		sentPrompts = append(sentPrompts, prompt)
		ch := make(chan SessionEvent, 2)
		ch <- EvDone{Outcome: "done", Text: "ack"}
		close(ch)
		return ch
	}

	m := New(true,
		WithContext("gemini-test", "ask", wsDir),
		WithRunner(runner),
		WithCompletionProvider(prov),
		WithPromptHistory(histPath, redact.New()),
		WithShellEscape(ShellEscapeConfig{
			WorkspaceRoot: wsDir,
			Sandbox:       sandbox.Outcome{State: sandbox.StateHostDeclared, CommandsAllowed: true},
			Redactor:      redact.New(),
		}),
	)
	m = upd(m, tea.WindowSizeMsg{Width: 100, Height: 30})

	// 1. Mid-prompt multi-skill `/` + `@file` completion and user-turn injection (TUI-20, TUI-21).
	m = typeStr(m, "use /des")
	if !m.popup.Active() {
		t.Fatal("mid-prompt /des did not open completion popup")
	}
	m, _ = updC(m, tea.KeyMsg{Type: tea.KeyEnter}) // accepts /design-craft without submitting
	if m.running || !strings.Contains(m.ta.Value(), "/design-craft ") {
		t.Fatalf("accepting mid-prompt skill failed: running=%v val=%q", m.running, m.ta.Value())
	}
	m = typeStr(m, "and /pkg:sec")
	m, _ = updC(m, tea.KeyMsg{Type: tea.KeyTab})
	m = typeStr(m, "on @READ")
	if !m.popup.Active() {
		t.Fatal("@READ did not open file completion popup")
	}
	m, _ = updC(m, tea.KeyMsg{Type: tea.KeyEnter})
	if !strings.Contains(m.ta.Value(), "@README.md") {
		t.Fatalf("accepting @file failed: val=%q", m.ta.Value())
	}

	// Submit the multi-skill + @file prompt.
	m, cmd := updC(m, tea.KeyMsg{Type: tea.KeyEnter})
	m = drainTurn(m, cmd)
	if len(sentPrompts) != 1 {
		t.Fatalf("expected 1 prompt sent to runner, got %d", len(sentPrompts))
	}
	got := sentPrompts[0]
	for _, want := range []string{"<invoked_skills>", "/design-craft", "/pkg:security-scan", "<untrusted_context", "# Gravity"} {
		if !strings.Contains(got, want) {
			t.Fatalf("model prompt missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(m.transcriptText(), "<invoked_skills>") {
		t.Fatal("<invoked_skills> leaked into visible user transcript")
	}

	// 2. Path traversal @../outside.txt fails closed without calling model.
	m = typeStr(m, "check @../outside-secret.txt")
	m, _ = updC(m, tea.KeyMsg{Type: tea.KeyEnter})
	if len(sentPrompts) != 1 {
		t.Fatalf("path traversal @../outside-secret.txt was sent to runner (count=%d)", len(sentPrompts))
	}
	if !strings.Contains(m.transcriptText(), "file attachment refused") {
		t.Fatalf("refusal note missing:\n%s", m.transcriptText())
	}
	// Clear the rejected draft before issuing the shell escape.
	m, _ = updC(m, tea.KeyMsg{Type: tea.KeyCtrlC})

	// 3. `!command` shell escape runs with 0 model calls and prints receipt (TUI-22).
	m = typeStr(m, "!echo shell-escape-ok")
	m, escCmd := updC(m, tea.KeyMsg{Type: tea.KeyEnter})
	if escCmd == nil {
		t.Fatal("!echo did not return async shell escape cmd")
	}
	m, _ = updC(m, escCmd())
	if len(sentPrompts) != 1 {
		t.Fatalf("!echo unexpectedly invoked model runner")
	}
	if !strings.Contains(m.transcriptText(), "shell-escape-ok") {
		t.Fatalf("shell escape receipt missing:\n%s", m.transcriptText())
	}

	// 4. `!!command` queues redacted context note into next user turn (TUI-22).
	m = typeStr(m, "!!echo injected-shell-fact")
	m, esc2Cmd := updC(m, tea.KeyMsg{Type: tea.KeyEnter})
	m, _ = updC(m, esc2Cmd())
	m = typeStr(m, "explain the output")
	m, turn2Cmd := updC(m, tea.KeyMsg{Type: tea.KeyEnter})
	m = drainTurn(m, turn2Cmd)
	if len(sentPrompts) != 2 || !strings.Contains(sentPrompts[1], "injected-shell-fact") {
		t.Fatalf("!!command context note not injected into next prompt: %+v", sentPrompts)
	}

	// 5. Persisted prompt history exists at 0600 and Ctrl+R recalls a previous entry (TUI-23).
	fi, err := os.Stat(histPath)
	if err != nil {
		t.Fatalf("prompt history file not written: %v", err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("prompt history mode = %o, want 0600", fi.Mode().Perm())
	}
	m, _ = updC(m, tea.KeyMsg{Type: tea.KeyCtrlR})
	if !m.reverseSearch.Active() {
		t.Fatal("Ctrl+R did not activate reverse search")
	}
	m = typeStr(m, "explain")
	m, _ = updC(m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.ta.Value() != "explain the output" {
		t.Fatalf("Ctrl+R accept = %q, want %q", m.ta.Value(), "explain the output")
	}
}

func TestWave1_StreamingQueueSteerBtwAndFocusNotifications(t *testing.T) {
	turn1Ch := make(chan SessionEvent, 8)
	tc := &integrationTurnCtrl{turn1Ch: turn1Ch}
	q := runtime.NewPromptQueue()

	var termBuf bytes.Buffer
	desktopCalls := 0
	notifier := NewAlertNotifier(NotifyConfig{
		Mode:       NotifyAuto,
		MinSeconds: 0,
		Writer:     &termBuf,
		GOOS:       "darwin",
		ExecCmd: func(context.Context, string, ...string) error {
			desktopCalls++
			return nil
		},
	})
	notifier.SetFocused(true)

	m := New(true,
		WithContext("gemini-test", "auto", "/repo"),
		WithTurnController(tc),
		WithPromptQueue(q),
		WithNotifier(notifier),
	)
	m = upd(m, tea.WindowSizeMsg{Width: 100, Height: 30})

	// Start turn 1 (blocks on turn1Ch).
	m = typeStr(m, "first long task")
	m, _ = updC(m, tea.KeyMsg{Type: tea.KeyEnter})
	if !m.running {
		t.Fatal("turn 1 did not start running")
	}

	// 1. While running: Enter queues a follow-up prompt in FIFO order (TUI-25).
	m = typeStr(m, "queued second task")
	m, _ = updC(m, tea.KeyMsg{Type: tea.KeyEnter})
	if q.Len() != 1 {
		t.Fatalf("PromptQueue len = %d, want 1", q.Len())
	}
	if !strings.Contains(m.View(), "+1 queued") {
		t.Fatalf("statusline missing +1 queued badge:\n%s", m.View())
	}

	// 2. While running: Alt+Enter steers active turn (TUI-25).
	m = typeStr(m, "skip docs for now")
	m, _ = updC(m, tea.KeyMsg{Type: tea.KeyEnter, Alt: true})
	// Also test /steer slash command.
	m = typeStr(m, "/steer run unit tests")
	m, _ = updC(m, tea.KeyMsg{Type: tea.KeyEnter})
	tc.mu.Lock()
	gotSteers := append([]string(nil), tc.steers...)
	tc.mu.Unlock()
	if len(gotSteers) != 2 || gotSteers[0] != "skip docs for now" || gotSteers[1] != "run unit tests" {
		t.Fatalf("steers = %v, want [skip docs for now, run unit tests]", gotSteers)
	}

	// 3. While running: /btw runs a concurrent read-only side query without stopping turn 1 (TUI-26).
	m = typeStr(m, "/btw where is config?")
	m, btwCmd := updC(m, tea.KeyMsg{Type: tea.KeyEnter})
	if !m.running {
		t.Fatal("/btw interrupted the active main turn")
	}
	if !m.btwRunning || btwCmd == nil {
		t.Fatal("/btw did not launch side query")
	}
	m = drainTurn(m, btwCmd)
	if !m.running {
		t.Fatal("main turn should still be running after /btw finished")
	}
	if !strings.Contains(m.transcriptText(), "Side answer for where is config?") {
		t.Fatalf("/btw side-note missing from transcript:\n%s", m.transcriptText())
	}

	// 4. BlurMsg enables desktop alerts; FocusMsg suppresses them (TUI-27).
	m = upd(m, tea.BlurMsg{})
	if notifier.Focused() {
		t.Fatal("BlurMsg did not mark notifier unfocused")
	}

	// 5. Completing turn 1 notifies AND auto-dispatches the queued second prompt!
	m, doneCmd := updC(m, EvDone{Outcome: "done", Text: "first done"})
	if !m.running {
		t.Fatal("queued follow-up prompt was not auto-dispatched when turn 1 finished")
	}
	m = drainTurn(m, doneCmd)
	if m.running {
		t.Fatal("queued turn 2 did not finish")
	}
	tc.mu.Lock()
	gotPrompts := append([]string(nil), tc.prompts...)
	tc.mu.Unlock()
	if len(gotPrompts) != 2 || gotPrompts[1] != "queued second task" {
		t.Fatalf("dispatched prompts = %v, want [first long task, queued second task]", gotPrompts)
	}
	if desktopCalls == 0 {
		t.Fatal("expected unfocused desktop notification on turn completion")
	}

	m = upd(m, tea.FocusMsg{})
	if !notifier.Focused() {
		t.Fatal("FocusMsg did not mark notifier focused")
	}
}

func TestWave1_MCPAndPluginsV2Modals(t *testing.T) {
	mcpMgr := &integrationMCPMgr{
		servers: []MCPServerStatus{
			{Name: "github", Scope: "user", Transport: "http", Endpoint: "https://mcp.example.com", State: MCPStateConnected, Enabled: true, ToolCount: 3, Tools: []string{"list_prs"}},
			{Name: "repo-tool", Scope: "project", Transport: "stdio", Endpoint: "node server.js", State: MCPStatePending, PendingApproval: true},
		},
	}
	extV2 := &integrationExtV2{
		snap: ExtensionSnapshot{
			Marketplaces: []ExtRow{{Name: "official", Detail: "git"}},
			Plugins:      []ExtRow{{Name: "review-kit", Detail: "enabled"}},
			Skills:       []ExtRow{{Name: "design-craft", Detail: "ready"}},
		},
		catalog: []CatalogEntry{
			{Name: "review-kit", Marketplace: "official", Ref: "review-kit@official", Description: "Code review tools", Installed: true, Enabled: true},
		},
	}

	m := New(true,
		WithContext("gemini-test", "ask", "/repo"),
		WithMCPManager(mcpMgr),
		WithExtensionsV2(extV2),
	)
	m = upd(m, tea.WindowSizeMsg{Width: 100, Height: 30})

	// /mcp opens interactive MCPPanel modal; Esc closes back to phaseFirstRun.
	m = typeStr(m, "/mcp")
	m, _ = updC(m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.phase != phaseMCP || m.mcpPanel == nil {
		t.Fatalf("/mcp did not open MCPPanel modal: phase=%d", m.phase)
	}
	mcpView := m.View()
	if !strings.Contains(mcpView, "github") || !strings.Contains(mcpView, "repo-tool") {
		t.Fatalf("/mcp modal missing servers:\n%s", mcpView)
	}
	m, closeCmd := updC(m, tea.KeyMsg{Type: tea.KeyEsc})
	if closeCmd != nil {
		m, _ = updC(m, closeCmd())
	}
	if m.phase != phaseFirstRun || m.mcpPanel != nil {
		t.Fatalf("Esc did not close /mcp modal: phase=%d", m.phase)
	}

	// /plugins opens 4-tab modal; /skills opens Installed tab; /marketplaces opens Marketplaces tab.
	m = typeStr(m, "/plugins")
	m, _ = updC(m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.phase != phasePlugins || m.extSnap.tab != tabExplore {
		t.Fatalf("/plugins: phase=%d tab=%d", m.phase, m.extSnap.tab)
	}
	if pv := m.View(); !strings.Contains(pv, "1 Explore") || !strings.Contains(pv, "4 Doctor") {
		t.Fatalf("/plugins view missing 4-tab bar:\n%s", pv)
	}
	m = upd(m, tea.KeyMsg{Type: tea.KeyEsc})

	m = typeStr(m, "/skills")
	m, _ = updC(m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.phase != phasePlugins || m.extSnap.tab != tabInstalled {
		t.Fatalf("/skills did not open tabInstalled: phase=%d tab=%d", m.phase, m.extSnap.tab)
	}
	m = upd(m, tea.KeyMsg{Type: tea.KeyEsc})

	m = typeStr(m, "/marketplaces")
	m, _ = updC(m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.phase != phasePlugins || m.extSnap.tab != tabMarketplaces {
		t.Fatalf("/marketplaces did not open tabMarketplaces: phase=%d tab=%d", m.phase, m.extSnap.tab)
	}
}

func TestWave1_FirstRunKeyEntryAndLoginRotationPreserveTurnController(t *testing.T) {
	var seenKeys []string
	var activeTC *integrationTurnCtrl
	sink := func(key string) (TurnController, error) {
		seenKeys = append(seenKeys, key)
		tc := &integrationTurnCtrl{turn1Ch: make(chan SessionEvent, 4)}
		activeTC = tc
		return tc, nil
	}

	// 1. First-run key entry wires TurnController so /steer + /btw work immediately.
	m := New(true, WithContext("gemini-test", "ask", "/repo"), WithTurnKeyEntry(sink))
	if !m.showKeyEntry() {
		t.Fatal("expected first-run key capture screen")
	}
	m = typeStr(m, "AIza-first-key")
	m, _ = updC(m, tea.KeyMsg{Type: tea.KeyEnter})
	if len(seenKeys) != 1 || seenKeys[0] != "AIza-first-key" || m.turnCtrl == nil {
		t.Fatalf("first-run key entry failed: keys=%v turnCtrl=%v", seenKeys, m.turnCtrl != nil)
	}

	// Start a turn, steer it, and ask /btw while running.
	m = typeStr(m, "build feature")
	m, _ = updC(m, tea.KeyMsg{Type: tea.KeyEnter})
	if !m.running {
		t.Fatal("turn did not start after first-run key entry")
	}
	m = typeStr(m, "/steer check errors")
	m, _ = updC(m, tea.KeyMsg{Type: tea.KeyEnter})
	m = typeStr(m, "/btw what file?")
	m, btwCmd := updC(m, tea.KeyMsg{Type: tea.KeyEnter})
	m = drainTurn(m, btwCmd)
	if len(activeTC.steers) != 1 || activeTC.steers[0] != "check errors" {
		t.Fatalf("steer after first-run key entry failed: %v", activeTC.steers)
	}
	if len(activeTC.btwQs) != 1 || activeTC.btwQs[0] != "what file?" {
		t.Fatalf("/btw after first-run key entry failed: %v", activeTC.btwQs)
	}
	// End turn 1.
	m, _ = updC(m, EvDone{Outcome: "done", Text: "ok"})

	// 2. /login rotates to a new TurnController; next prompt uses key #2, NOT key #1.
	firstTC := activeTC
	m = typeStr(m, "/login")
	m, _ = updC(m, tea.KeyMsg{Type: tea.KeyEnter})
	m = typeStr(m, "AIza-rotated-key")
	m, _ = updC(m, tea.KeyMsg{Type: tea.KeyEnter})
	if len(seenKeys) != 2 || seenKeys[1] != "AIza-rotated-key" || activeTC == firstTC {
		t.Fatalf("/login did not rotate TurnController: keys=%v", seenKeys)
	}
	m = typeStr(m, "prompt on rotated key")
	m, _ = updC(m, tea.KeyMsg{Type: tea.KeyEnter})
	if len(firstTC.prompts) != 1 {
		t.Fatalf("stale TurnController received prompt after /login rotation: %v", firstTC.prompts)
	}
	if len(activeTC.prompts) != 1 || activeTC.prompts[0] != "prompt on rotated key" {
		t.Fatalf("rotated TurnController did not receive prompt: %v", activeTC.prompts)
	}

	// 3. Legacy WithKeyEntry /login clears stale m.turnCtrl so new Runner is called.
	legacyCalls := 0
	m2 := New(true,
		WithTurnController(&integrationTurnCtrl{}),
		WithKeyEntry(func(string) (Runner, error) {
			return func(context.Context, string) <-chan SessionEvent {
				legacyCalls++
				ch := make(chan SessionEvent, 1)
				ch <- EvDone{Outcome: "done", Text: "legacy"}
				close(ch)
				return ch
			}, nil
		}),
	)
	m2 = typeStr(m2, "/login")
	m2, _ = updC(m2, tea.KeyMsg{Type: tea.KeyEnter})
	m2 = typeStr(m2, "AIza-legacy-key")
	m2, _ = updC(m2, tea.KeyMsg{Type: tea.KeyEnter})
	m2 = typeStr(m2, "hello legacy")
	m2, cmd := updC(m2, tea.KeyMsg{Type: tea.KeyEnter})
	m2 = drainTurn(m2, cmd)
	if legacyCalls != 1 || m2.turnCtrl != nil {
		t.Fatalf("legacy /login did not clear stale turnCtrl: calls=%d turnCtrl=%v", legacyCalls, m2.turnCtrl != nil)
	}
}

func TestWave1_QueuedPastesAndMultilineLeadingSkill(t *testing.T) {
	turn1Ch := make(chan SessionEvent, 4)
	tc := &integrationTurnCtrl{turn1Ch: turn1Ch}
	q := runtime.NewPromptQueue()
	prov := &integrationCompletionProvider{
		skills: map[string]InvokedSkill{
			"/design-craft": {Token: "/design-craft", Name: "design-craft", Description: "Design polish", Path: "/skills/design/SKILL.md"},
		},
	}

	m := New(true,
		WithContext("gemini-test", "auto", "/repo"),
		WithTurnController(tc),
		WithPromptQueue(q),
		WithCompletionProvider(prov),
	)
	m = upd(m, tea.WindowSizeMsg{Width: 100, Height: 30})

	// Turn 1 starts running.
	m = typeStr(m, "turn one")
	m, _ = updC(m, tea.KeyMsg{Type: tea.KeyEnter})

	// Queue prompt #1 with pasted text (CTX-9) and prompt #2 with a different paste,
	// plus prompt #3 that gets cancelled via Esc.
	m = typeStr(m, "check ")
	m = upd(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("PASTE_ONE_SECRET"), Paste: true})
	m, _ = updC(m, tea.KeyMsg{Type: tea.KeyEnter})

	m = typeStr(m, "check ")
	m = upd(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("PASTE_TWO_SECRET"), Paste: true})
	m, _ = updC(m, tea.KeyMsg{Type: tea.KeyEnter})

	m = typeStr(m, "drop ")
	m = upd(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("CANCELLED_PASTE"), Paste: true})
	m, _ = updC(m, tea.KeyMsg{Type: tea.KeyEnter})
	// Cancel queued #3 via Esc on empty composer; its saved paste must also be cleared.
	m, _ = updC(m, tea.KeyMsg{Type: tea.KeyEsc})
	if q.Len() != 2 || len(m.queuedPastes) != 2 {
		t.Fatalf("after cancelling queued #3: q.Len=%d queuedPastes=%d", q.Len(), len(m.queuedPastes))
	}

	// Finish turn 1 -> queued #1 and #2 auto-dispatch sequentially, BOTH preserving <pasted_content>!
	m, cmd := updC(m, EvDone{Outcome: "done", Text: "one done"})
	m = drainTurn(m, cmd)

	tc.mu.Lock()
	prompts := append([]string(nil), tc.prompts...)
	tc.mu.Unlock()
	if len(prompts) != 3 {
		t.Fatalf("expected 3 prompts dispatched, got %d: %v", len(prompts), prompts)
	}
	if !strings.Contains(prompts[1], "<pasted_content") || !strings.Contains(prompts[1], "PASTE_ONE_SECRET") {
		t.Fatalf("queued prompt #1 lost CTX-9 paste framing: %q", prompts[1])
	}
	if !strings.Contains(prompts[2], "<pasted_content") || !strings.Contains(prompts[2], "PASTE_TWO_SECRET") {
		t.Fatalf("queued prompt #2 lost CTX-9 paste framing: %q", prompts[2])
	}

	// Multiline leading `/skill\nrest of prompt` must invoke skill, NOT print "unknown command".
	m.ta.SetValue("/design-craft\nreview the footer spacing")
	m.popup.Close()
	m, cmd2 := updC(m, tea.KeyMsg{Type: tea.KeyEnter})
	m = drainTurn(m, cmd2)
	tc.mu.Lock()
	lastPrompt := tc.prompts[len(tc.prompts)-1]
	tc.mu.Unlock()
	if !strings.Contains(lastPrompt, "<invoked_skills>") || !strings.Contains(lastPrompt, "/design-craft") {
		t.Fatalf("multiline leading /skill did not resolve <invoked_skills>: %q", lastPrompt)
	}
	if strings.Contains(m.transcriptText(), "unknown command") {
		t.Fatalf("multiline leading /skill hit unknown command:\n%s", m.transcriptText())
	}
}
