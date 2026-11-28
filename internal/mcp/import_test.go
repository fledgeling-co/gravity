package mcp

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestPlanAndApplyImportAllSourcesDedupAndNoSecrets(t *testing.T) {
	home := t.TempDir()
	xdgConfig := filepath.Join(home, ".config")

	// 1. Claude Desktop config (platform-appropriate path).
	var desktopPath string
	if runtime.GOOS == "darwin" {
		desktopPath = filepath.Join(home, "Library", "Application Support", "Claude", "claude_desktop_config.json")
	} else {
		desktopPath = filepath.Join(xdgConfig, "Claude", "claude_desktop_config.json")
	}
	_ = os.MkdirAll(filepath.Dir(desktopPath), 0o755)
	_ = os.WriteFile(desktopPath, []byte(`{
		"mcpServers": {
			"filesystem": {
				"command": "npx",
				"args": ["-y", "@modelcontextprotocol/server-filesystem", "/tmp"],
				"env": {
					"LOG_LEVEL": "info",
					"GITHUB_TOKEN": "ghp_1234567890abcdefghij1234567890",
					"SAFE_REF": "${MY_SAFE_VAR}"
				}
			},
			"dup-router": {
				"url": "http://127.0.0.1:8879/mcp"
			}
		}
	}`), 0o644)

	// 2. Claude Code config (~/.claude.json) with literal auth header (must be stripped).
	_ = os.WriteFile(filepath.Join(home, ".claude.json"), []byte(`{
		"mcpServers": {
			"linear": {
				"type": "http",
				"url": "https://mcp.linear.app/mcp",
				"headers": {
					"Authorization": "Bearer sk-ant-secretvalue1234567890123456",
					"X-Org": "${LINEAR_ORG}"
				}
			},
			"filesystem": {
				"command": "npx",
				"args": ["-y", "@modelcontextprotocol/server-filesystem", "/tmp"]
			}
		}
	}`), 0o644)

	// 3. agy config (~/.gemini/config/mcp_config.json) with secret in args (must be skipped).
	_ = os.MkdirAll(filepath.Join(home, ".gemini", "config"), 0o755)
	_ = os.WriteFile(filepath.Join(home, ".gemini", "config", "mcp_config.json"), []byte(`{
		"mcpServers": {
			"agy-docs": {
				"serverUrl": "https://docs.example.com/mcp"
			},
			"leaky-args": {
				"command": "tool",
				"args": ["--key", "AIzaSyD12345678901234567890123456789012"]
			}
		}
	}`), 0o644)

	// 4. Codex TOML config (~/.codex/config.toml).
	_ = os.MkdirAll(filepath.Join(home, ".codex"), 0o755)
	_ = os.WriteFile(filepath.Join(home, ".codex", "config.toml"), []byte(`
# Codex MCP servers
[mcp_servers.context7]
command = "npx"
args = [
  "-y",
  "@upstash/context7-mcp"
]

[mcp_servers.context7.env]
NODE_ENV = "production"
API_SECRET = "raw-codex-secret"

[mcp_servers."codex-remote"]
url = "https://mcp.codex.example.com/v1"
bearer_token_env_var = "CODEX_MCP_TOKEN"
env_http_headers = { "X-Team" = "CODEX_TEAM" }
http_headers = { "X-Raw" = "literal-must-strip" }
`), 0o644)

	existing := &Config{
		Servers: []ServerConfig{
			{Name: "router", Transport: HTTP, URL: "http://127.0.0.1:8879/mcp", Scope: ScopeUser},
		},
	}

	plan, err := PlanImport(AllImportSources(), home, xdgConfig, existing)
	if err != nil {
		t.Fatalf("PlanImport: %v", err)
	}

	// Expected ToAdd: filesystem (claude-desktop), linear (claude-code), agy-docs (agy), context7 (codex), codex-remote (codex).
	gotNames := map[string]ImportedServer{}
	for _, it := range plan.ToAdd {
		gotNames[it.Config.Name] = it
	}
	for _, want := range []string{"filesystem", "linear", "agy-docs", "context7", "codex-remote"} {
		if _, ok := gotNames[want]; !ok {
			t.Errorf("plan.ToAdd missing %q; got=%+v deduped=%+v skipped=%+v", want, plan.ToAdd, plan.Deduped, plan.Skipped)
		}
	}
	if len(plan.Deduped) != 2 {
		t.Errorf("expected 2 deduped (dup-router by URL, filesystem by name), got %+v", plan.Deduped)
	}
	if len(plan.Skipped) != 1 || plan.Skipped[0].Name != "leaky-args" {
		t.Errorf("expected leaky-args skipped for secret in args, got %+v", plan.Skipped)
	}

	// Verify secret stripping on filesystem, linear, context7, and codex-remote.
	if _, hasSecret := gotNames["filesystem"].Config.Env["GITHUB_TOKEN"]; hasSecret {
		t.Error("GITHUB_TOKEN must not be copied into imported config")
	}
	if gotNames["filesystem"].Config.Env["LOG_LEVEL"] != "info" || gotNames["filesystem"].Config.Env["SAFE_REF"] != "${MY_SAFE_VAR}" {
		t.Errorf("safe env entries lost: %+v", gotNames["filesystem"].Config.Env)
	}
	if _, hasAuth := gotNames["linear"].Config.Headers["Authorization"]; hasAuth {
		t.Error("literal Authorization header must not be copied")
	}
	if gotNames["linear"].Config.Headers["X-Org"] != "${LINEAR_ORG}" {
		t.Errorf("safe header ref lost: %+v", gotNames["linear"].Config.Headers)
	}
	if gotNames["codex-remote"].Config.Headers["Authorization"] != "Bearer ${CODEX_MCP_TOKEN}" ||
		gotNames["codex-remote"].Config.Headers["X-Team"] != "${CODEX_TEAM}" {
		t.Errorf("codex env header refs wrong: %+v", gotNames["codex-remote"].Config.Headers)
	}
	if _, hasRaw := gotNames["codex-remote"].Config.Headers["X-Raw"]; hasRaw {
		t.Error("literal codex http_headers entry must be stripped")
	}

	// Dry-run wrote nothing; ApplyImport writes 0600 file containing zero secrets.
	savePath := filepath.Join(t.TempDir(), "mcp.json")
	if _, err := os.Stat(savePath); !os.IsNotExist(err) {
		t.Fatal("PlanImport should be dry-run only")
	}
	added, err := ApplyImport(plan, existing, savePath)
	if err != nil || added != 5 {
		t.Fatalf("ApplyImport added=%d err=%v", added, err)
	}
	raw, err := os.ReadFile(savePath)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"ghp_1234567890", "sk-ant-secretvalue", "AIzaSyD1234567890", "raw-codex-secret", "literal-must-strip"} {
		if strings.Contains(string(raw), secret) {
			t.Fatalf("persisted mcp.json leaked secret %q:\n%s", secret, string(raw))
		}
	}
}
