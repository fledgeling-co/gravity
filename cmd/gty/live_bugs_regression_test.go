package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/fledgeling-co/gravity/internal/cli"
	"github.com/fledgeling-co/gravity/internal/model"
	"github.com/fledgeling-co/gravity/internal/outcome"
	"github.com/fledgeling-co/gravity/internal/session"
	"github.com/fledgeling-co/gravity/internal/tui"
)

// Bug #3: gty sessions list, sessions describe, and markdown export must not
// truncate WorkDir paths > 150 chars or collapse spaces, while stripping
// hostile ANSI/OSC/C0/C1 escape sequences.
func TestSessionsListAndDescribeLongWorkDirAndEscapeDefense(t *testing.T) {
	root := t.TempDir()
	longWD := "/private/var/folders/b3/hwz3nk4d1kz8x6mzk7qrbpsc0000gn/T/My  Workspaces/" +
		strings.Repeat("deep-dir-", 12) + "project-root"
	if len([]rune(longWD)) <= 150 {
		t.Fatalf("test path too short: %d", len([]rune(longWD)))
	}

	sLong, err := session.Create(root, "sess-long-wd")
	if err != nil {
		t.Fatal(err)
	}
	if err := sLong.RecordWorkDir(longWD); err != nil {
		t.Fatal(err)
	}
	_ = sLong.SetTitle("long path check")
	_ = sLong.Close()

	sEvil, err := session.Create(root, "sess-evil-wd")
	if err != nil {
		t.Fatal(err)
	}
	evilWD := "/tmp/safe\x1b]0;pwned\x07/\x1b[31mred\x1b[0m\tcol\nline"
	if err := sEvil.RecordWorkDir(evilWD); err != nil {
		t.Fatal(err)
	}
	_ = sEvil.SetTitle("evil path check")
	_ = sEvil.Close()

	// 1. gty sessions list
	invList, err := cli.Parse([]string{"sessions", "list", "--all"})
	if err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	if code := cmdSessionsV2In(root, t.TempDir(), invList, &out, &errOut, nil); code != outcome.ExitDone {
		t.Fatalf("sessions list failed: code=%d err=%q", code, errOut.String())
	}
	listOut := out.String()
	if !strings.Contains(listOut, longWD) {
		t.Fatalf("sessions list truncated or altered >150-char WorkDir:\ngot:\n%s\nwant substring: %q", listOut, longWD)
	}
	if strings.Contains(listOut, "\x1b") || strings.Contains(listOut, "pwned") {
		t.Fatalf("sessions list leaked escape sequence from WorkDir:\n%q", listOut)
	}
	if !strings.Contains(listOut, "/tmp/safe/redcolline") {
		t.Fatalf("sessions list did not sanitize hostile WorkDir cleanly:\n%s", listOut)
	}

	// 2. gty sessions describe
	out.Reset()
	errOut.Reset()
	invDesc, err := cli.Parse([]string{"sessions", "describe", "sess-long-wd"})
	if err != nil {
		t.Fatal(err)
	}
	if code := cmdSessionsV2In(root, t.TempDir(), invDesc, &out, &errOut, nil); code != outcome.ExitDone {
		t.Fatalf("sessions describe failed: code=%d err=%q", code, errOut.String())
	}
	if !strings.Contains(out.String(), "workdir:  "+longWD) {
		t.Fatalf("sessions describe truncated WorkDir:\n%s", out.String())
	}

	// 3. Markdown export preserves full WorkDir path too.
	var mdBuf bytes.Buffer
	if err := session.ExportMarkdown(root, "sess-long-wd", &mdBuf, nil); err != nil {
		t.Fatalf("ExportMarkdown: %v", err)
	}
	if !strings.Contains(mdBuf.String(), longWD) {
		t.Fatalf("ExportMarkdown truncated WorkDir:\n%s", mdBuf.String())
	}
}

