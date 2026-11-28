package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/fledgeling-co/gravity/internal/cli"
	"github.com/fledgeling-co/gravity/internal/codemode"
	"github.com/fledgeling-co/gravity/internal/config"
	"github.com/fledgeling-co/gravity/internal/errs"
	gloop "github.com/fledgeling-co/gravity/internal/loop"
	"github.com/fledgeling-co/gravity/internal/model"
	"github.com/fledgeling-co/gravity/internal/model/modeltest"
	"github.com/fledgeling-co/gravity/internal/outcome"
	"github.com/fledgeling-co/gravity/internal/prompt"
	"github.com/fledgeling-co/gravity/internal/redact"
	"github.com/fledgeling-co/gravity/internal/runtime"
	"github.com/fledgeling-co/gravity/internal/sandbox"
	"github.com/fledgeling-co/gravity/internal/schedule"
	"github.com/fledgeling-co/gravity/internal/tui"
)

func makeTestPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	img.Set(0, 0, color.RGBA{R: 42, G: 100, B: 200, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestWave3A_MultimodalInlineDataAndOpenAICompatWire(t *testing.T) {
	dir := t.TempDir()
	pngBytes := makeTestPNG(t, 16, 12)
	pngPath := filepath.Join(dir, "diagram.png")
	if err := os.WriteFile(pngPath, pngBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. Canonical Gemini Part JSON serialization carries exact `inlineData` fields.
	parts, err := BuildModelParts("describe diagram", []tui.MediaAttachment{
		{ID: "img-1", Path: pngPath, MIMEType: "image/png", Label: "[image #1 16x12]"},
	}, MediaAttachOptions{MaxBytes: 5 * 1024 * 1024, WorkspaceRoot: dir})
	if err != nil {
		t.Fatalf("BuildModelParts: %v", err)
	}
	if len(parts) != 2 || parts[1].InlineData == nil {
		t.Fatalf("BuildModelParts = %+v, want text + inlineData", parts)
	}
	wireJSON, err := json.Marshal(parts[1])
	if err != nil {
		t.Fatal(err)
	}
	wantB64 := base64.StdEncoding.EncodeToString(pngBytes)
	if !strings.Contains(string(wireJSON), `"inlineData":{"mimeType":"image/png","data":"`+wantB64+`"}`) {
		t.Fatalf("Part JSON = %s, missing canonical inlineData", string(wireJSON))
	}

	// 2. OpenAI-compat / OpenRouter wire serialization emits image_url for images and file for PDFs.
	pdfBytes := []byte("%PDF-1.4\n1 0 obj << /Type /Catalog >> endobj\n%%EOF\n")
	oaiBody, err := model.BuildOpenAICompatBody(model.Request{
		Model:  "google/gemini-2.5-pro",
		System: "SYS",
		Contents: []model.Content{{
			Role: model.RoleUser,
			Parts: []model.Part{
				{Text: "check these"},
				{InlineData: &model.InlineData{MIMEType: "image/png", Data: wantB64}},
				{InlineData: &model.InlineData{MIMEType: "application/pdf", Data: base64.StdEncoding.EncodeToString(pdfBytes)}},
			},
		}},
	}, nil, true, false)
	if err != nil {
		t.Fatalf("BuildOpenAICompatBody: %v", err)
	}
	bodyStr := string(oaiBody)
	if !strings.Contains(bodyStr, `"type":"image_url"`) || !strings.Contains(bodyStr, `"data:image/png;base64,`+wantB64+`"`) {
		t.Errorf("OpenAICompatBody missing image_url data URI: %s", bodyStr)
	}
	if !strings.Contains(bodyStr, `"type":"file"`) || !strings.Contains(bodyStr, `"data:application/pdf;base64,`) {
		t.Errorf("OpenAICompatBody missing PDF file data URI: %s", bodyStr)
	}

	// 3. End-to-end TUI paste -> MediaTray -> tuiTurnController.StartWithMedia -> Loop.Run -> Scripted transport
	// verifies InlineData reaches the model on the user turn with CTX-1 system prefix untouched.
	script := &modeltest.Scripted{Turns: []modeltest.Turn{modeltest.Text("looks like a 16x12 diagram")}}
	convo := newTuiConvo(dir)
	tc := newTUITurnController(dir, func(string, bool) (model.Transport, error) {
		return script, nil
	}, nil, nil, tuiSettings{
		model: func() string { return defaultModel },
		mode:  func() string { return "ask" },
		think: func() string { return "" },
	}, convo)

	m := tui.New(true,
		tui.WithContext(defaultModel, "ask", dir),
		tui.WithTurnController(tc),
		tui.WithMediaPasteConfig(tui.MediaPasteConfig{MaxBytes: 5 * 1024 * 1024, WorkspaceRoot: dir}),
	)
	// Paste the PNG path; MediaTray captures it as a chip instead of raw path text.
	next, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(pngPath), Paste: true})
	m = next.(tui.Model)
	if !strings.Contains(m.View(), "image #1") {
		t.Fatalf("expected MediaTray chip in view after PNG paste, got:\n%s", m.View())
	}
	// Type prompt and press Enter.
	for _, r := range "explain" {
		next, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
		m = next.(tui.Model)
	}
	next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = next.(tui.Model)
	drainTUICmd(t, &m, cmd)

	if len(script.Seen) == 0 {
		t.Fatal("expected at least 1 model call with attached media")
	}
	if script.Seen[0].System != prompt.Assemble(false) {
		t.Error("CTX-1 violation: system prompt mutated by multimodal attachment")
	}
	foundInline := false
	for _, p := range script.Seen[0].Contents[0].Parts {
		if p.InlineData != nil && p.InlineData.MIMEType == "image/png" && p.InlineData.Data == wantB64 {
			foundInline = true
		}
	}
	if !foundInline {
		t.Errorf("expected inlineData PNG part on user turn 0, got parts: %+v", script.Seen[0].Contents[0].Parts)
	}

	// 4. Fail-closed on non-media runner (e.g. driven agy): never silently drops attached media.
	calledPlain := false
	mPlain := tui.New(true,
		tui.WithContext(defaultModel, "ask", dir),
		tui.WithRunner(func(context.Context, string) <-chan tui.SessionEvent {
			calledPlain = true
			ch := make(chan tui.SessionEvent)
			close(ch)
			return ch
		}),
		tui.WithMediaPasteConfig(tui.MediaPasteConfig{MaxBytes: 5 * 1024 * 1024, WorkspaceRoot: dir}),
	)
	next, _ = mPlain.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(pngPath), Paste: true})
	mPlain = next.(tui.Model)
	next, _ = mPlain.Update(tea.KeyMsg{Type: tea.KeyEnter})
	mPlain = next.(tui.Model)
	if calledPlain {
		t.Fatal("non-media runner must not run silently with dropped media attachments")
	}
	if !strings.Contains(mPlain.View(), "inline media attachments require the direct loop") {
		t.Errorf("expected fail-closed media notice on plain runner, got:\n%s", mPlain.View())
	}
}

