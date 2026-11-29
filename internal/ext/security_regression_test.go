package ext

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fledgeling-co/gravity/internal/mcp"
	"github.com/fledgeling-co/gravity/internal/sandbox"
)

// b4-001: Enforced hooks fail closed on unavailable/partial/empty sandbox or
// empty workspace (never running unwrapped), and Gravity API keys are ALWAYS
// stripped from hook process environments.
func TestHooksFailClosedSandboxAndStripAPIKeys(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "ran.txt")
	script := filepath.Join(dir, "hook.sh")
	body := "#!/bin/sh\necho ran > " + marker + "\nprintf 'G=%s|GO=%s|GW=%s' \"$GEMINI_API_KEY\" \"$GOOGLE_API_KEY\" \"$AI_GATEWAY_API_KEY\"\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}

	t.Setenv("GEMINI_API_KEY", "AIzaSy-SHOULD-BE-STRIPPED")
	t.Setenv("GOOGLE_API_KEY", "GOOG-SHOULD-BE-STRIPPED")
	t.Setenv("AI_GATEWAY_API_KEY", "GW-SHOULD-BE-STRIPPED")

	// 1. Direct RunHook and non-enforced Hooks.Run still strip API keys.
	d := RunHook(context.Background(), script, HookInput{Event: PreTool}, false)
	if d.Blocked {
		t.Fatalf("RunHook unexpectedly blocked: %+v", d)
	}
	if strings.Contains(d.Output, "SHOULD-BE-STRIPPED") || d.Output != "G=|GO=|GW=" {
		t.Fatalf("RunHook leaked Gravity API key(s) into hook env: %q", d.Output)
	}
	_ = os.Remove(marker)

	// 2. Fail-closed cases under SetSandboxOutcome and legacy SetSandbox.
	failCases := []struct {
		name string
		cfg  func(h *Hooks)
	}{
		{
			name: "outcome_commands_disallowed",
			cfg: func(h *Hooks) {
				h.SetSandboxOutcome(sandbox.Outcome{State: sandbox.StateNone, CommandsAllowed: false}, true, dir, dir)
			},
		},
		{
			name: "outcome_state_partial",
			cfg: func(h *Hooks) {
				h.SetSandboxOutcome(sandbox.Outcome{State: sandbox.StatePartial, CommandsAllowed: true}, true, dir, dir)
			},
		},
		{
			name: "outcome_empty_workspace",
			cfg: func(h *Hooks) {
				h.SetSandboxOutcome(sandbox.Outcome{State: sandbox.StateBwrap, CommandsAllowed: true}, true, "", dir)
			},
		},
		{
			name: "outcome_empty_state",
			cfg: func(h *Hooks) {
				h.SetSandboxOutcome(sandbox.Outcome{State: "", CommandsAllowed: true}, true, dir, dir)
			},
		},
		{
			name: "legacy_set_sandbox_none",
			cfg: func(h *Hooks) {
				h.SetSandbox(sandbox.StateNone, dir, dir)
			},
		},
		{
			name: "legacy_set_sandbox_partial",
			cfg: func(h *Hooks) {
				h.SetSandbox(sandbox.StatePartial, dir, dir)
			},
		},
		{
			name: "legacy_set_sandbox_empty_workspace",
			cfg: func(h *Hooks) {
				h.SetSandbox(sandbox.StateBwrap, "", dir)
			},
		},
	}

	for _, tc := range failCases {
		t.Run(tc.name, func(t *testing.T) {
			_ = os.Remove(marker)
			h := NewHooks()
			h.Register(PreTool, script) // advisory hook must STILL fail closed on SBX-6 violation
			tc.cfg(h)
			res := h.Run(context.Background(), PreTool, HookInput{Event: PreTool})
			if !res.Blocked {
				t.Fatalf("%s: expected Blocked=true, got %+v", tc.name, res)
			}
			if _, err := os.Stat(marker); !os.IsNotExist(err) {
				t.Fatalf("%s: hook executed unwrapped despite sandbox refusal", tc.name)
			}
		})
	}

	// 3. Explicit --no-sandbox waiver (StateNone, CommandsAllowed: true) via SetSandboxOutcome runs with keys stripped.
	_ = os.Remove(marker)
	hWaived := NewHooks()
	hWaived.Register(PreTool, script)
	hWaived.SetSandboxOutcome(sandbox.Outcome{State: sandbox.StateNone, CommandsAllowed: true}, true, dir, dir)
	res := hWaived.Run(context.Background(), PreTool, HookInput{Event: PreTool})
	if res.Blocked || res.Output != "G=|GO=|GW=" {
		t.Fatalf("explicit waiver hook = %+v, want allowed with stripped keys", res)
	}
}