// Bug #4: gty tools list (text, --json, and --format=json) must reflect the
// configured active tool surface (lsp_query, save_memory, recall_memory,
// code_mode_exec) without spawning background LSP/MCP subprocesses.
func TestToolsListDynamicWave23Surface(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	origFlags := flagLayer
	origAllowed := runAllowedTools
	origDisallowed := runDisallowedTools
	t.Cleanup(func() {
		flagLayer = origFlags
		runAllowedTools = origAllowed
		runDisallowedTools = origDisallowed
	})
	runAllowedTools = nil
	runDisallowedTools = nil

	parseToolNames := func(t *testing.T, jsonBytes []byte) map[string]bool {
		t.Helper()
		var rows []struct {
			Name   string `json:"name"`
			Gating string `json:"gating"`
			Source string `json:"source"`
		}
		if err := json.Unmarshal(jsonBytes, &rows); err != nil {
			t.Fatalf("invalid tools JSON: %v\n%s", err, jsonBytes)
		}
		set := make(map[string]bool, len(rows))
		for _, r := range rows {
			set[r.Name] = true
		}
		return set
	}

	// 1. Default config: lsp.enabled=true, memory.enabled=true, codemode.enabled=false.
	flagLayer = map[string]string{}
	var txtBuf, jsonFlagBuf, fmtJSONBuf bytes.Buffer
	if handled, code := dispatchSubcommand([]string{"tools", "list"}, &txtBuf); !handled || code != outcome.ExitDone {
		t.Fatalf("tools list text: handled=%v code=%d", handled, code)
	}
	if handled, code := dispatchSubcommand([]string{"tools", "list", "--json"}, &jsonFlagBuf); !handled || code != outcome.ExitDone {
		t.Fatalf("tools list --json: handled=%v code=%d", handled, code)
	}
	if handled, code := dispatchSubcommand([]string{"tools", "list", "--format=json"}, &fmtJSONBuf); !handled || code != outcome.ExitDone {
		t.Fatalf("tools list --format=json: handled=%v code=%d", handled, code)
	}

	for _, name := range []string{"view_file", "run_command", "lsp_query", "save_memory", "recall_memory"} {
		if !strings.Contains(txtBuf.String(), name) {
			t.Errorf("default tools list text missing %q:\n%s", name, txtBuf.String())
		}
		if !parseToolNames(t, jsonFlagBuf.Bytes())[name] {
			t.Errorf("default tools list --json missing %q", name)
		}
		if !parseToolNames(t, fmtJSONBuf.Bytes())[name] {
			t.Errorf("default tools list --format=json missing %q", name)
		}
	}
	if strings.Contains(txtBuf.String(), "code_mode_exec") ||
		parseToolNames(t, jsonFlagBuf.Bytes())["code_mode_exec"] ||
		parseToolNames(t, fmtJSONBuf.Bytes())["code_mode_exec"] {
		t.Error("default tools list must omit code_mode_exec when codemode.enabled=false")
	}

	// 2. Enable codemode.enabled=true -> code_mode_exec appears in text, --json, and --format=json.
	flagLayer = map[string]string{"codemode.enabled": "true"}
	txtBuf.Reset()
	jsonFlagBuf.Reset()
	fmtJSONBuf.Reset()
	_, _ = dispatchSubcommand([]string{"tools", "list"}, &txtBuf)
	_, _ = dispatchSubcommand([]string{"tools", "list", "--json"}, &jsonFlagBuf)
	_, _ = dispatchSubcommand([]string{"tools", "list", "--format=json"}, &fmtJSONBuf)
	if !strings.Contains(txtBuf.String(), "code_mode_exec") ||
		!parseToolNames(t, jsonFlagBuf.Bytes())["code_mode_exec"] ||
		!parseToolNames(t, fmtJSONBuf.Bytes())["code_mode_exec"] {
		t.Fatalf("codemode.enabled=true must include code_mode_exec in text & JSON outputs:\ntext=%s\njson=%s", txtBuf.String(), jsonFlagBuf.String())
	}

	// 3. Disable lsp.enabled=false and memory.enabled=false -> all three omitted.
	flagLayer = map[string]string{
		"lsp.enabled":      "false",
		"memory.enabled":   "false",
		"codemode.enabled": "false",
	}
	txtBuf.Reset()
	jsonFlagBuf.Reset()
	fmtJSONBuf.Reset()
	_, _ = dispatchSubcommand([]string{"tools", "list"}, &txtBuf)
	_, _ = dispatchSubcommand([]string{"tools", "list", "--json"}, &jsonFlagBuf)
	_, _ = dispatchSubcommand([]string{"tools", "list", "--format=json"}, &fmtJSONBuf)
	for _, omitted := range []string{"lsp_query", "save_memory", "recall_memory", "code_mode_exec"} {
		if strings.Contains(txtBuf.String(), omitted) ||
			parseToolNames(t, jsonFlagBuf.Bytes())[omitted] ||
			parseToolNames(t, fmtJSONBuf.Bytes())[omitted] {
			t.Errorf("disabled tool %q must be omitted from tools list outputs", omitted)
		}
	}
}