type fakeVoicePTT struct {
	enabled    bool
	recording  bool
	transcript string
	startCalls int
	stopCalls  int
}

func (f *fakeVoicePTT) Enabled() bool   { return f.enabled }
func (f *fakeVoicePTT) Recording() bool { return f.recording }
func (f *fakeVoicePTT) Available() error {
	if !f.enabled {
		return errs.New(errs.ReasonVoiceUnavailable, "voice input is disabled; set voice.enabled=true", nil)
	}
	return nil
}
func (f *fakeVoicePTT) Start(context.Context) error {
	if err := f.Available(); err != nil {
		return err
	}
	f.startCalls++
	f.recording = true
	return nil
}
func (f *fakeVoicePTT) StopAndTranscribe(context.Context) (string, error) {
	f.stopCalls++
	f.recording = false
	return f.transcript, nil
}
func (f *fakeVoicePTT) Cancel() { f.recording = false }
func (f *fakeVoicePTT) Transcribe(context.Context, string) (string, error) {
	if err := f.Available(); err != nil {
		return "", err
	}
	return f.transcript, nil
}

func TestWave3A_VoiceOptInFailClosedAndF5PushToTalk(t *testing.T) {
	// 1. Default resolver has voice.enabled=false -> strictly disabled, zero mic access.
	r := config.New().WithEnv(func(string) string { return "" })
	svc := NewVoiceServiceFromConfig(r, "", "")
	if svc.Enabled() {
		t.Fatal("voice service must be disabled by default")
	}
	if err := svc.Available(); !isErrReason(err, errs.ReasonVoiceUnavailable) {
		t.Fatalf("disabled voice Available() = %v, want VOICE_UNAVAILABLE", err)
	}

	// F5 in TUI with disabled service fails closed with zero recording.
	mOff := tui.New(true, tui.WithVoiceTranscriber(svc))
	next, _ := mOff.Update(tea.KeyMsg{Type: tea.KeyF5})
	mOff = next.(tui.Model)
	if strings.Contains(mOff.View(), "[REC F5]") {
		t.Fatal("disabled voice must never enter recording state")
	}
	if !strings.Contains(mOff.View(), "voice.enabled") && !strings.Contains(mOff.View(), "VOICE_UNAVAILABLE") {
		t.Errorf("expected actionable disabled voice note, got:\n%s", mOff.View())
	}

	// 2. Opt-in push-to-talk via F5 starts recording, shows [REC F5], stops and inserts text.
	ptt := &fakeVoicePTT{enabled: true, transcript: "run the unit tests"}
	mOn := tui.New(true, tui.WithVoiceTranscriber(ptt))
	next, _ = mOn.Update(tea.KeyMsg{Type: tea.KeyF5})
	mOn = next.(tui.Model)
	if ptt.startCalls != 1 || !strings.Contains(mOn.View(), "[REC F5]") {
		t.Fatalf("F5 start failed: startCalls=%d view=\n%s", ptt.startCalls, mOn.View())
	}
	next, cmd := mOn.Update(tea.KeyMsg{Type: tea.KeyF5})
	mOn = next.(tui.Model)
	if cmd == nil {
		t.Fatal("expected async StopAndTranscribe cmd on second F5")
	}
	msg := cmd()
	next, _ = mOn.Update(msg)
	mOn = next.(tui.Model)
	if ptt.stopCalls != 1 || !strings.Contains(mOn.View(), "run the unit tests") {
		t.Fatalf("F5 stop/transcribe failed: stopCalls=%d view=\n%s", ptt.stopCalls, mOn.View())
	}
}

