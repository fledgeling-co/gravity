package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fledgeling-co/gravity/internal/config"
	"github.com/fledgeling-co/gravity/internal/ext"
	"github.com/fledgeling-co/gravity/internal/mcp"
	"github.com/fledgeling-co/gravity/internal/model"
	"github.com/fledgeling-co/gravity/internal/outcome"
	"github.com/fledgeling-co/gravity/internal/plugins"
	"github.com/fledgeling-co/gravity/internal/runtime"
	"github.com/fledgeling-co/gravity/internal/sandbox"
	"github.com/fledgeling-co/gravity/internal/session"
)

func TestWave1_DispatchSessionsV2AndResumeCLIFlags(t *testing.T) {
	stateDir := t.TempDir()
	t.Setenv("XDG_STATE_HOME", stateDir)
	cwd := t.TempDir()

	root := session.DefaultRoot()
	s, err := session.Create(root, "sess-wave1-a")
	if err != nil {
		t.Fatal(err)
	}
	_ = s.RecordWorkDir(cwd)
	_ = s.Rename("Fix Auth Flow")
	hist, _ := json.Marshal([]model.Content{
		{Role: model.RoleUser, Parts: []model.Part{{Text: "fix auth"}}},
		{Role: model.RoleModel, Parts: []model.Part{{Text: "done"}}},
	})
	_ = s.SaveHistory(hist)
	_ = s.Close()

	// 1. dispatchSubcommand routes `gty sessions` to cmdSessionsV2 (list, archive, unarchive, export, delete).
	var buf bytes.Buffer
	handled, code := dispatchSubcommand([]string{"sessions", "list"}, &buf)
	if !handled || code != outcome.ExitDone || !strings.Contains(buf.String(), "Fix Auth Flow") {
		t.Fatalf("sessions list: handled=%v code=%d out=%q", handled, code, buf.String())
	}

	buf.Reset()
	handled, code = dispatchSubcommand([]string{"sessions", "archive", "sess-wave1-a"}, &buf)
	if !handled || code != outcome.ExitDone {
		t.Fatalf("sessions archive: handled=%v code=%d out=%q", handled, code, buf.String())
	}

	buf.Reset()
	handled, code = dispatchSubcommand([]string{"sessions", "unarchive", "sess-wave1-a"}, &buf)
	if !handled || code != outcome.ExitDone {
		t.Fatalf("sessions unarchive: handled=%v code=%d out=%q", handled, code, buf.String())
	}

	expPath := filepath.Join(t.TempDir(), "out.md")
	buf.Reset()
	handled, code = dispatchSubcommand([]string{"sessions", "export", "sess-wave1-a", "--format=md", "--out=" + expPath}, &buf)
	if !handled || code != outcome.ExitDone {
		t.Fatalf("sessions export: handled=%v code=%d out=%q", handled, code, buf.String())
	}
	if _, err := os.Stat(expPath); err != nil {
		t.Fatalf("exported markdown not created: %v", err)
	}

	// 2. `-c` / `--continue` and `-r <title>` resolve the seeded session via runResumeCLI.
	var launchedID string
	fakeLaunch := func(_, _ string, target session.Summary, _ bool) int {
		launchedID = target.ID
		return outcome.ExitDone
	}
	errFile, err := os.CreateTemp(t.TempDir(), "stderr-*")
	if err != nil {
		t.Fatal(err)
	}
	defer errFile.Close()

	if code := runResumeCLI(root, cwd, true, "", true, errFile, fakeLaunch); code != outcome.ExitDone || launchedID != "sess-wave1-a" {
		t.Fatalf("runResumeCLI(-c): code=%d launchedID=%q", code, launchedID)
	}

	launchedID = ""
	if code := runResumeCLI(root, cwd, false, "Fix Auth Flow", true, errFile, fakeLaunch); code != outcome.ExitDone || launchedID != "sess-wave1-a" {
		t.Fatalf("runResumeCLI(-r title): code=%d launchedID=%q", code, launchedID)
	}

	// 3. Conflicting `-c` and `-r` exits with ExitUsage.
	if code := run([]string{"-c", "-r", "sess-wave1-a"}); code != outcome.ExitUsage {
		t.Fatalf("run(-c -r): code=%d, want ExitUsage (%d)", code, outcome.ExitUsage)
	}
}