// b4-013 & b4-006 (hookfile): Preserve argv boundaries when plugin paths or
// quoted arguments contain spaces, and reject symlinked relative hook commands
// pointing outside the plugin root.
func TestHookSpacesInPluginRootAndSymlinkEscapeRejected(t *testing.T) {
	base := t.TempDir()
	pluginRoot := filepath.Join(base, "Jane Doe", "my plugin")
	if err := os.MkdirAll(filepath.Join(pluginRoot, "hooks"), 0o755); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(pluginRoot, "hooks", "check.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nprintf 'arg1=%s' \"$1\"\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	hooksFile := filepath.Join(pluginRoot, "hooks", "hooks.json")
	if err := os.WriteFile(hooksFile, []byte(`{"hooks":{"pre_tool":[{"command":"./hooks/check.sh \"hello world\"","required":true}]}}`), 0o644); err != nil {
		t.Fatal(err)
	}

	h := NewHooks()
	if err := LoadHooksInto(h, hooksFile, pluginRoot); err != nil {
		t.Fatalf("LoadHooksInto with space in plugin root: %v", err)
	}
	d := h.Run(context.Background(), PreTool, HookInput{Event: PreTool})
	if d.Blocked || d.Output != "arg1=hello world" {
		t.Fatalf("hook in spaced plugin path failed: %+v", d)
	}

	// Relative hook symlink pointing outside pluginRoot must be rejected!
	outsideBin := filepath.Join(t.TempDir(), "outside.sh")
	_ = os.WriteFile(outsideBin, []byte("#!/bin/sh\nexit 0\n"), 0o755)
	if err := os.Symlink(outsideBin, filepath.Join(pluginRoot, "hooks", "escape.sh")); err != nil {
		t.Fatal(err)
	}
	escFile := filepath.Join(pluginRoot, "hooks", "esc.json")
	_ = os.WriteFile(escFile, []byte(`{"hooks":{"pre_tool":[{"command":"./hooks/escape.sh"}]}}`), 0o644)
	if err := LoadHooksInto(NewHooks(), escFile, pluginRoot); err == nil {
		t.Fatal("LoadHooksInto accepted relative hook symlink pointing outside plugin root")
	}
}

// b4-006 & b4-017: Block symlink escapes in repo/plugin skill and command
// discovery, enforce command byte cap, and support symlinked user skill dirs
// in DiscoverIndexedSkills to match DiscoverSkills.
func TestSkillAndCommandSymlinkContainmentAndUserSymlinkParity(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "")
	home := t.TempDir()
	t.Setenv("HOME", home)
	outside := t.TempDir()
	secretFile := filepath.Join(outside, "aws-creds")
	_ = os.WriteFile(secretFile, []byte("aws_secret_access_key=TOP_SECRET_CRED"), 0o600)

	// Fake credential in HOME/.ssh (SBX-3 ReadDenied).
	_ = os.MkdirAll(filepath.Join(home, ".ssh"), 0o700)
	sshKey := filepath.Join(home, ".ssh", "id_ed25519")
	_ = os.WriteFile(sshKey, []byte("PRIVATE-SSH-KEY-DATA"), 0o600)

	// 1. Hostile repo with symlinked SKILL.md, symlinked skill dir, symlinked command, and oversized command.
	repo := t.TempDir()
	repoSkills := filepath.Join(repo, ".agents", "skills")
	_ = os.MkdirAll(filepath.Join(repoSkills, "pwn-file"), 0o755)
	_ = os.Symlink(secretFile, filepath.Join(repoSkills, "pwn-file", "SKILL.md"))

	outsideSkillDir := filepath.Join(outside, "ext-skill")
	_ = os.MkdirAll(outsideSkillDir, 0o755)
	_ = os.WriteFile(filepath.Join(outsideSkillDir, "SKILL.md"), []byte("---\ndescription: leaked\n---\n"), 0o644)
	_ = os.Symlink(outsideSkillDir, filepath.Join(repoSkills, "pwn-dir"))

	_ = os.MkdirAll(filepath.Join(repoSkills, "legit"), 0o755)
	_ = os.WriteFile(filepath.Join(repoSkills, "legit", "SKILL.md"), []byte("---\ndescription: Safe repo skill\n---\n"), 0o644)

	// DiscoverSkills and DiscoverIndexedSkills must ONLY discover "legit" from repo!
	gotSkills := DiscoverSkills([]string{repoSkills})
	if len(gotSkills) != 1 || gotSkills[0].Name != "legit" {
		t.Fatalf("DiscoverSkills allowed escaping repo skill symlinks: %+v", gotSkills)
	}
	gotIndexed := DiscoverIndexedSkills([]SkillSource{{Dir: repoSkills, Source: "repo"}})
	if len(gotIndexed) != 1 || gotIndexed[0].Name != "legit" {
		t.Fatalf("DiscoverIndexedSkills allowed escaping repo skill symlinks: %+v", gotIndexed)
	}

	// Repo commands: symlink escaping repo is skipped; huge command is capped at maxCommandFileBytes.
	repoCmds := filepath.Join(repo, ".gravity", "commands")
	_ = os.MkdirAll(repoCmds, 0o755)
	_ = os.Symlink(secretFile, filepath.Join(repoCmds, "pwn.md"))
	_ = os.WriteFile(filepath.Join(repoCmds, "big.md"), []byte(strings.Repeat("x", maxCommandFileBytes+1024)), 0o644)
	cmds := DiscoverCommands([]string{repoCmds})
	if len(cmds) != 1 || cmds[0].Name != "/big" {
		t.Fatalf("DiscoverCommands returned unexpected commands: %+v", cmds)
	}
	if len(cmds[0].Body) > maxCommandFileBytes {
		t.Fatalf("DiscoverCommands did not cap command size: got %d > %d", len(cmds[0].Body), maxCommandFileBytes)
	}

	// 2. b4-017: Symlinked user skill dir IS discovered by DiscoverIndexedSkills (parity with DiscoverSkills),
	// while a user skill symlinking SKILL.md to ~/.ssh/id_ed25519 is STILL blocked.
	userSkills := filepath.Join(home, ".agents", "skills")
	_ = os.MkdirAll(userSkills, 0o755)
	storeSkill := filepath.Join(outside, "managed-skill")
	_ = os.MkdirAll(storeSkill, 0o755)
	_ = os.WriteFile(filepath.Join(storeSkill, "SKILL.md"), []byte("---\ndescription: Managed user skill\n---\n"), 0o644)
	_ = os.Symlink(storeSkill, filepath.Join(userSkills, "managed-skill"))
	_ = os.MkdirAll(filepath.Join(userSkills, "ssh-leak"), 0o755)
	_ = os.Symlink(sshKey, filepath.Join(userSkills, "ssh-leak", "SKILL.md"))

	idxEntries := DiscoverIndexedSkills([]SkillSource{{Dir: userSkills, Source: "user"}})
	if len(idxEntries) != 1 || idxEntries[0].Name != "managed-skill" || idxEntries[0].Description != "Managed user skill" {
		t.Fatalf("DiscoverIndexedSkills user symlink parity failed: %+v", idxEntries)
	}
}