type fakeAgentsStore struct {
	items []tui.AgentSessionItem
}

func (s *fakeAgentsStore) List(context.Context) ([]tui.AgentSessionItem, error) {
	return s.items, nil
}
func (s *fakeAgentsStore) SetSettled(context.Context, string, bool) error { return nil }
func (s *fakeAgentsStore) SetSnoozed(context.Context, string, time.Time) error {
	return nil
}
func (s *fakeAgentsStore) Stop(context.Context, string) error { return nil }
func (s *fakeAgentsStore) SubagentThreads(context.Context, string) ([]tui.SubagentThread, error) {
	return nil, nil
}

func TestWave3B_BgFlagCLIGroupsAgentsDashAndZeroIdleDaemon(t *testing.T) {
	// 1. ParseTopFlags parses --bg and --background cleanly.
	tf, err := ParseTopFlags([]string{"--bg", "-p", "run tests", "--permission=auto"})
	if err != nil {
		t.Fatalf("ParseTopFlags(--bg): %v", err)
	}
	if !tf.Background || tf.Prompt != "run tests" || tf.Permission != "auto" {
		t.Fatalf("unexpected TopFlags for --bg: %+v", tf)
	}
	tf2, err := ParseTopFlags([]string{"--background", "check status"})
	if err != nil || !tf2.Background || tf2.InteractivePrompt != "check status" {
		t.Fatalf("unexpected TopFlags for --background: %+v err=%v", tf2, err)
	}

	// 2. All 5 Wave 3B CLI groups exist in cli.Registry and are dispatched (zero fallthrough).
	for _, g := range []string{"attach", "logs", "stop", "queue", "agents"} {
		if _, ok := cli.LookupCommand(g); !ok {
			t.Errorf("cli.LookupCommand(%q) = false", g)
		}
		if !implementedGroups[g] {
			t.Errorf("implementedGroups[%q] = false", g)
		}
	}
	// Running `gty agents --json` with an empty state dir succeeds without spawning any daemon (PERF-3).
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	var out bytes.Buffer
	handled, code := dispatchSubcommand([]string{"agents", "--json"}, &out)
	if !handled || code != outcome.ExitDone {
		t.Fatalf("dispatchSubcommand(agents --json) = (handled=%v, code=%d, out=%q)", handled, code, out.String())
	}

	// 3. TUI Left-arrow on empty idle composer opens AgentsDash, Esc closes it cleanly.
	store := &fakeAgentsStore{items: []tui.AgentSessionItem{
		{ID: "bg-1", Title: "nightly audit", Status: "running", Detached: true, UpdatedAt: time.Now()},
	}}
	m := tui.New(true, tui.WithAgentsDashStore(store))
	next, _ := m.Update(tea.KeyMsg{Type: tea.KeyLeft})
	m = next.(tui.Model)
	if !strings.Contains(m.View(), "nightly audit") {
		t.Fatalf("Left arrow on empty idle composer did not open AgentsDash:\n%s", m.View())
	}
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m = next.(tui.Model)
	if strings.Contains(m.View(), "nightly audit") {
		t.Fatalf("Esc did not close AgentsDash:\n%s", m.View())
	}
}

