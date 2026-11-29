package tui

import (
	"bytes"
	"context"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/fledgeling-co/gravity/internal/redact"
	"github.com/fledgeling-co/gravity/internal/theme"
	tuistrings "github.com/fledgeling-co/gravity/internal/tui/strings"
	"github.com/fledgeling-co/gravity/internal/usage"
)

// Regression b6-002: untrusted dynamic fields across renderTool, approvalBlock,
// renderOutcome, viewPalette, viewPicker, authStatus, and rightShelf must strip
// 7-bit/8-bit ANSI/OSC/C1/BiDi escapes before rendering.
func TestWaveB_SanitizesUntrustedDynamicRenderFields(t *testing.T) {
	poison := "safe\x1b]52;c;ZXY=\x07\x1b[31m\u009b2J\u009d0;pwn\u009c\u202eok"
	assertClean := func(label, out string) {
		t.Helper()
		for _, r := range out {
			if (r < 0x20 && r != '\n') || r == 0x7f || (r >= 0x80 && r <= 0x9f) || r == 0x202e {
				t.Fatalf("%s leaked control/bidi rune U+%04X: %q", label, r, out)
			}
		}
		for _, frag := range []string{"]52;", "[31m", "2J", "pwn", "ZXY="} {
			if strings.Contains(out, frag) {
				t.Fatalf("%s leaked escape fragment %q:\n%s", label, frag, out)
			}
		}
	}

	m := sized(100, 30,
		WithContext("gemini\x1b[31m-4", "ask", "/tmp"),
		WithCommands(map[string]MarkdownCommand{
			"/evil\x1b]0;pwn\x07cmd": {
				Description: "desc\x1b]52;c;ZXY=\x07clean",
				Body:        "hello",
			},
		}),
	)
	m.caps.NoColor = true
	m.st = theme.NewStyles(m.caps)
	m.think = "high\u009b31m"

	// 1. renderTool unknown MCP tool name.
	toolLines := strings.Join(m.renderTool(&toolEntry{name: "mcp:" + poison, output: "ok"}, 80), "\n")
	assertClean("renderTool", toolLines)
	if !strings.Contains(toolLines, "mcp:safeok") {
		t.Errorf("renderTool dropped printable name: %q", toolLines)
	}

	// 2. approvalBlock unknown MCP tool name.
	m.approval = &approvalState{
		ev:   EvApproval{Tool: "mcp:" + poison, Subject: "arg", Reply: make(chan ApprovalDecision, 1)},
		opts: []ApprovalDecision{ApproveOnce, Decline},
	}
	appLines := strings.Join(m.approvalBlock(80), "\n")
	assertClean("approvalBlock", appLines)
	m.approval = nil

	// 3. renderOutcome Outcome / Reason / Verified.
	outLines := strings.Join(m.renderOutcome(&EvDone{
		Outcome:  "custom" + poison,
		Reason:   "why" + poison,
		Verified: "go test " + poison,
	}), "\n")
	assertClean("renderOutcome", outLines)

	// 4. viewPalette Markdown command name and description.
	m.palette = []string{"/evil\x1b]0;pwn\x07cmd"}
	m.paletteIdx = 0
	palView := m.viewPalette()
	assertClean("viewPalette", palView)
	if !strings.Contains(palView, "descclean") {
		t.Errorf("viewPalette lost sanitized description: %q", palView)
	}
	m.palette = nil

	// 5. viewPicker filter, Label, Detail.
	m.picker = &picker{
		title:  "pick",
		filter: "f" + poison,
		items: []pickItem{{
			Label:  "lbl" + poison,
			Detail: "det" + poison,
			Value:  "v",
		}},
	}
	// Empty filter check shows items; non-empty filter shows filter header.
	assertClean("viewPicker(filter)", m.viewPicker())
	m.picker.filter = ""
	assertClean("viewPicker(items)", m.viewPicker())
	m.picker = nil

	// 6. authStatus in key-entry footer.
	m.capturingKey = true
	m.authStatus = "auth failed: " + poison
	assertClean("authStatus", strings.Join(m.footerLines(), "\n"))
	m.capturingKey = false

	// 7. rightShelf m.model and m.think.
	assertClean("rightShelf", m.rightShelf(false))
}