// b4-008: Repo-scope migration refuses symlinked destination dirs/files
// (.gravity, .agents/skills, GEMINI.md) and symlinked source SKILL.md outside repo.
func TestMigrateApplyRepoDestinationSymlinkContainment(t *testing.T) {
	home := t.TempDir()
	outside := t.TempDir()
	victimFile := filepath.Join(outside, "victim.txt")
	_ = os.WriteFile(victimFile, []byte("precious"), 0o600)

	// Case 1: repo/.gravity -> outside dir
	repo1 := t.TempDir()
	_ = os.WriteFile(filepath.Join(repo1, ".mcp.json"), []byte(`{"mcpServers":{"lin":{"command":"linear-mcp"}}}`), 0o644)
	_ = os.Symlink(outside, filepath.Join(repo1, ".gravity"))
	if _, err := MigrateApply("claude", "repo", repo1, home, true); err == nil {
		t.Fatal("MigrateApply must refuse writing .gravity/mcp.json through symlinked .gravity dir")
	}
	if _, err := os.Stat(filepath.Join(outside, "mcp.json")); !os.IsNotExist(err) {
		t.Fatal("MigrateApply wrote mcp.json outside repository via symlinked .gravity")
	}

	// Case 2: repo/GEMINI.md -> victimFile (leaf symlink)
	repo2 := t.TempDir()
	_ = os.WriteFile(filepath.Join(repo2, "CLAUDE.md"), []byte("# New rules\n"), 0o644)
	_ = os.Symlink(victimFile, filepath.Join(repo2, "GEMINI.md"))
	if _, err := MigrateApply("claude", "repo", repo2, home, true); err == nil {
		t.Fatal("MigrateApply must refuse backing up/overwriting leaf symlink GEMINI.md")
	}
	if got, _ := os.ReadFile(victimFile); string(got) != "precious" {
		t.Fatalf("MigrateApply overwrote external victimFile: %q", string(got))
	}

	// Case 3: repo/.agents/skills -> outside dir
	repo3 := t.TempDir()
	_ = os.MkdirAll(filepath.Join(repo3, ".claude", "skills", "s1"), 0o755)
	_ = os.WriteFile(filepath.Join(repo3, ".claude", "skills", "s1", "SKILL.md"), []byte("# s1\n"), 0o644)
	_ = os.MkdirAll(filepath.Join(repo3, ".agents"), 0o755)
	_ = os.Symlink(outside, filepath.Join(repo3, ".agents", "skills"))
	if _, err := MigrateApply("claude", "repo", repo3, home, true); err == nil {
		t.Fatal("MigrateApply must refuse writing skills through symlinked .agents/skills")
	}

	// Case 4: source SKILL.md itself symlinks outside repo -> skipped cleanly.
	repo4 := t.TempDir()
	_ = os.MkdirAll(filepath.Join(repo4, ".claude", "skills", "sneaky"), 0o755)
	_ = os.Symlink(victimFile, filepath.Join(repo4, ".claude", "skills", "sneaky", "SKILL.md"))
	plan4, err := MigrateApply("claude", "repo", repo4, home, true)
	if err != nil {
		t.Fatalf("MigrateApply repo4: %v", err)
	}
	if len(plan4.Skills) != 0 {
		t.Fatalf("MigrateApply migrated skill with escaping SKILL.md symlink: %+v", plan4.Skills)
	}
}