func TestWave3C_VimEscHandoffAndOptInPromptSuggestions(t *testing.T) {
	// 1. /vim toggle + INSERT->NORMAL Esc consumption + NORMAL Esc double-Esc clear + mode badge.
	var savedMode string
	m := tui.New(true, tui.WithKeyMode("default", func(km string) error {
		savedMode = km
		return nil
	}))
	// Enable via `/vim on`.
	for _, r := range "/vim on" {
		next, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
		m = next.(tui.Model)
	}
	next, _ := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = next.(tui.Model)
	if savedMode != "vim" || !strings.Contains(m.View(), "INSERT") {
		t.Fatalf("/vim on failed: savedMode=%q view=\n%s", savedMode, m.View())
	}
	// Type text in INSERT mode, then press Esc -> switches to NORMAL (consumed, text stays).
	for _, r := range "hello world" {
		next, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
		m = next.(tui.Model)
	}
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m = next.(tui.Model)
	if !strings.Contains(m.View(), "NORMAL") || !strings.Contains(m.View(), "hello world") {
		t.Fatalf("Esc from INSERT did not enter NORMAL preserving text:\n%s", m.View())
	}
	// Pressing Esc twice in idle NORMAL bubbles out to Gravity's double-Esc input clear.
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m = next.(tui.Model)
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m = next.(tui.Model)
	if strings.Contains(m.View(), "hello world") {
		t.Fatalf("double Esc in idle NORMAL did not clear input:\n%s", m.View())
	}

	// 2. Prompt suggestions strictly OFF by default (zero async calls, zero ghost text).
	asyncCalls := 0
	offCtrl := tui.NewSuggestionController(tui.SuggestionConfig{
		Enabled: false,
		AsyncFn: func(context.Context, string, string) (string, error) {
			asyncCalls++
			return "never called", nil
		},
	})
	defer offCtrl.Close()
	if cmd := offCtrl.OnTurnComplete(tui.TurnSignals{EditedFiles: 2}, "fix bug", "done"); cmd != nil {
		t.Fatal("disabled SuggestionController must return nil tea.Cmd")
	}
	if offCtrl.GhostText() != "" || asyncCalls != 0 {
		t.Fatalf("disabled SuggestionController leaked ghost=%q calls=%d", offCtrl.GhostText(), asyncCalls)
	}

	// 3. When opted in, post-turn ghost text appears on empty composer and Tab accepts it.
	onCtrl := tui.NewSuggestionController(tui.SuggestionConfig{Enabled: true})
	defer onCtrl.Close()
	mSug := tui.New(true,
		tui.WithRunner(func(context.Context, string) <-chan tui.SessionEvent {
			ch := make(chan tui.SessionEvent, 2)
			ch <- tui.EvText{Text: "updated app.go"}
			ch <- tui.EvDone{Outcome: "done", Files: 1}
			close(ch)
			return ch
		}),
		tui.WithPromptSuggestions(onCtrl),
	)
	for _, r := range "fix bug" {
		next, _ = mSug.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
		mSug = next.(tui.Model)
	}
	next, cmd := mSug.Update(tea.KeyMsg{Type: tea.KeyEnter})
	mSug = next.(tui.Model)
	drainTUICmd(t, &mSug, cmd)

	wantGhost := onCtrl.GhostText()
	if wantGhost == "" {
		t.Fatal("expected post-turn heuristic ghost suggestion when enabled")
	}
	if !strings.Contains(mSug.View(), wantGhost) {
		t.Errorf("expected ghost text %q in empty composer view:\n%s", wantGhost, mSug.View())
	}
	next, _ = mSug.Update(tea.KeyMsg{Type: tea.KeyTab})
	mSug = next.(tui.Model)
	if onCtrl.GhostText() != "" || !strings.Contains(mSug.View(), wantGhost) {
		t.Errorf("Tab did not accept ghost suggestion into composer:\n%s", mSug.View())
	}
}