// Regression b6-003: all three resume paths (ResumePickedMsg, AgentsDashOpenMsg,
// /resume <arg>) must reset autoApprove, pendingShellNotes, metrics, mediaTray,
// suggestions, and clearBoundary; ResumePickedMsg and AgentsDashOpenMsg must
// refuse while m.running == true.
func TestWaveB_ResumeResetsSessionStateAndRejectsMidTurn(t *testing.T) {
	dirtyModel := func() (Model, *integrationSessionMgr, *context.CancelFunc, *bool) {
		sm := &integrationSessionMgr{
			id:    "sess-old",
			title: "Old Session",
			summaries: []SessionSummary{
				{ID: "sess-old", Title: "Old Session"},
				{ID: "sess-new", Title: "New Session"},
			},
		}
		sc := NewSuggestionController(SuggestionConfig{Enabled: true})
		sc.OnTurnComplete(TurnSignals{EditedFiles: 1, Outcome: "done"}, "u", "a")
		m := sized(100, 30,
			WithSessionManager(sm),
			WithPromptSuggestions(sc),
		)
		m.autoApprove = true
		m.pendingShellNotes = []string{"<untrusted_context>secret note</untrusted_context>"}
		m.sessionTokens = 9999
		m.sessionCost = 1.23
		m.contextPct = 42
		m.lastInputTokens = 5000
		m.lastCachedTokens = 1000
		m.lastUserPrompt = "old prompt"
		m.lastAssistantText = "old reply"
		m.turnRanDiff = true
		m.turnTestsFailed = true
		m.turnTestsPassed = true
		m.turnCreatedPlan = true
		m.entries = append(m.entries, entry{kind: entText, text: "old assistant text"})
		if _, err := m.mediaTray.AddBytes([]byte("%PDF-1.4\n%%EOF\n"), "spec.pdf"); err != nil {
			t.Fatalf("AddBytes: %v", err)
		}
		btwCanceled := false
		_, rawCancel := context.WithCancel(context.Background())
		var cancelFn context.CancelFunc = func() {
			btwCanceled = true
			rawCancel()
		}
		m.btwRunning = true
		m.btwCancel = cancelFn
		return m, sm, &cancelFn, &btwCanceled
	}

	assertCleanState := func(t *testing.T, label string, m Model, btwCanceled bool) {
		t.Helper()
		if m.autoApprove {
			t.Errorf("%s: autoApprove was not reset", label)
		}
		if len(m.pendingShellNotes) != 0 {
			t.Errorf("%s: pendingShellNotes was not cleared: %v", label, m.pendingShellNotes)
		}
		if m.sessionTokens != 0 || m.sessionCost != 0 || m.contextPct != 0 || m.lastInputTokens != 0 || m.lastCachedTokens != 0 {
			t.Errorf("%s: session metrics not zeroed: tok=%d cost=%v ctx=%d in=%d cached=%d",
				label, m.sessionTokens, m.sessionCost, m.contextPct, m.lastInputTokens, m.lastCachedTokens)
		}
		if m.lastUserPrompt != "" || m.lastAssistantText != "" {
			t.Errorf("%s: prompt/reply state not cleared: %q / %q", label, m.lastUserPrompt, m.lastAssistantText)
		}
		if m.turnRanDiff || m.turnTestsFailed || m.turnTestsPassed || m.turnCreatedPlan {
			t.Errorf("%s: turn* flags not cleared", label)
		}
		if m.mediaTray.Count() != 0 {
			t.Errorf("%s: mediaTray not cleared: count=%d", label, m.mediaTray.Count())
		}
		if m.suggestions.GhostText() != "" {
			t.Errorf("%s: suggestions not dismissed: %q", label, m.suggestions.GhostText())
		}
		if !btwCanceled || m.btwRunning {
			t.Errorf("%s: active /btw was not cancelled", label)
		}
		if _, ok := m.LastAssistantText(); ok {
			t.Errorf("%s: LastAssistantText leaked prior session text", label)
		}
	}

	// Path 1: ResumePickedMsg
	m1, _, _, c1 := dirtyModel()
	m1, _ = updC(m1, ResumePickedMsg{Session: SessionSummary{ID: "sess-new", Title: "New Session"}})
	assertCleanState(t, "ResumePickedMsg", m1, *c1)

	// Path 2: AgentsDashOpenMsg
	m2, _, _, c2 := dirtyModel()
	m2, _ = updC(m2, AgentsDashOpenMsg{Item: AgentSessionItem{ID: "sess-new", Title: "New Session"}})
	assertCleanState(t, "AgentsDashOpenMsg", m2, *c2)

	// Path 3: /resume <arg>
	m3, _, _, c3 := dirtyModel()
	m3 = typeStr(m3, "/resume sess-new")
	m3, _ = updC(m3, tea.KeyMsg{Type: tea.KeyEnter})
	assertCleanState(t, "/resume <arg>", m3, *c3)

	// Mid-turn refusal on ResumePickedMsg and AgentsDashOpenMsg when m.running == true.
	for _, tc := range []struct {
		name string
		msg  tea.Msg
	}{
		{"ResumePickedMsg", ResumePickedMsg{Session: SessionSummary{ID: "sess-new"}}},
		{"AgentsDashOpenMsg", AgentsDashOpenMsg{Item: AgentSessionItem{ID: "sess-new"}}},
	} {
		mr, sm, _, _ := dirtyModel()
		mr.running = true
		mr, _ = updC(mr, tc.msg)
		if sm.resumedArg != "" {
			t.Fatalf("%s while running mutated active session to %q", tc.name, sm.resumedArg)
		}
		if !mr.autoApprove {
			t.Fatalf("%s refused mid-turn should leave running session intact", tc.name)
		}
	}
}

