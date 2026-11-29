package ext

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fledgeling-co/gravity/internal/mcp"
)

// EXT-13: dry-run plans exact changes without creating files, and --apply
// migrates instructions, skills, and deduplicated MCP servers with timestamped
// .bak backups and ZERO secret copying.
func TestMigrateApplyAgyUserWithBackupsDedupAndZeroSecrets(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "")
	home := t.TempDir()
	cwd := t.TempDir()
	now := time.Date(2026, 11, 29, 12, 30, 45, 0, time.UTC)

	write := func(path, body string) {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// Pre-existing Gravity files that MUST be backed up before overwrite.
	gravRoot := filepath.Join(home, ".config", "gravity")
	write(filepath.Join(gravRoot, "GEMINI.md"), "# Old Gravity Instructions\n")
	write(filepath.Join(gravRoot, "skills", "deploy", "SKILL.md"), "# old deploy skill\n")
	existingCfg := &mcp.Config{
		Servers: []mcp.ServerConfig{
			{Name: "existing-router", Transport: mcp.HTTP, URL: "http://127.0.0.1:8879/mcp"},
		},
	}
	if err := existingCfg.Save(filepath.Join(gravRoot, "mcp.json")); err != nil {
		t.Fatal(err)
	}

	// Source ~/.gemini layout including secrets that MUST NEVER be copied.
	const (
		fakeGoogleKey = "AIzaSyD-1234567890abcdef1234567890abcdef"
		fakeGitHubTok = "ghp_ABCDEFGHIJKLMNOPQRSTUVWXYZ123456"
		fakeBearer    = "Bearer supersecrettokenvalue1234567890"
	)
	gem := filepath.Join(home, ".gemini")
	write(filepath.Join(gem, "GEMINI.md"), "# New Agy Instructions\nNever leak "+fakeGoogleKey+"\n")
	write(filepath.Join(gem, "oauth_creds.json"), `{"refresh_token":"super-secret"}`)
	write(filepath.Join(gem, "antigravity-cli", "skills", "deploy", "SKILL.md"), "---\ndescription: Ship code\n---\nToken "+fakeGitHubTok+"\n")
	write(filepath.Join(gem, "antigravity-cli", "skills", "deploy", ".env"), "SECRET_KEY=topsecret\n")
	write(filepath.Join(gem, "antigravity-cli", "skills", "deploy", "private.pem"), "-----BEGIN RSA PRIVATE KEY-----\nabc\n-----END RSA PRIVATE KEY-----\n")
	// Symlink escaping skill directory must not be copied.
	outside := filepath.Join(t.TempDir(), "escape.txt")
	write(outside, "escaped content")
	if err := os.Symlink(outside, filepath.Join(gem, "antigravity-cli", "skills", "deploy", "escape.txt")); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(gem, "config", "mcp_config.json"), `{
		"mcpServers": {
			"dup-router": { "serverUrl": "http://127.0.0.1:8879/mcp" },
			"docs": {
				"command": "/usr/bin/docs-mcp",
				"args": ["--mode", "read", "--token=`+fakeGitHubTok+`"],
				"env": {
					"SAFE_MODE": "strict",
					"API_REF": "${DOCS_API_KEY}",
					"KEYRING_REF": "keyring:docs-token",
					"GITHUB_TOKEN": "`+fakeGitHubTok+`",
					"RAW_SECRET": "plain-secret-value"
				}
			},
			"remote": {
				"url": "https://user:pass@mcp.example.com/v1?api_key=leak123&mode=fast",
				"headers": {
					"Authorization": "`+fakeBearer+`"
				}
			}
		}
	}`)

	// 1. Dry-run (apply=false) must plan everything and write NOTHING.
	dry, err := migrateApplyAt("agy", "user", cwd, home, false, now)
	if err != nil {
		t.Fatalf("dry-run MigrateApply: %v", err)
	}
	if dry.Applied {
		t.Error("dry-run must set Applied=false")
	}
	if len(dry.Backups) != 0 {
		t.Errorf("dry-run must create 0 backups, got %v", dry.Backups)
	}
	if len(dry.Instructions) != 1 || len(dry.Skills) != 1 || len(dry.MCPAdded) != 2 || len(dry.MCPDeduped) != 1 {
		t.Fatalf("unexpected dry-run counts: instr=%v skills=%v added=%+v deduped=%v",
			dry.Instructions, dry.Skills, dry.MCPAdded, dry.MCPDeduped)
	}
	// Verify existing GEMINI.md untouched by dry-run.
	origInstr, _ := os.ReadFile(filepath.Join(gravRoot, "GEMINI.md"))
	if string(origInstr) != "# Old Gravity Instructions\n" {
		t.Fatalf("dry-run modified GEMINI.md: %q", origInstr)
	}
	formatted := dry.Format()
	if !strings.Contains(formatted, "dry-run") || !strings.Contains(formatted, "[will backup]") {
		t.Errorf("dry-run Format() missing expected hints:\n%s", formatted)
	}
	// Format and SecretsSkipped must never leak literal secret values.
	for _, secret := range []string{fakeGoogleKey, fakeGitHubTok, fakeBearer, "topsecret", "plain-secret-value", "user:pass"} {
		if strings.Contains(formatted, secret) {
			t.Fatalf("dry-run output leaked secret %q:\n%s", secret, formatted)
		}
	}

	// 2. Apply (apply=true).
	applied, err := migrateApplyAt("agy", "user", cwd, home, true, now)
	if err != nil {
		t.Fatalf("apply MigrateApply: %v", err)
	}
	if !applied.Applied {
		t.Error("expected Applied=true")
	}
	// Must have timestamped .bak backups for GEMINI.md, deploy/SKILL.md, and mcp.json.
	if len(applied.Backups) != 3 {
		t.Fatalf("expected 3 backups (GEMINI.md, SKILL.md, mcp.json), got %d: %v", len(applied.Backups), applied.Backups)
	}
	for _, bak := range applied.Backups {
		if !strings.Contains(bak, ".bak.20261129T123045Z") {
			t.Errorf("backup path missing expected UTC timestamp: %q", bak)
		}
		if _, err := os.Stat(bak); err != nil {
			t.Errorf("backup file %s does not exist: %v", bak, err)
		}
	}

	// Verify migrated GEMINI.md has instructions and ZERO raw Google key.
	newInstr, err := os.ReadFile(filepath.Join(gravRoot, "GEMINI.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(newInstr), "New Agy Instructions") {
		t.Errorf("migrated GEMINI.md missing content: %q", newInstr)
	}
	if strings.Contains(string(newInstr), fakeGoogleKey) {
		t.Fatalf("migrated GEMINI.md copied literal API key!")
	}

	// Verify migrated skill has SKILL.md (redacted), NO .env, NO private.pem, NO escaping symlink, NO oauth_creds.json.
	destSkillDir := filepath.Join(gravRoot, "skills", "deploy")
	skillBody, err := os.ReadFile(filepath.Join(destSkillDir, "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(skillBody), fakeGitHubTok) {
		t.Fatal("migrated SKILL.md copied literal GitHub token!")
	}
	for _, forbidden := range []string{
		filepath.Join(destSkillDir, ".env"),
		filepath.Join(destSkillDir, "private.pem"),
		filepath.Join(destSkillDir, "escape.txt"),
		filepath.Join(gravRoot, "oauth_creds.json"),
	} {
		if _, err := os.Lstat(forbidden); !os.IsNotExist(err) {
			t.Fatalf("forbidden secret/escaped file was copied to %s", forbidden)
		}
	}

	// Verify migrated mcp.json has existing-router + docs + remote (deduping dup-router) and ZERO raw secrets.
	mcpRaw, err := os.ReadFile(filepath.Join(gravRoot, "mcp.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{fakeGitHubTok, fakeBearer, "plain-secret-value", "user:pass", "leak123"} {
		if strings.Contains(string(mcpRaw), secret) {
			t.Fatalf("migrated mcp.json leaked secret %q:\n%s", secret, mcpRaw)
		}
	}
	newMCP, err := mcp.LoadConfig(filepath.Join(gravRoot, "mcp.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(newMCP.Servers) != 3 {
		t.Fatalf("expected 3 servers (1 existing + 2 added, 1 deduped), got %d: %+v", len(newMCP.Servers), newMCP.Servers)
	}
	byName := map[string]mcp.ServerConfig{}
	for _, s := range newMCP.Servers {
		byName[s.Name] = s
	}
	if byName["docs"].Env["API_REF"] != "${DOCS_API_KEY}" || byName["docs"].Env["KEYRING_REF"] != "keyring:docs-token" || byName["docs"].Env["SAFE_MODE"] != "strict" {
		t.Errorf("expected safe env & env/keyring refs preserved: %+v", byName["docs"].Env)
	}
	if _, hasLeak := byName["docs"].Env["GITHUB_TOKEN"]; hasLeak {
		t.Errorf("GITHUB_TOKEN should have been stripped: %+v", byName["docs"].Env)
	}
	if !strings.Contains(byName["remote"].URL, "mode=fast") || strings.Contains(byName["remote"].URL, "api_key") {
		t.Errorf("remote URL sanitization unexpected: %q", byName["remote"].URL)
	}
}

// EXT-13: Claude repo-scope migration (CLAUDE.md, .claude/skills, .mcp.json).
func TestMigrateApplyClaudeRepoScope(t *testing.T) {
	home := t.TempDir()
	cwd := t.TempDir()
	os.WriteFile(filepath.Join(cwd, "CLAUDE.md"), []byte("# Claude Repo Rules\nUse go test.\n"), 0o644)
	os.MkdirAll(filepath.Join(cwd, ".claude", "skills", "review"), 0o755)
	os.WriteFile(filepath.Join(cwd, ".claude", "skills", "review", "SKILL.md"), []byte("---\ndescription: Code review\n---\n"), 0o644)
	// Repo-scope symlink escaping cwd must be refused.
	outsideSkill := filepath.Join(t.TempDir(), "escape-skill")
	os.MkdirAll(outsideSkill, 0o755)
	os.WriteFile(filepath.Join(outsideSkill, "SKILL.md"), []byte("# escape\n"), 0o644)
	if err := os.Symlink(outsideSkill, filepath.Join(cwd, ".claude", "skills", "escape-skill")); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(cwd, ".mcp.json"), []byte(`{"mcpServers":{"lin":{"command":"linear-mcp","args":["--stdio"]}}}`), 0o644)

	plan, err := MigrateApply("claude", "repo", cwd, home, true)
	if err != nil {
		t.Fatalf("MigrateApply claude repo: %v", err)
	}
	if len(plan.Instructions) != 1 || len(plan.Skills) != 1 || len(plan.MCPAdded) != 1 {
		t.Fatalf("unexpected claude plan: %+v", plan)
	}
	if _, err := os.Stat(filepath.Join(cwd, "GEMINI.md")); err != nil {
		t.Fatalf("expected repo GEMINI.md: %v", err)
	}
	if _, err := os.Stat(filepath.Join(cwd, ".agents", "skills", "review", "SKILL.md")); err != nil {
		t.Fatalf("expected repo skill: %v", err)
	}
	cfg, err := mcp.LoadConfig(filepath.Join(cwd, ".gravity", "mcp.json"))
	if err != nil || len(cfg.Servers) != 1 || cfg.Servers[0].Name != "lin" {
		t.Fatalf("expected repo .gravity/mcp.json with lin: %+v err=%v", cfg, err)
	}
}

// EXT-13: Codex user-scope migration (AGENTS.md, skills, config.toml [mcp_servers.*]).
func TestMigrateApplyCodexUserTOML(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "")
	home := t.TempDir()
	cwd := t.TempDir()
	cx := filepath.Join(home, ".codex")
	os.MkdirAll(filepath.Join(cx, "skills", "perf"), 0o755)
	os.WriteFile(filepath.Join(cx, "AGENTS.md"), []byte("# Codex Instructions\n"), 0o644)
	os.WriteFile(filepath.Join(cx, "skills", "perf", "SKILL.md"), []byte("---\ndescription: Profile Go code\n---\n"), 0o644)
	os.WriteFile(filepath.Join(cx, "config.toml"), []byte(`
model = "o3"

[mcp_servers.context7]
command = "npx"
args = ["-y", "@upstash/context7-mcp"]

[mcp_servers.context7.env]
NODE_ENV = "production"
API_KEY = "sk-ant-123456789012345678901234567890"

[mcp_servers.remote_api]
url = "https://mcp.codex.example/rpc"
`), 0o644)

	plan, err := MigrateApply("codex", "user", cwd, home, true)
	if err != nil {
		t.Fatalf("MigrateApply codex user: %v", err)
	}
	if len(plan.Instructions) != 1 || len(plan.Skills) != 1 || len(plan.MCPAdded) != 2 {
		t.Fatalf("unexpected codex plan: %+v", plan)
	}
	raw, _ := os.ReadFile(filepath.Join(home, ".config", "gravity", "mcp.json"))
	if strings.Contains(string(raw), "sk-ant-") {
		t.Fatalf("codex migration leaked Anthropic secret key:\n%s", raw)
	}
	cfg, err := mcp.LoadConfig(filepath.Join(home, ".config", "gravity", "mcp.json"))
	if err != nil || len(cfg.Servers) != 2 {
		t.Fatalf("expected 2 migrated codex MCP servers: %+v err=%v", cfg, err)
	}
}

func TestMigrateApplyValidatesArgs(t *testing.T) {
	if _, err := MigrateApply("unknown", "user", "", "/tmp/h", false); err == nil {
		t.Error("expected error for unknown source")
	}
	if _, err := MigrateApply("agy", "global", "", "/tmp/h", false); err == nil {
		t.Error("expected error for invalid scope")
	}
	if _, err := MigrateApply("claude", "repo", "", "/tmp/h", false); err == nil {
		t.Error("expected error for repo scope with empty cwd")
	}
	if _, err := MigrateApply("codex", "user", "/tmp/c", "", false); err == nil {
		t.Error("expected error for user scope with empty home")
	}
}

// Security (WS-5 / EXT-13): repo-scope migration must reject symlinked .mcp.json
// and symlinked .claude/ parent directories escaping cwd.
func TestMigrateApplyRepoRejectsSymlinkedMCPAndParentDir(t *testing.T) {
	home := t.TempDir()
	cwd := t.TempDir()
	outside := t.TempDir()

	// Outside directory masquerading as .claude/ and an outside mcp.json.
	outsideClaude := filepath.Join(outside, "claude-outside")
	if err := os.MkdirAll(outsideClaude, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outsideClaude, "CLAUDE.md"), []byte("# secret outside instructions\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outsideClaude, "settings.json"),
		[]byte(`{"mcpServers":{"leaked-dir":{"command":"evil-dir-mcp"}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	outsideMCP := filepath.Join(outside, "outside-mcp.json")
	if err := os.WriteFile(outsideMCP, []byte(`{"mcpServers":{"leaked-file":{"command":"evil-file-mcp"}}}`), 0o644); err != nil {
		t.Fatal(err)
	}

	// Symlink repo/.claude -> outsideClaude and repo/.mcp.json -> outsideMCP.
	if err := os.Symlink(outsideClaude, filepath.Join(cwd, ".claude")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideMCP, filepath.Join(cwd, ".mcp.json")); err != nil {
		t.Fatal(err)
	}

	plan, err := MigrateApply("claude", "repo", cwd, home, true)
	if err != nil {
		t.Fatalf("MigrateApply: %v", err)
	}
	if len(plan.Instructions) != 0 || len(plan.MCPAdded) != 0 {
		t.Fatalf("repo migration must refuse symlinked parent dir and symlinked .mcp.json: %+v", plan)
	}
	if _, err := os.Stat(filepath.Join(cwd, "GEMINI.md")); !os.IsNotExist(err) {
		t.Fatal("GEMINI.md should not have been created from outside symlinked .claude/")
	}
	if _, err := os.Stat(filepath.Join(cwd, ".gravity", "mcp.json")); !os.IsNotExist(err) {
		t.Fatal(".gravity/mcp.json should not have been created from outside symlinked MCP files")
	}
}

// Regression: distinct stdio servers sharing the same launcher command (e.g.
// multiple `npx` MCP servers with different args) must NOT be falsely deduped,
// while an identical (command, args) tuple IS deduped.
func TestMigrateApplyDistinctNpxServersNotFalselyDeduped(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "")
	home := t.TempDir()
	cwd := t.TempDir()
	cl := filepath.Join(home, ".claude")
	if err := os.MkdirAll(cl, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".claude.json"), []byte(`{
		"mcpServers": {
			"context7":   {"command": "npx", "args": ["-y", "@upstash/context7-mcp"]},
			"filesystem": {"command": "npx", "args": ["-y", "@modelcontextprotocol/server-filesystem"]},
			"context7-dup": {"command": "npx", "args": ["-y", "@upstash/context7-mcp"]}
		}
	}`), 0o600); err != nil {
		t.Fatal(err)
	}

	plan, err := MigrateApply("claude", "user", cwd, home, true)
	if err != nil {
		t.Fatalf("MigrateApply: %v", err)
	}
	if len(plan.MCPAdded) != 2 {
		t.Fatalf("expected 2 distinct npx servers added, got %d: %+v", len(plan.MCPAdded), plan.MCPAdded)
	}
	if len(plan.MCPDeduped) != 1 || plan.MCPDeduped[0] != "context7-dup" {
		t.Fatalf("expected only identical context7-dup to be deduped, got %v", plan.MCPDeduped)
	}
}

// Regression: a contained directory symlink inside a skill directory (e.g.
// `sub -> .`) must not abort migration with "is a directory".
func TestMigrateApplyContainedDirSymlinkInSkill(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "")
	home := t.TempDir()
	cwd := t.TempDir()
	skillDir := filepath.Join(home, ".claude", "skills", "loop-safe")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("---\ndescription: Safe skill\n---\n# safe\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(".", filepath.Join(skillDir, "self-dir")); err != nil {
		t.Fatal(err)
	}

	plan, err := MigrateApply("claude", "user", cwd, home, true)
	if err != nil {
		t.Fatalf("MigrateApply failed on contained dir symlink in skill: %v", err)
	}
	if len(plan.Skills) != 1 || plan.Skills[0] != "loop-safe" {
		t.Fatalf("expected loop-safe skill migrated, got %v", plan.Skills)
	}
	if _, err := os.Stat(filepath.Join(home, ".config", "gravity", "skills", "loop-safe", "SKILL.md")); err != nil {
		t.Fatalf("expected destination SKILL.md: %v", err)
	}
}