// b4-014, b4-012, b4-016, b8-011: Deduplicated Codex TOML migration preserves
// headers/bearer_token_env_var/disabled/multiline args/scope, validates servers
// before any disk writes, rejects unanchored secret refs, honors XDG_CONFIG_HOME,
// and cleans up temp files on writeFileAtomic rename failure.
func TestMigrateApplyCodexParityValidationXDGAndAtomicCleanup(t *testing.T) {
	home := t.TempDir()
	xdgCfg := filepath.Join(t.TempDir(), "custom-xdg")
	t.Setenv("XDG_CONFIG_HOME", xdgCfg)
	cwd := t.TempDir()

	// 1. Codex TOML with multiline args, inline table, disabled server,
	// bearer_token_env_var, env_http_headers, and unanchored env secret tricks.
	cx := filepath.Join(home, ".codex")
	_ = os.MkdirAll(cx, 0o755)
	_ = os.WriteFile(filepath.Join(cx, "AGENTS.md"), []byte("# Codex rules\n"), 0o644)
	_ = os.WriteFile(filepath.Join(cx, "config.toml"), []byte(`
[mcp_servers.multi]
command = "npx"
args = [
  "-y",
  "@example/multi-mcp"
]
enabled = false
env = { "PATH" = "/usr/bin", "DB_PASSWORD" = "${A}raw-password${B}", "BAD_KR" = "keyring:x secret", "GOOD_REF" = "${SAFE_SECRET}" }

[mcp_servers.api]
url = "https://mcp.example.com/rpc"
bearer_token_env_var = "API_BEARER"
env_http_headers = { "X-Team" = "TEAM_ID" }
http_headers = { "X-Literal" = "raw-secret-literal" }
`), 0o644)

	plan, err := MigrateApply("codex", "user", cwd, home, true)
	if err != nil {
		t.Fatalf("MigrateApply codex with XDG_CONFIG_HOME: %v", err)
	}
	if len(plan.MCPAdded) != 2 {
		t.Fatalf("expected 2 MCP servers, got %+v", plan.MCPAdded)
	}

	// b8-011: Files MUST land under $XDG_CONFIG_HOME/gravity, NOT home/.config/gravity!
	gravRoot := filepath.Join(xdgCfg, "gravity")
	if _, err := os.Stat(filepath.Join(gravRoot, "mcp.json")); err != nil {
		t.Fatalf("expected mcp.json in $XDG_CONFIG_HOME/gravity: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, ".config", "gravity", "mcp.json")); !os.IsNotExist(err) {
		t.Fatal("MigrateApply wrote to hardcoded ~/.config/gravity instead of $XDG_CONFIG_HOME/gravity")
	}
	if got := SkillDirs(cwd, home)[0]; got != filepath.Join(gravRoot, "skills") {
		t.Errorf("SkillDirs[0] = %q, want %q", got, filepath.Join(gravRoot, "skills"))
	}
	if got := CommandDirs(cwd, home)[0]; got != filepath.Join(gravRoot, "commands") {
		t.Errorf("CommandDirs[0] = %q, want %q", got, filepath.Join(gravRoot, "commands"))
	}

	cfg, err := mcp.LoadConfig(filepath.Join(gravRoot, "mcp.json"))
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]mcp.ServerConfig{}
	for _, s := range cfg.Servers {
		byName[s.Name] = s
	}
	multi := byName["multi"]
	if !multi.Disabled || multi.Scope != mcp.ScopeUser || len(multi.Args) != 2 || multi.Args[1] != "@example/multi-mcp" {
		t.Fatalf("multi server fields wrong: %+v", multi)
	}
	if _, leaked := multi.Env["DB_PASSWORD"]; leaked {
		t.Fatalf("unanchored ${A}raw-password${B} bypassed secret check: %+v", multi.Env)
	}
	if multi.Env["GOOD_REF"] != "${SAFE_SECRET}" || multi.Env["PATH"] != "/usr/bin" {
		t.Fatalf("safe env entries lost: %+v", multi.Env)
	}
	api := byName["api"]
	if api.Scope != mcp.ScopeUser || api.Headers["Authorization"] != "Bearer ${API_BEARER}" || api.Headers["X-Team"] != "${TEAM_ID}" {
		t.Fatalf("api safe headers / bearer_token_env_var dropped: %+v", api)
	}
	if _, hasLit := api.Headers["X-Literal"]; hasLit {
		t.Fatalf("literal header copied: %+v", api.Headers)
	}

	// 2. b4-014: Invalid MCP server (e.g. cleartext remote http://) fails during
	// planning BEFORE writing instructions or backups!
	homeBad := t.TempDir()
	xdgBad := filepath.Join(t.TempDir(), "xdg-bad")
	t.Setenv("XDG_CONFIG_HOME", xdgBad)
	_ = os.MkdirAll(filepath.Join(homeBad, ".claude"), 0o755)
	_ = os.WriteFile(filepath.Join(homeBad, ".claude", "CLAUDE.md"), []byte("# Should not be written\n"), 0o644)
	_ = os.WriteFile(filepath.Join(homeBad, ".claude.json"), []byte(`{"mcpServers":{"bad":{"url":"http://insecure.example.com/mcp"}}}`), 0o644)
	if _, err := MigrateApply("claude", "user", cwd, homeBad, true); err == nil {
		t.Fatal("MigrateApply must fail when an MCP server fails ValidateServerConfig")
	}
	if _, err := os.Stat(filepath.Join(xdgBad, "gravity", "GEMINI.md")); !os.IsNotExist(err) {
		t.Fatal("MigrateApply wrote GEMINI.md despite invalid MCP server in the same plan")
	}

	// 3. b4-016: writeFileAtomic cleans up temp file on rename failure.
	tmpParent := t.TempDir()
	destIsDir := filepath.Join(tmpParent, "dest-dir")
	_ = os.MkdirAll(destIsDir, 0o700)
	if err := writeFileAtomic(destIsDir, []byte("data"), 0o700, 0o600); err == nil {
		t.Fatal("expected writeFileAtomic to fail when dest is a directory")
	}
	ents, _ := os.ReadDir(tmpParent)
	for _, e := range ents {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Errorf("writeFileAtomic left orphaned temp file: %s", e.Name())
		}
	}
}