// Regression b6-005: /copy must redact secrets before writing to OS clipboard
// and OSC 52; /clear must isolate LastAssistantText even with committed entries,
// cancel active /btw and drop late /btw events, and reset turn* flags.
func TestWaveB_CopyRedactsSecretsAndClearIsolatesState(t *testing.T) {
	secret := "AIzaSyA1234567890abcdefghijklmnopqrstuv"
	customSecret := "CUSTOM_LITERAL_CRED_987654321"
	red := redact.New()
	red.AddLiteral(customSecret)

	var oscBuf bytes.Buffer
	var clipGot string
	m := sized(100, 30,
		WithCopyOptions(CopyOptions{
			TermWriter: &oscBuf,
			GOOS:       "darwin",
			LookPath:   func(string) (string, error) { return "/usr/bin/pbcopy", nil },
			RunClipboard: func(_ context.Context, _ string, _ []string, input string) error {
				clipGot = input
				return nil
			},
		}),
	)
	m.redactor = red
	m.entries = append(m.entries, entry{kind: entText, text: "Use key " + secret + " and " + customSecret})
	m = typeStr(m, "/copy")
	m, cmd := updC(m, tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("/copy returned nil cmd")
	}
	m, _ = updC(m, cmd())

	if strings.Contains(clipGot, secret) || strings.Contains(clipGot, customSecret) {
		t.Fatalf("unredacted secret reached OS clipboard: %q", clipGot)
	}
	if !strings.Contains(clipGot, "[redacted]") {
		t.Fatalf("expected [redacted] in OS clipboard: %q", clipGot)
	}
	// Decode OSC 52 payload too and verify no secret leaked there.
	osc := oscBuf.String()
	const prefix = "\x1b]52;c;"
	if !strings.HasPrefix(osc, prefix) || !strings.HasSuffix(osc, "\x07") {
		t.Fatalf("unexpected OSC 52 sequence: %q", osc)
	}
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimSuffix(strings.TrimPrefix(osc, prefix), "\x07"))
	if err != nil {
		t.Fatalf("decode OSC 52: %v", err)
	}
	if strings.Contains(string(decoded), secret) || strings.Contains(string(decoded), customSecret) {
		t.Fatalf("unredacted secret reached OSC 52 clipboard: %q", string(decoded))
	}

	// Simulate committed scrollback before /clear + in-flight /btw + dirty turn* flags.
	m.committed = len(m.entries)
	m.lastUserPrompt = "u"
	m.lastAssistantText = "a"
	m.turnRanDiff = true
	m.turnTestsFailed = true
	m.turnTestsPassed = true
	m.turnCreatedPlan = true
	btwCh := make(chan SessionEvent, 2)
	btwCtx, btwCancel := context.WithCancel(context.Background())
	m.btwRunning = true
	m.btwCancel = btwCancel
	m.btwCh = btwCh
	m.btwQuestion = "stale q"

	m = typeStr(m, "/clear")
	m, _ = updC(m, tea.KeyMsg{Type: tea.KeyEnter})
	if btwCtx.Err() == nil {
		t.Fatal("/clear did not cancel active /btw context")
	}
	if m.btwRunning || m.lastUserPrompt != "" || m.lastAssistantText != "" ||
		m.turnRanDiff || m.turnTestsFailed || m.turnTestsPassed || m.turnCreatedPlan {
		t.Fatalf("/clear left stale state behind")
	}
	if got, ok := m.LastAssistantText(); ok {
		t.Fatalf("LastAssistantText leaked pre-/clear committed entry: %q", got)
	}
	// Late event from the abandoned /btw channel must NOT render into cleared transcript.
	beforeEntries := len(m.entries)
	m, _ = updC(m, btwEventMsg{ev: EvDone{Outcome: "done", Text: "stale btw"}, ch: btwCh})
	close(btwCh)
	if len(m.entries) != beforeEntries {
		t.Fatalf("late abandoned /btw event rendered into cleared transcript")
	}
}

type stubPTTVoice struct {
	recording bool
	canceled  bool
}

func (s *stubPTTVoice) Available() error                                   { return nil }
func (s *stubPTTVoice) Transcribe(context.Context, string) (string, error) { return "", nil }
func (s *stubPTTVoice) Enabled() bool                                      { return true }
func (s *stubPTTVoice) Recording() bool                                    { return s.recording }
func (s *stubPTTVoice) Start(context.Context) error                        { s.recording = true; return nil }
func (s *stubPTTVoice) StopAndTranscribe(context.Context) (string, error) {
	s.recording = false
	return "", nil
}
func (s *stubPTTVoice) Cancel() { s.recording = false; s.canceled = true }

// Regression b6-006: Ctrl+C declining an approval while voice recording, a
// modal phase, reverse search, or non-empty input is active MUST resume
// waitForEvent(m.evCh) so the TUI never wedges in m.running == true.
func TestWaveB_CtrlCApprovalDeclineResumesEventPumpAcrossAllOverlays(t *testing.T) {
	scenarios := []struct {
		name  string
		setup func(*Model)
	}{
		{"voice_recording", func(m *Model) {
			v := &stubPTTVoice{recording: true}
			m.voice = v
			m.voiceRecording = true
		}},
		{"modal_mcp", func(m *Model) { m.phase = phaseMCP }},
		{"modal_diff", func(m *Model) { m.phase = phaseDiff }},
		{"modal_plugins", func(m *Model) { m.phase = phasePlugins }},
		{"modal_agents", func(m *Model) { m.phase = phaseAgentsDash }},
		{"reverse_search", func(m *Model) {
			h := NewPromptHistory(filepath.Join(t.TempDir(), "h.jsonl"), redact.New())
			_ = h.Add("alpha", "/tmp")
			m.reverseSearch.Open(h, "")
		}},
		{"non_empty_input", func(m *Model) {
			m.ta.SetValue("draft prompt")
			m.cancel = nil // forces branch to fall through past running+cancel into non-empty input
		}},
	}

	for _, sc := range scenarios {
		t.Run(sc.name, func(t *testing.T) {
			m := sized(100, 30)
			evCh := make(chan SessionEvent, 2)
			replyCh := make(chan ApprovalDecision, 1)
			m.running = true
			m.evCh = evCh
			_, cancel := context.WithCancel(context.Background())
			defer cancel()
			m.cancel = cancel
			m.approval = &approvalState{
				ev:   EvApproval{Tool: "run_command", Subject: "ls", Reply: replyCh},
				opts: []ApprovalDecision{ApproveOnce, Decline},
			}
			sc.setup(&m)

			m, cmd := updC(m, tea.KeyMsg{Type: tea.KeyCtrlC})
			select {
			case got := <-replyCh:
				if got != Decline {
					t.Fatalf("approval decision = %v, want Decline", got)
				}
			default:
				t.Fatal("Ctrl+C did not send Decline to approval Reply channel")
			}
			if m.approval != nil {
				t.Fatal("approval was not cleared")
			}
			if cmd == nil {
				t.Fatalf("%s: Ctrl+C returned nil tea.Cmd — event pump wedged!", sc.name)
			}
			// Feed EvDone onto evCh and prove the returned cmd reads it and ends the turn.
			evCh <- EvDone{Outcome: "done", Text: "finished"}
			close(evCh)
			msg := runCmd(cmd, time.Second)
			if msg == nil {
				t.Fatalf("%s: returned cmd did not read from evCh", sc.name)
			}
			m, _ = updC(m, msg)
			if m.running {
				t.Fatalf("%s: turn remained wedged in m.running == true", sc.name)
			}
		})
	}
}