// Bug #1b: sessionManagerAdapter.ContextBreakdown must carry actual recorded
// API InputTokens and CachedInputTokens (and clear them on Clear/rewind) so
// /context stays consistent with the statusline.
func TestContextBreakdownReconcilesRecordedAPIUsage(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())

	root := t.TempDir()
	ws := t.TempDir()
	convo := newTuiConvo(ws)
	t.Cleanup(convo.closeSession)
	s, err := session.Create(root, "ctx-reconcile")
	if err != nil {
		t.Fatal(err)
	}
	convo.setSession(s)

	mgr := newSessionManagerAdapter(root, ws, convo)
	before := mgr.ContextBreakdown()
	if before.ActualPromptTokens != 0 {
		t.Fatalf("ActualPromptTokens before any API turn = %d, want 0", before.ActualPromptTokens)
	}

	convo.recordUsage(35840, 17920)
	after := mgr.ContextBreakdown()
	if after.ActualPromptTokens != 35840 {
		t.Fatalf("ActualPromptTokens = %d, want 35840", after.ActualPromptTokens)
	}
	if after.CachedPct != 50 {
		t.Fatalf("CachedPct = %d, want 50", after.CachedPct)
	}

	if err := mgr.Clear(); err != nil {
		t.Fatalf("Clear: %v", err)
	}
	cleared := mgr.ContextBreakdown()
	if cleared.ActualPromptTokens != 0 || cleared.CachedPct != 0 {
		t.Fatalf("Clear did not reset recorded usage: actual=%d cached=%d", cleared.ActualPromptTokens, cleared.CachedPct)
	}
}

// Bug #8a & #8b: buildTUIOptionsResumed restores sessionTitle, emits the OSC
// window title in Init(), displays a concise startup resumed notice, and
// defaultModel aliases model.DefaultModelID as a single source of truth.
func TestBuildTUIOptionsResumedAndDefaultModelConsistency(t *testing.T) {
	// Bug #8b: single source of truth for built-in default main-loop model.
	if defaultModel != model.DefaultModelID {
		t.Fatalf("defaultModel = %q, want model.DefaultModelID (%q)", defaultModel, model.DefaultModelID)
	}

	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())

	root := t.TempDir()
	ws := filepath.Join(t.TempDir(), "resume-repo")
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	s, err := session.Create(root, "sess-resume-8a")
	if err != nil {
		t.Fatal(err)
	}
	_ = s.RecordWorkDir(ws)
	_ = s.SetTitle("resume-target")
	hist := []model.Content{
		{Role: model.RoleUser, Parts: []model.Part{{Text: "remember RESUME-KITE-55"}}},
		{Role: model.RoleModel, Parts: []model.Part{{Text: "Noted RESUME-KITE-55."}}},
	}
	histJSON, _ := json.Marshal(hist)
	_ = s.SaveHistory(histJSON)
	_ = s.Close()

	opened, err := session.Open(root, "sess-resume-8a")
	if err != nil {
		t.Fatal(err)
	}
	opts, cleanup := buildTUIOptionsResumed(ws, opened, "", hist)
	defer cleanup()

	m := tui.New(true, opts...)
	updated, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m = updated.(tui.Model)

	view := m.View()
	if !strings.Contains(view, `resumed "resume-target" (sess-resume-8a) — 1 turns restored`) {
		t.Fatalf("resumed TUI missing startup notice:\n%s", view)
	}
	if !strings.Contains(view, "resume-target") {
		t.Fatalf("resumed TUI missing session title in chrome:\n%s", view)
	}

	initCmd := m.Init()
	if initCmd == nil {
		t.Fatal("Init() returned nil; expected OSC window title cmd")
	}
	foundOSC := false
	var walk func(tea.Cmd)
	walk = func(c tea.Cmd) {
		if c == nil {
			return
		}
		msg := c()
		if b, ok := msg.(tea.BatchMsg); ok {
			for _, sub := range b {
				walk(sub)
			}
			return
		}
		if strings.Contains(fmt.Sprint(msg), "gty — resume-target · resume-repo") {
			foundOSC = true
		}
	}
	walk(initCmd)
	if !foundOSC {
		t.Fatal("resumed TUI Init() did not emit OSC window title 'gty — resume-target · resume-repo'")
	}
}