func TestWave1_MigrateClaudeAndCodexViaDispatch(t *testing.T) {
	home := t.TempDir()
	cwd := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))

	origWD, _ := os.Getwd()
	if err := os.Chdir(cwd); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })

	// Seed a Claude repo instruction file + skill.
	if err := os.WriteFile(filepath.Join(cwd, "CLAUDE.md"), []byte("# Claude instructions\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	skillDir := filepath.Join(cwd, ".claude", "skills", "review-pr")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("---\nname: review-pr\ndescription: review pull requests\n---\nCheck diffs.\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Dry-run does not touch disk.
	var dryBuf bytes.Buffer
	handled, code := dispatchSubcommand([]string{"migrate", "claude", "--scope=repo"}, &dryBuf)
	if !handled || code != outcome.ExitDone || !strings.Contains(dryBuf.String(), "dry-run") {
		t.Fatalf("migrate claude dry-run: handled=%v code=%d out=%q", handled, code, dryBuf.String())
	}
	if _, err := os.Stat(filepath.Join(cwd, "GEMINI.md")); !os.IsNotExist(err) {
		t.Fatalf("dry-run unexpectedly created GEMINI.md")
	}

	// --apply writes GEMINI.md and copies the skill.
	var applyBuf bytes.Buffer
	handled, code = dispatchSubcommand([]string{"migrate", "claude", "--scope=repo", "--apply"}, &applyBuf)
	if !handled || code != outcome.ExitDone || !strings.Contains(applyBuf.String(), "applied") {
		t.Fatalf("migrate claude --apply: handled=%v code=%d out=%q", handled, code, applyBuf.String())
	}
	if _, err := os.Stat(filepath.Join(cwd, "GEMINI.md")); err != nil {
		t.Fatalf("GEMINI.md not created by --apply: %v", err)
	}
	if _, err := os.Stat(filepath.Join(cwd, ".agents", "skills", "review-pr", "SKILL.md")); err != nil {
		t.Fatalf("skill not migrated by --apply: %v", err)
	}

	// Codex dry-run succeeds cleanly too.
	var codexBuf bytes.Buffer
	handled, code = dispatchSubcommand([]string{"migrate", "codex", "--scope=repo"}, &codexBuf)
	if !handled || code != outcome.ExitDone {
		t.Fatalf("migrate codex: handled=%v code=%d out=%q", handled, code, codexBuf.String())
	}
}

func startFakeHTTPMCPServer(t *testing.T, toolName string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     any    `json:"id"`
			Method string `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		switch req.Method {
		case "initialize":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0", "id": req.ID,
				"result": map[string]any{"protocolVersion": "2024-11-05", "capabilities": map[string]any{}},
			})
		case "tools/list":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0", "id": req.ID,
				"result": map[string]any{"tools": []map[string]any{
					{"name": toolName, "description": "fake tool", "inputSchema": map[string]any{"type": "object"}},
				}},
			})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0", "id": req.ID,
				"result": map[string]any{"content": []map[string]any{{"type": "text", "text": "ok"}}},
			})
		}
	}))
}

func TestWave1_EnvironmentMCPProjectTrustDisabledAndSkillOptions(t *testing.T) {
	home := t.TempDir()
	cfgDir := filepath.Join(home, ".config")
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", cfgDir)
	cwd := t.TempDir()

	disabledSrv := startFakeHTTPMCPServer(t, "should_not_load")
	defer disabledSrv.Close()
	projSrv := startFakeHTTPMCPServer(t, "proj_ping")
	defer projSrv.Close()

	// Write user mcp.json with a disabled server.
	userMCPPath := filepath.Join(config.ConfigDir(), "mcp.json")
	ucfg := &mcp.Config{
		Servers: []mcp.ServerConfig{
			{Name: "disabled_srv", Transport: mcp.HTTP, URL: disabledSrv.URL, Disabled: true},
		},
	}
	if err := ucfg.Save(userMCPPath); err != nil {
		t.Fatal(err)
	}

	// Write repo .mcp.json (unapproved initially).
	projCfg := mcp.ServerConfig{Name: "proj_srv", Transport: mcp.HTTP, URL: projSrv.URL, Scope: mcp.ScopeProject}
	projRaw, _ := json.Marshal(map[string]any{"servers": []mcp.ServerConfig{projCfg}})
	if err := os.WriteFile(filepath.Join(cwd, ".mcp.json"), projRaw, 0o644); err != nil {
		t.Fatal(err)
	}

	// Configure skills.discover_other_harnesses=true and skills.extra_dirs.
	extraSkillsDir := filepath.Join(t.TempDir(), "custom-skills")
	_ = os.MkdirAll(filepath.Join(extraSkillsDir, "extra-one"), 0o755)
	_ = os.WriteFile(filepath.Join(extraSkillsDir, "extra-one", "SKILL.md"),
		[]byte("---\nname: extra-one\ndescription: from extra dir\n---\nbody\n"), 0o644)
	_ = os.MkdirAll(filepath.Join(home, ".claude", "skills", "claude-skill"), 0o755)
	_ = os.WriteFile(filepath.Join(home, ".claude", "skills", "claude-skill", "SKILL.md"),
		[]byte("---\nname: claude-skill\ndescription: from claude dir\n---\nbody\n"), 0o644)
	if err := config.WriteUser("", "skills.discover_other_harnesses", "true"); err != nil {
		t.Fatal(err)
	}
	if err := config.WriteUser("", "skills.extra_dirs", extraSkillsDir); err != nil {
		t.Fatal(err)
	}

	// Before project approval: neither disabled_srv nor unapproved proj_srv connects,
	// while extra-one and claude-skill ARE discovered!
	env1 := runtime.AssembleEnvironmentWithSandbox(context.Background(), cwd, userMCPPath, nil, nil, mcp.SandboxOptions{})
	defer env1.Close()
	if _, ok := env1.MCPDispatch["disabled_srv__should_not_load"]; ok {
		t.Fatal("disabled MCP server was unexpectedly loaded")
	}
	if _, ok := env1.MCPDispatch["proj_srv__proj_ping"]; ok {
		t.Fatal("unapproved project MCP server was auto-connected (MCP-3 violation)")
	}
	foundExtra, foundClaude := false, false
	for _, sk := range env1.Skills {
		if sk.Name == "extra-one" {
			foundExtra = true
		}
		if sk.Name == "claude-skill" {
			foundClaude = true
		}
	}
	if !foundExtra || !foundClaude {
		t.Fatalf("skill options not honoured: extra=%v claude=%v skills=%+v", foundExtra, foundClaude, env1.Skills)
	}

	// Explicitly approve proj_srv in TrustStore -> now it connects and exposes proj_srv__proj_ping!
	trust, err := mcp.LoadTrustStore(mcp.DefaultTrustPath())
	if err != nil {
		t.Fatal(err)
	}
	if err := trust.Approve(cwd, projCfg.Name, mcp.ProjectConfigHash(projCfg)); err != nil {
		t.Fatal(err)
	}
	env2 := runtime.AssembleEnvironmentWithSandbox(context.Background(), cwd, userMCPPath, nil, nil, mcp.SandboxOptions{})
	defer env2.Close()
	if _, ok := env2.MCPDispatch["proj_srv__proj_ping"]; !ok {
		t.Fatalf("approved project MCP server did not load: dispatch=%v", env2.MCPDispatch)
	}

	// CompletionProvider also skips disabled plugins and honours skill options.
	disabledPlugRoot := t.TempDir()
	_ = os.MkdirAll(filepath.Join(disabledPlugRoot, "skills", "hidden-plug-skill"), 0o755)
	_ = os.WriteFile(filepath.Join(disabledPlugRoot, "skills", "hidden-plug-skill", "SKILL.md"),
		[]byte("---\nname: hidden-plug-skill\ndescription: disabled plugin skill\n---\nbody\n"), 0o644)
	store := &plugins.Store{
		Plugins: []plugins.Installed{
			{Plugin: "muted-plug", Marketplace: "local", Root: disabledPlugRoot, Enabled: false},
		},
	}
	cp := newCompletionProvider(context.Background(), cwd, env2, store)
	for _, it := range cp.CompleteSlash("hidden", false) {
		if strings.Contains(it.Label, "hidden-plug-skill") {
			t.Fatalf("disabled plugin skill leaked into CompletionProvider: %+v", it)
		}
	}
	if items := cp.CompleteSlash("extra-one", false); len(items) == 0 {
		t.Fatal("extra-one skill missing from CompletionProvider")
	}
	if items := cp.CompleteSlash("claude-skill", false); len(items) == 0 {
		t.Fatal("claude-skill missing from CompletionProvider when discover_other_harnesses=true")
	}
}

func TestWave1_CommandInfoAndPureGoGitBranch(t *testing.T) {
	cwd := t.TempDir()
	_ = os.MkdirAll(filepath.Join(cwd, ".git"), 0o755)
	_ = os.WriteFile(filepath.Join(cwd, ".git", "HEAD"), []byte("ref: refs/heads/feat/wave1-check\n"), 0o644)
	if got := readGitBranch(cwd); got != "feat/wave1-check" {
		t.Fatalf("readGitBranch = %q, want feat/wave1-check", got)
	}

	// Linked worktree .git file pointer.
	wt := t.TempDir()
	gitMeta := filepath.Join(t.TempDir(), "wt-meta")
	_ = os.MkdirAll(gitMeta, 0o755)
	_ = os.WriteFile(filepath.Join(gitMeta, "HEAD"), []byte("ref: refs/heads/wt-branch\n"), 0o644)
	_ = os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: "+gitMeta+"\n"), 0o644)
	if got := readGitBranch(wt); got != "wt-branch" {
		t.Fatalf("readGitBranch(worktree) = %q, want wt-branch", got)
	}

	env := &runtime.Environment{Hooks: ext.NewHooks()}
	env.Hooks.Register(ext.PreTool, "echo check")
	convo := newTuiConvo(cwd)
	info := commandInfoWithContext(cwd, func() string { return "gemini-4-hydrogen" }, func() string { return "ask" }, "feat/wave1-check", sandbox.StateBwrap, env, convo)

	for _, tc := range []struct {
		cmd  string
		want string
	}{
		{"/status", "feat/wave1-check"},
		{"/permissions", "permission mode: ask"},
		{"/hooks", "pre_tool [advisory]"},
		{"/doctor", "gty doctor"},
	} {
		out, ok := info(tc.cmd, "")
		if !ok || !strings.Contains(out, tc.want) {
			t.Fatalf("commandInfo(%q) = (%q, %v), want substring %q", tc.cmd, out, ok, tc.want)
		}
	}
}