type blockingDashStore struct {
	mu            sync.Mutex
	gate          chan struct{}
	deadlinesSeen int
	items         []AgentSessionItem
}

func (b *blockingDashStore) recordCtx(ctx context.Context) {
	if _, ok := ctx.Deadline(); ok {
		b.mu.Lock()
		b.deadlinesSeen++
		b.mu.Unlock()
	}
}

func (b *blockingDashStore) List(ctx context.Context) ([]AgentSessionItem, error) {
	b.recordCtx(ctx)
	if b.gate != nil {
		<-b.gate
	}
	return append([]AgentSessionItem(nil), b.items...), nil
}

func (b *blockingDashStore) SetSettled(ctx context.Context, _ string, _ bool) error {
	b.recordCtx(ctx)
	if b.gate != nil {
		<-b.gate
	}
	return nil
}

func (b *blockingDashStore) SetSnoozed(ctx context.Context, _ string, _ time.Time) error {
	b.recordCtx(ctx)
	if b.gate != nil {
		<-b.gate
	}
	return nil
}

func (b *blockingDashStore) Stop(ctx context.Context, _ string) error {
	b.recordCtx(ctx)
	if b.gate != nil {
		<-b.gate
	}
	return nil
}

func (b *blockingDashStore) SubagentThreads(ctx context.Context, _ string) ([]SubagentThread, error) {
	b.recordCtx(ctx)
	if b.gate != nil {
		<-b.gate
	}
	return nil, nil
}

type blockingBgMgr struct {
	gate     chan struct{}
	attached bool
}

func (b *blockingBgMgr) List(context.Context) ([]BgSessionInfo, error)     { return nil, nil }
func (b *blockingBgMgr) Stop(context.Context, string) error                { return nil }
func (b *blockingBgMgr) Logs(context.Context, string, int) (string, error) { return "", nil }
func (b *blockingBgMgr) Attach(ctx context.Context, id string) (string, error) {
	<-b.gate
	b.attached = true
	return "attached " + id, nil
}

type blockingExtV2 struct {
	fakeExtV2
	gate chan struct{}
}

func (b *blockingExtV2) Install(ctx context.Context, ref string) (string, error) {
	<-b.gate
	return b.fakeExtV2.Install(ctx, ref)
}

func (b *blockingExtV2) UpdateAll(ctx context.Context) (string, error) {
	<-b.gate
	return b.fakeExtV2.UpdateAll(ctx)
}

// Regression b6-008: /diff, /copy, /plugins install/update, AgentsDash RPCs
// (with bounded ctx deadlines), and bgMgr.Attach must not block Bubble Tea's
// Update loop.
func TestWaveB_AsyncIOUpdateNeverBlocks(t *testing.T) {
	// 1. AgentsDash RPCs return cmds without blocking and every call gets a ctx deadline.
	items := []AgentSessionItem{{
		ID:       "bg-async-1",
		Title:    "Async task",
		Status:   "running",
		Detached: true,
	}}
	store := &blockingDashStore{items: items}
	d := NewAgentsDash(store, WithDashTheme(theme.Caps{NoColor: true}, theme.ModeDark))
	// Enable blocking gate AFTER initial load.
	gate := make(chan struct{})
	store.gate = gate

	d, cmdRefresh := dashSendKey(d, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'r'}})
	d, cmdSettle := dashSendKey(d, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'s'}})
	d, cmdStop := dashSendKey(d, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'x'}})
	d, cmdThreads := dashSendKey(d, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'t'}})
	if cmdRefresh == nil || cmdSettle == nil || cmdStop == nil || cmdThreads == nil {
		t.Fatalf("expected async cmds from AgentsDash: r=%v s=%v x=%v t=%v", cmdRefresh, cmdSettle, cmdStop, cmdThreads)
	}
	close(gate)
	for _, c := range []tea.Cmd{cmdRefresh, cmdSettle, cmdStop, cmdThreads} {
		nm, _ := d.Update(c())
		d = nm.(AgentsDash)
	}
	// Initial List + 4 async calls = 5 calls, all with ctx.Deadline()!
	if store.deadlinesSeen < 5 {
		t.Fatalf("expected >= 5 bounded ctx deadlines on AgentsDashStore, got %d", store.deadlinesSeen)
	}

	// 2. /plugins Install & UpdateAll do not block Update.
	extGate := make(chan struct{})
	ext := &blockingExtV2{fakeExtV2: *sampleFakeV2(), gate: extGate}
	mExt := sized(100, 30, WithExtensionsV2(ext))
	mExt.ta.SetValue("/plugins")
	mExt, _ = mExt.send()
	// Row 1 (sec-scan) is uninstalled.
	mExt = upd(mExt, tea.KeyMsg{Type: tea.KeyDown})
	mExt, installCmd := updC(mExt, tea.KeyMsg{Type: tea.KeySpace})
	mExt, updateCmd := updC(mExt, runes("u"))
	if installCmd == nil || updateCmd == nil {
		t.Fatalf("expected async cmds for /plugins install/update: install=%v update=%v", installCmd, updateCmd)
	}
	close(extGate)
	mExt = upd(mExt, installCmd())
	mExt = upd(mExt, updateCmd())
	if !ext.catalog[1].Installed || ext.updated != 1 {
		t.Fatalf("async /plugins install/update did not complete: installed=%v updated=%d", ext.catalog[1].Installed, ext.updated)
	}

	// 3. Detached AgentsDashOpenMsg dispatches bgMgr.Attach asynchronously.
	bgGate := make(chan struct{})
	bg := &blockingBgMgr{gate: bgGate}
	mBg := sized(100, 30, WithBgSessionManager(bg))
	mBg, attachCmd := updC(mBg, AgentsDashOpenMsg{Item: AgentSessionItem{ID: "bg-1", Detached: true}})
	if attachCmd == nil {
		t.Fatal("AgentsDashOpenMsg(Detached) returned nil cmd")
	}
	if bg.attached {
		t.Fatal("bgMgr.Attach ran synchronously inside Update")
	}
	close(bgGate)
	mBg, _ = updC(mBg, attachCmd())
	if !bg.attached || !strings.Contains(mBg.transcriptText(), "attached bg-1") {
		t.Fatalf("async bgMgr.Attach did not complete cleanly: attached=%v transcript=%q", bg.attached, mBg.transcriptText())
	}

	// 4. /diff returns a single async tea.Cmd whose message opens DiffView.
	repo := initDiffTestRepo(t)
	_ = os.WriteFile(filepath.Join(repo, "app.go"), []byte("package app\nvar x = 2\n"), 0o644)
	mDiff := sized(100, 30, WithContext("gemini-4", "ask", repo))
	mDiff = typeStr(mDiff, "/diff")
	mDiff, diffCmd := updC(mDiff, tea.KeyMsg{Type: tea.KeyEnter})
	if mDiff.phase == phaseDiff {
		t.Fatal("/diff opened synchronously instead of via async tea.Cmd")
	}
	if diffCmd == nil {
		t.Fatal("/diff returned nil tea.Cmd")
	}
	mDiff, _ = updC(mDiff, diffCmd())
	if mDiff.phase != phaseDiff || !strings.Contains(mDiff.View(), "app.go") {
		t.Fatalf("/diff async completion did not open DiffView: phase=%v", mDiff.phase)
	}
}