func TestWave3D_CodeModeSandboxPolicyAndScheduleLifecycle(t *testing.T) {
	origFlags := flagLayer
	t.Cleanup(func() { flagLayer = origFlags })

	dir := t.TempDir()
	// 1. Default codemode.enabled=false: code_mode_exec omitted from surface and refused by Executor.
	flagLayer = map[string]string{"codemode.enabled": "false"}
	for _, d := range runSurface(nil, defaultModel).Declarations() {
		if d.Name == codemode.ToolName {
			t.Fatal("code_mode_exec must not be declared when codemode.enabled=false")
		}
	}
	lOff, err := runtime.AssembleLoop(dir, nil, "SYS", defaultModel, gloop.Budget{MaxTurns: 5})
	if err != nil {
		t.Fatal(err)
	}
	cOff, err := wireWave2Loop(lOff, dir, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cOff()
	resOff := lOff.Exec.Execute(context.Background(), model.FunctionCall{
		Name: codemode.ToolName,
		Args: map[string]any{"mode": "shell", "script": "echo hi"},
	})
	if !resOff.IsError || !strings.Contains(resOff.Output, string(errs.ReasonPolicyApprovalRequired)) {
		t.Errorf("disabled code_mode_exec = %+v, want POLICY_APPROVAL_REQUIRED", resOff)
	}

	// 2. When codemode.enabled=true: declared, policy-gated as command, and fails closed without OS sandbox.
	flagLayer = map[string]string{"codemode.enabled": "true"}
	foundDecl := false
	for _, d := range runSurface(nil, defaultModel).Declarations() {
		if d.Name == codemode.ToolName {
			foundDecl = true
		}
	}
	if !foundDecl {
		t.Fatal("code_mode_exec must be declared when codemode.enabled=true")
	}
	if v := runtime.Gate(runtime.ModePlan, codemode.ToolName); v != runtime.Deny {
		t.Errorf("Gate(ModePlan, code_mode_exec) = %v, want Deny", v)
	}
	if v := runtime.Gate(runtime.ModeAsk, codemode.ToolName); v != runtime.NeedsApproval {
		t.Errorf("Gate(ModeAsk, code_mode_exec) = %v, want NeedsApproval", v)
	}

	lNoSB, err := runtime.AssembleLoop(dir, nil, "SYS", defaultModel, gloop.Budget{MaxTurns: 5})
	if err != nil {
		t.Fatal(err)
	}
	lNoSB.Exec.SetSandbox(sandbox.StateNone, nil)
	cNoSB, err := wireWave2Loop(lNoSB, dir, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cNoSB()
	resNoSB := lNoSB.Exec.Execute(context.Background(), model.FunctionCall{
		Name: codemode.ToolName,
		Args: map[string]any{"mode": "shell", "script": "echo hi"},
	})
	if !resNoSB.IsError || !strings.Contains(resNoSB.Output, string(errs.ReasonSandboxUnavailable)) {
		t.Errorf("code_mode_exec under StateNone = %+v, want SANDBOX_UNAVAILABLE", resNoSB)
	}

	// 3. /schedule wired into commandInfoWithWave3 + completion popup + clean Close().
	sched, err := schedule.New(schedule.Options{
		SessionDir:    t.TempDir(),
		MaxIterations: 5,
		Redactor:      redact.New(),
	})
	if err != nil {
		t.Fatalf("schedule.New: %v", err)
	}
	defer func() { _ = sched.Close() }()

	convo := newTuiConvo(dir)
	infoFn := commandInfoWithWave3(dir, func() string { return defaultModel }, func() string { return "ask" },
		"main", sandbox.StateNone, nil, convo, redact.New(), nil, nil, nil, sched)

	addedOut, ok := infoFn("/schedule", `add 30s --max-iterations=3 check build`)
	if !ok || !strings.Contains(addedOut, "scheduled ") {
		t.Fatalf("/schedule add = (%q, %v)", addedOut, ok)
	}
	fields := strings.Fields(addedOut)
	if len(fields) < 2 {
		t.Fatalf("unexpected /schedule add output: %q", addedOut)
	}
	taskID := fields[1]
	listOut, ok := infoFn("/schedule", "list")
	if !ok || !strings.Contains(listOut, taskID) {
		t.Fatalf("/schedule list = (%q, %v)", listOut, ok)
	}
	pauseOut, ok := infoFn("/schedule", "pause "+taskID)
	if !ok || !strings.Contains(pauseOut, "paused "+taskID) {
		t.Fatalf("/schedule pause = (%q, %v)", pauseOut, ok)
	}
	resumeOut, ok := infoFn("/schedule", "resume "+taskID)
	if !ok || !strings.Contains(resumeOut, "resumed "+taskID) {
		t.Fatalf("/schedule resume = (%q, %v)", resumeOut, ok)
	}
	stopOut, ok := infoFn("/schedule", "stop "+taskID)
	if !ok || !strings.Contains(stopOut, "stopped "+taskID) {
		t.Fatalf("/schedule stop = (%q, %v)", stopOut, ok)
	}

	// Verify `/` completion provider exposes all Wave 3 slash commands with 1:1 parity.
	cp := newCompletionProvider(context.Background(), dir, nil, nil)
	for _, want := range []string{"/agents", "/schedule", "/vim", "/voice"} {
		items := cp.CompleteSlash(want, true)
		matched := false
		for _, it := range items {
			if it.Label == want {
				matched = true
				break
			}
		}
		if !matched {
			t.Errorf("CompleteSlash(%q, true) missing %q", want, want)
		}
	}
}

// drainTUICmd runs a Bubble Tea command tree until EvDone/EvErr arrives (or 64 steps),
// skipping slow periodic secTick timers cleanly.
func drainTUICmd(t *testing.T, m *tui.Model, cmd tea.Cmd) {
	t.Helper()
	queue := []tea.Cmd{cmd}
	for steps := 0; steps < 64 && len(queue) > 0; steps++ {
		c := queue[0]
		queue = queue[1:]
		if c == nil {
			continue
		}
		doneCh := make(chan tea.Msg, 1)
		go func(fn tea.Cmd) { doneCh <- fn() }(c)
		var msg tea.Msg
		select {
		case msg = <-doneCh:
		case <-time.After(150 * time.Millisecond):
			// Periodic 1s secTick timer: skip without blocking test.
			continue
		}
		if msg == nil {
			continue
		}
		if batch, ok := msg.(tea.BatchMsg); ok {
			queue = append(queue, batch...)
			continue
		}
		next, nextCmd := m.Update(msg)
		*m = next.(tui.Model)
		if _, isDone := msg.(tui.EvDone); isDone {
			return
		}
		if _, isErr := msg.(tui.EvErr); isErr {
			return
		}
		if nextCmd != nil {
			queue = append(queue, nextCmd)
		}
	}
}