// Regression b6-009: model text in streaming m.cur, committed entText, and /btw
// must NOT be pre-stripped by clean() before mdCache.renderMode; full escape
// sequences must be removed without leaking parameter text like "[31m".
func TestWaveB_MarkdownRenderStripsFullEscapesWithoutParameterLeak(t *testing.T) {
	poison := "hello \x1b[31mred\x1b[0m and \x1b]52;c;evil\x07world \u009b32mgreen"
	m := sized(100, 30)
	m.caps.NoColor = true
	m.st = theme.NewStyles(m.caps)

	// 1. Committed entText entry
	outEntry := strings.Join(m.renderEntry(entry{kind: entText, text: poison}, 80), "\n")
	// 2. Committed entBtw entry
	outBtw := strings.Join(m.renderEntry(entry{kind: entBtw, sub: "q", text: poison}, 80), "\n")
	// 3. Streaming m.cur + m.btwBuf in liveLines
	m.cur.WriteString(poison)
	m.btwRunning = true
	m.btwQuestion = "q"
	m.btwBuf.WriteString(poison)
	outLive := strings.Join(m.liveLines(), "\n")

	for name, out := range map[string]string{
		"entText":   outEntry,
		"entBtw":    outBtw,
		"liveLines": outLive,
	} {
		for _, leaked := range []string{"[31m", "[0m", "]52;c;evil", "32m", "\x1b", "\x07"} {
			if strings.Contains(out, leaked) {
				t.Fatalf("%s leaked escape parameter fragment %q:\n%s", name, leaked, out)
			}
		}
		if !strings.Contains(out, "hello red and world green") {
			t.Fatalf("%s lost clean printable text:\n%s", name, out)
		}
	}
}

// Regression b6-010: Model.cursorRune must use LineInfo().ColumnOffset (rune
// offset) rather than CharOffset (display cell width) so wide CJK/emoji runes
// before a / or @ completion trigger never corrupt token extraction or splicing.
func TestWaveB_CursorRuneUsesColumnOffsetWithWideCJKAndEmoji(t *testing.T) {
	m := sized(80, 24)
	for _, tc := range []struct {
		text        string
		wantTrigger TriggerKind
		wantQuery   string
	}{
		{"修复 @internal/tui/app.go", TriggerFile, "internal/tui/app.go"},
		{"🔍 /des", TriggerSlash, "des"},
	} {
		// Place cursor mid-line right after the trigger token (with trailing text
		// so cursor is NOT at the end of the line, where clampInt would mask overcount!).
		full := tc.text + " trailing"
		target := len([]rune(tc.text))
		m.setValueAndCursor(full, target)
		got := m.cursorRune()
		if got != target {
			t.Fatalf("%q: cursorRune() = %d, want %d (wide-rune ColumnOffset bug)", full, got, target)
		}
		tok, ok := ExtractCompletionToken(full, got)
		if !ok || tok.Kind != tc.wantTrigger || tok.Prefix != tc.wantQuery {
			t.Fatalf("%q @ %d: ExtractCompletionToken = (%+v, %v), want kind=%v prefix=%q",
				full, got, tok, ok, tc.wantTrigger, tc.wantQuery)
		}
	}
}

// Regression b6-013: expanded run_command receipt must not double-style+clean
// status (leaking literal "[38;2;...m"), and narrow width 24 must keep collapsed
// tool result summaries non-empty.
func TestWaveB_RenderToolExpandedBashStatusAndNarrowWidth(t *testing.T) {
	m := sized(80, 24)
	m.caps = theme.Caps{TrueColor: true, NoColor: false}
	m.st = theme.NewStylesForMode(m.caps, theme.ModeDark)

	tEntry := &toolEntry{
		name:     "run_command",
		args:     map[string]any{"command": "echo hi"},
		output:   "exit 0\n--- output ---\nhi\n",
		expanded: true,
	}
	expanded := strings.Join(m.renderTool(tEntry, 80), "\n")
	plain := ansi.Strip(expanded)
	if strings.Contains(plain, "[38;") || strings.Contains(plain, "[0m") {
		t.Fatalf("expanded run_command leaked literal SGR text:\n%q", plain)
	}
	if !strings.Contains(plain, "exit 0") {
		t.Fatalf("expanded run_command missing exit 0 status:\n%q", plain)
	}

	// Narrow minimum width 24: collapsed tool summary must NOT truncate to empty string.
	collapsed := &toolEntry{
		name:   "run_command",
		args:   map[string]any{"command": "go test ./..."},
		output: "exit 0\n--- output ---\nok\n",
	}
	narrow := strings.Join(m.renderTool(collapsed, 24), "\n")
	plainNarrow := ansi.Strip(narrow)
	if !strings.Contains(plainNarrow, "  ⎿  ok") {
		t.Fatalf("width=24 collapsed tool summary was blanked:\n%q", plainNarrow)
	}
}

// Regression b6-014: light theme must style markdown, okStyle/errStyle/warnStyle,
// and renderDiff with WCAG-AA Light* tokens, and mdCache must key on polarity.
func TestWaveB_LightThemeMarkdownStatusAndInlineDiff(t *testing.T) {
	// 1. WCAG-AA contrast of light markdown colors on LightSurface / LightCodeBG.
	for name, pair := range map[string][2]theme.Color{
		"body":    {theme.LightText, theme.LightSurface},
		"heading": {theme.LightTextStrong, theme.LightSurface},
		"dim":     {theme.LightTextDim, theme.LightSurface},
		"link":    {theme.LightAccent, theme.LightSurface},
		"code":    {theme.LightTextStrong, theme.LightCodeBG},
		"ok":      {theme.LightOK, theme.LightSurface},
		"warn":    {theme.LightWarn, theme.LightSurface},
		"danger":  {theme.LightDanger, theme.LightSurface},
	} {
		ratio := theme.ContrastRatio(pair[0], pair[1])
		if ratio < theme.ContrastBodyText {
			t.Errorf("light token %s (%s on %s): contrast %.2f < %.1f", name, pair[0].Hex(), pair[1].Hex(), ratio, theme.ContrastBodyText)
		}
	}

	// 2. newMDStyles uses Light* tokens for light mode and mdCache keys on polarity.
	darkSt := newMDStyles(false, false)
	lightSt := newMDStyles(false, true)
	if lightSt.body.GetForeground() != theme.LightText.Lip() ||
		lightSt.heading.GetForeground() != theme.LightTextStrong.Lip() ||
		lightSt.code.GetBackground() != theme.LightCodeBG.Lip() ||
		lightSt.link.GetForeground() != theme.LightAccent.Lip() {
		t.Fatalf("light mdStyles did not use theme.Light* tokens: body=%v heading=%v codeBG=%v link=%v",
			lightSt.body.GetForeground(), lightSt.heading.GetForeground(), lightSt.code.GetBackground(), lightSt.link.GetForeground())
	}
	if darkSt.heading.GetForeground() == lightSt.heading.GetForeground() {
		t.Fatalf("dark and light markdown heading foregrounds are identical: %v", lightSt.heading.GetForeground())
	}
	c := newMDCache()
	doc := "# Heading\n\nBody with `code` and [link](https://example.com)"
	_ = c.renderMode(doc, 60, false, false)
	_ = c.renderMode(doc, 60, false, true)
	if len(c.entries) != 2 {
		t.Fatalf("mdCache did not key on theme polarity: len(entries)=%d, want 2", len(c.entries))
	}

	// 3. okStyle / errStyle / warnStyle and diffBands reflect light mode.
	mDark := sized(80, 24, WithThemeMode(theme.ModeDark))
	mDark.caps = theme.Caps{TrueColor: true}
	mLight := sized(80, 24, WithThemeMode(theme.ModeLight))
	mLight.caps = theme.Caps{TrueColor: true}

	if mDark.okStyle().GetForeground() == mLight.okStyle().GetForeground() {
		t.Errorf("okStyle foreground identical in dark and light: %v", mLight.okStyle().GetForeground())
	}
	if mDark.errStyle().GetForeground() == mLight.errStyle().GetForeground() {
		t.Errorf("errStyle foreground identical in dark and light: %v", mLight.errStyle().GetForeground())
	}
	if mDark.warnStyle().GetForeground() == mLight.warnStyle().GetForeground() {
		t.Errorf("warnStyle foreground identical in dark and light: %v", mLight.warnStyle().GetForeground())
	}
	if mLight.okStyle().GetForeground() != theme.LightOK.Lip() {
		t.Errorf("light okStyle fg = %v, want %v", mLight.okStyle().GetForeground(), theme.LightOK.Lip())
	}

	lightAdd, lightDel := mLight.diffBands()
	darkAdd, darkDel := mDark.diffBands()
	if lightAdd.GetForeground() != theme.LightDiffAdd.Lip() || lightAdd.GetBackground() != theme.LightDiffAddBG.Lip() {
		t.Errorf("light diff add band mismatch: fg=%v bg=%v", lightAdd.GetForeground(), lightAdd.GetBackground())
	}
	if lightDel.GetForeground() != theme.LightDiffRemove.Lip() || lightDel.GetBackground() != theme.LightDiffRemoveBG.Lip() {
		t.Errorf("light diff del band mismatch: fg=%v bg=%v", lightDel.GetForeground(), lightDel.GetBackground())
	}
	if darkAdd.GetBackground() == lightAdd.GetBackground() || darkDel.GetBackground() == lightDel.GetBackground() {
		t.Errorf("dark and light diff bands share identical backgrounds")
	}
	if !mLight.lightTheme() || mDark.lightTheme() {
		t.Fatalf("lightTheme polarity wrong: dark=%v light=%v", mDark.lightTheme(), mLight.lightTheme())
	}
}

// Regression b6-015: pasted API keys during /login must NOT be retained in
// m.pastes (and Esc clears m.pastes); endTurn, finishBtw, and quitCmd/Ctrl+C
// must invoke context CancelFuncs.
func TestWaveB_LoginPasteNotRetainedAndCancelFuncsInvoked(t *testing.T) {
	m := sized(100, 30, WithKeyEntry(func(string) (Runner, error) { return nil, nil }))
	m.runner = func(context.Context, string) <-chan SessionEvent { return nil }
	m.capturingKey = true // /login mode

	// Paste an API key while capturingKey is true.
	m = upd(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("AIzaSySecretKey12345"), Paste: true})
	if len(m.pastes) != 0 {
		t.Fatalf("pasted API key was retained in m.pastes: %v", m.pastes)
	}
	// Even if a paste existed prior to /login, Esc cancels /login and clears m.pastes.
	m.pastes = []string{"stale"}
	m = upd(m, tea.KeyMsg{Type: tea.KeyEsc})
	if m.capturingKey || len(m.pastes) != 0 {
		t.Fatalf("Esc cancelling /login left capturingKey=%v pastes=%v", m.capturingKey, m.pastes)
	}

	// endTurn invokes m.cancel.
	turnCtx, turnCancel := context.WithCancel(context.Background())
	m.running = true
	m.cancel = turnCancel
	m.endTurn()
	if turnCtx.Err() == nil || m.cancel != nil {
		t.Fatalf("endTurn did not invoke and clear m.cancel: err=%v cancel=%v", turnCtx.Err(), m.cancel)
	}

	// finishBtw invokes m.btwCancel.
	btwCtx, btwCancel := context.WithCancel(context.Background())
	m.btwRunning = true
	m.btwCancel = btwCancel
	m.finishBtw("done")
	if btwCtx.Err() == nil || m.btwCancel != nil {
		t.Fatalf("finishBtw did not invoke and clear m.btwCancel: err=%v cancel=%v", btwCtx.Err(), m.btwCancel)
	}

	// Idle Ctrl+C -> quitCmd invokes both active m.cancel and m.btwCancel.
	qTurnCtx, qTurnCancel := context.WithCancel(context.Background())
	qBtwCtx, qBtwCancel := context.WithCancel(context.Background())
	m.cancel = qTurnCancel
	m.btwCancel = qBtwCancel
	m.running = false
	m.ta.Reset()
	_, qCmd := updC(m, tea.KeyMsg{Type: tea.KeyCtrlC})
	if qCmd == nil {
		t.Fatal("idle Ctrl+C did not return quitCmd")
	}
	if qTurnCtx.Err() == nil || qBtwCtx.Err() == nil {
		t.Fatalf("quitCmd did not cancel active contexts: turn=%v btw=%v", qTurnCtx.Err(), qBtwCtx.Err())
	}
}

// Regression b6-016: submitting a Markdown slash command while a turn is running
// must enqueue its expanded body via submitOrQueuePrompt instead of silently dropping it.
func TestWaveB_MarkdownSlashCommandQueuedWhileRunning(t *testing.T) {
	var prompts []string
	ch1 := make(chan SessionEvent, 2)
	ch2 := make(chan SessionEvent, 2)
	runner := func(_ context.Context, p string) <-chan SessionEvent {
		prompts = append(prompts, p)
		if len(prompts) == 1 {
			return ch1
		}
		ch2 <- EvDone{Outcome: "done", Text: "reviewed"}
		close(ch2)
		return ch2
	}
	m := sized(100, 30,
		WithRunner(runner),
		WithCommands(map[string]MarkdownCommand{
			"/review": {
				Description: "review staged diff",
				Body:        "Please review these changes carefully",
			},
		}),
	)
	// Start first turn.
	m = typeStr(m, "first prompt")
	m, _ = updC(m, tea.KeyMsg{Type: tea.KeyEnter})
	if !m.running || len(prompts) != 1 {
		t.Fatalf("first turn did not start: running=%v prompts=%v", m.running, prompts)
	}

	// Submit /review focus-security while first turn is running -> must be queued!
	m = typeStr(m, "/review focus-security")
	m, _ = updC(m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.promptQueue == nil || m.promptQueue.Len() != 1 {
		t.Fatalf("Markdown slash command was dropped instead of queued: queue=%v", m.promptQueue)
	}

	// Finish first turn -> queued Markdown command body + arg dispatches automatically.
	m, _ = updC(m, EvDone{Outcome: "done", Text: "first done"})
	if len(prompts) != 2 {
		t.Fatalf("queued Markdown slash command did not dispatch after turn 1: prompts=%v", prompts)
	}
	if prompts[1] != "Please review these changes carefully\n\nfocus-security" {
		t.Fatalf("dispatched Markdown prompt = %q", prompts[1])
	}
}

// Regression b6-017: all 11 package sanitizers share the audited scanner and
// strip 7-bit/8-bit CSI/OSC/DCS/APC + BiDi overrides, with rune-based capping.
func TestWaveB_AllElevenSanitizersShareHardenedScanner(t *testing.T) {
	poison := "A\x1b[31mB\x1b]52;c;ZXY=\x07C\x1b]0;st\x1b\\D\u009b2JE\u009d0;pwn\u009cF\x1bPdcs\x1b\\G\x1b_apc\x1b\\H\u202eI"
	checks := map[string]string{
		"clean":                    clean(poison),
		"cleanLine":                cleanLine(poison),
		"sanitizePickerText":       sanitizePickerText(poison),
		"sanitizeDiffCodeLine":     sanitizeDiffCodeLine(poison),
		"sanitizeStatuslineOutput": sanitizeStatuslineOutput(poison),
		"SanitizeNotificationText": SanitizeNotificationText(poison, 64),
		"sanitizeCell":             sanitizeCell(poison, 64),
		"sanitizeMCPCell":          sanitizeMCPCell(poison, 64),
		"SanitizeToastText":        SanitizeToastText(poison),
		"sanitizeMediaText":        sanitizeMediaText(poison),
		"sanitizeMD":               sanitizeMD(poison),
		"stripControl":             stripControl(poison),
	}
	for name, got := range checks {
		if got != "ABCDEFGHI" {
			t.Errorf("%s(%q) = %q, want %q", name, poison, got, "ABCDEFGHI")
		}
	}
	// Multi-byte UTF-8 rune cap (not byte cap) in sanitizeCell and SanitizeNotificationText.
	if got := sanitizeCell("あいうえお", 3); got != "あいう…" {
		t.Errorf("sanitizeCell rune cap = %q, want %q", got, "あいう…")
	}
	if got := SanitizeNotificationText("あいうえお", 3); got != "あいう" {
		t.Errorf("SanitizeNotificationText rune cap = %q, want %q", got, "あいう")
	}
}

// Regression b8-008: internal/tui/strings and internal/usage are wired into
// live TUI paths and COPY-1..3 lint covers live TUI copy (not just a static table).
func TestWaveB_StringsAndUsageWiredLive(t *testing.T) {
	// 1. Live TUI copy passes tuistrings.Lint (COPY-1..3).
	var liveEntries []tuistrings.Entry
	for cmd, help := range commandHelp {
		liveEntries = append(liveEntries, tuistrings.Entry{
			ID:   "cmd." + cmd,
			Kind: tuistrings.Label,
			Text: help,
		})
	}
	liveEntries = append(liveEntries,
		tuistrings.Entry{ID: "mode.ask", Kind: tuistrings.Label, Text: modeChip("ask", false)},
		tuistrings.Entry{ID: "mode.accept", Kind: tuistrings.Label, Text: modeChip("accept-edits", false)},
		tuistrings.Entry{ID: "placeholder", Kind: tuistrings.Label, Text: newInput(theme.NewStyles(theme.Caps{NoColor: true})).Placeholder},
	)
	if findings := tuistrings.Lint(liveEntries); len(findings) != 0 {
		t.Fatalf("live TUI copy violated COPY-1..3 rules: %+v", findings)
	}
	if got := tuistrings.Get("input.placeholder"); got != tuistrings.InputPlaceholder {
		t.Fatalf("tuistrings.Get(input.placeholder) = %q, want %q", got, tuistrings.InputPlaceholder)
	}

	// 2. internal/usage wired into Status.WithQuota, FormatUsageReport, /usage, and paid-tool AUTH-16a gate.
	rep := usage.NewReport()
	rep.Quotas = []usage.Quota{
		{Model: "gemini-4-argon", RemainingFraction: 0.80},
		{Model: "gemini-4-neon", RemainingFraction: 0.25, ResetTime: "in 2h"},
	}
	rep.RateLimitState = "healthy"
	rep.FreeTierNoBilling = true

	st := (Status{Account: "user", Model: "gemini-4-neon"}).WithQuota(rep)
	if st.QuotaFraction != 0.25 {
		t.Fatalf("Status.WithQuota picked %v, want lowest 0.25", st.QuotaFraction)
	}
	formatted := FormatUsageReport(rep)
	for _, want := range []string{"gemini-4-neon: 25% remaining", "rate-limit state: healthy", usage.BillingURL, "billing not enabled"} {
		if !strings.Contains(formatted, want) {
			t.Errorf("FormatUsageReport missing %q:\n%s", want, formatted)
		}
	}

	// Live Model with WithUsageReport gates /research (AUTH-16a) and renders honest /usage.
	m := sized(100, 30, WithUsageReport(rep))
	m = typeStr(m, "/usage")
	m, _ = updC(m, tea.KeyMsg{Type: tea.KeyEnter})
	if !strings.Contains(m.transcriptText(), usage.BillingURL) {
		t.Fatalf("/usage output missing BillingURL:\n%s", m.transcriptText())
	}
	m = typeStr(m, "/research quantum error correction")
	m, _ = updC(m, tea.KeyMsg{Type: tea.KeyEnter})
	if !strings.Contains(m.transcriptText(), "/research requires billing") || !strings.Contains(m.transcriptText(), usage.BillingURL) {
		t.Fatalf("AUTH-16a free-tier /research gate did not fire:\n%s", m.transcriptText())
	}
}
