package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fledgeling-co/gravity/internal/cli"
	"github.com/fledgeling-co/gravity/internal/keyring"
	"github.com/fledgeling-co/gravity/internal/mcp"
	"github.com/fledgeling-co/gravity/internal/outcome"
)

func setupMCPCmdTestEnv(t *testing.T) (repo string, kr *keyring.Memory, stderr *bytes.Buffer) {
	t.Helper()
	cfgHome := t.TempDir()
	stateHome := t.TempDir()
	repo = t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfgHome)
	t.Setenv("XDG_STATE_HOME", stateHome)
	t.Setenv("HOME", t.TempDir())

	origCWD, _ := os.Getwd()
	if err := os.Chdir(repo); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(origCWD) })

	kr = keyring.NewMemory()
	stderr = &bytes.Buffer{}
	origStdin, origStderr := mcpStdin, mcpStderr
	origKR, origBrowser, origHTTP, origTimeout := mcpKeyringFn, mcpOpenBrowserFn, mcpHTTPClient, mcpProbeTimeout
	mcpStderr = stderr
	mcpKeyringFn = func() (keyring.Keyring, error) { return kr, nil }
	mcpProbeTimeout = 500 * time.Millisecond
	t.Cleanup(func() {
		mcpStdin = origStdin
		mcpStderr = origStderr
		mcpKeyringFn = origKR
		mcpOpenBrowserFn = origBrowser
		mcpHTTPClient = origHTTP
		mcpProbeTimeout = origTimeout
	})
	return repo, kr, stderr
}

func TestCmdMCPManageFullLifecycle(t *testing.T) {
	repo, _, stderr := setupMCPCmdTestEnv(t)

	// Start a live local HTTP MCP server for real status/doctor/get probing.
	liveSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer live-secret" {
			http.Error(w, "missing auth", http.StatusUnauthorized)
			return
		}
		var req struct {
			ID int `json:"id"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"jsonrpc": "2.0",
			"id":      req.ID,
			"result": map[string]any{
				"tools": []map[string]any{
					{"name": "search_code", "description": "Search code", "inputSchema": map[string]any{"type": "object"}},
				},
			},
		})
	}))
	defer liveSrv.Close()
	mcpHTTPClient = liveSrv.Client()
	t.Setenv("MCP_LIVE_TOKEN", "live-secret")

	var out bytes.Buffer

	// 1. add rejects literal secret in --header (SEC-1).
	code := cmdMCPManage(cli.Invocation{
		Group:       "mcp",
		Command:     "add",
		Positionals: []string{"bad"},
		Flags: map[string]string{
			"http":   liveSrv.URL,
			"header": "Authorization=Bearer raw-literal-secret",
		},
	}, &out)
	if code == outcome.ExitDone {
		t.Fatalf("expected literal header secret to fail, stdout=%q", out.String())
	}
	if !strings.Contains(stderr.String(), "SECRET_IN_CONFIG") {
		t.Fatalf("expected SECRET_IN_CONFIG in stderr, got %q", stderr.String())
	}

	// 2. add with --http and --header=${MCP_LIVE_TOKEN} succeeds.
	out.Reset()
	stderr.Reset()
	code = cmdMCPManage(cli.Invocation{
		Group:       "mcp",
		Command:     "add",
		Positionals: []string{"docs"},
		Flags: map[string]string{
			"http":   liveSrv.URL,
			"header": "Authorization=Bearer ${MCP_LIVE_TOKEN}",
			"scope":  "user",
		},
	}, &out)
	if code != outcome.ExitDone || !strings.Contains(out.String(), "added MCP server docs") {
		t.Fatalf("add docs code=%d out=%q err=%q", code, out.String(), stderr.String())
	}

	// 3. add-json from stdin ("-") adds a second server.
	out.Reset()
	mcpStdin = strings.NewReader(`{"command":"/bin/echo","args":["hello"],"env":{"LOG":"info"}}`)
	code = cmdMCPManage(cli.Invocation{
		Group:       "mcp",
		Command:     "add-json",
		Positionals: []string{"echo-stdio", "-"},
	}, &out)
	if code != outcome.ExitDone || !strings.Contains(out.String(), "added MCP server echo-stdio") {
		t.Fatalf("add-json code=%d out=%q err=%q", code, out.String(), stderr.String())
	}

	// 4. disable echo-stdio so status skips probing it.
	out.Reset()
	if code := cmdMCPManage(cli.Invocation{Group: "mcp", Command: "disable", Positionals: []string{"echo-stdio"}}, &out); code != outcome.ExitDone {
		t.Fatalf("disable code=%d err=%q", code, stderr.String())
	}

	// 5. Add a project-scoped server (must stay pending approval and never be dialed).
	out.Reset()
	code = cmdMCPManage(cli.Invocation{
		Group:       "mcp",
		Command:     "add",
		Positionals: []string{"proj-srv"},
		Flags: map[string]string{
			"http":  liveSrv.URL,
			"scope": "project",
		},
	}, &out)
	if code != outcome.ExitDone || !strings.Contains(out.String(), "pending approval") {
		t.Fatalf("add project server code=%d out=%q err=%q", code, out.String(), stderr.String())
	}

	// 6. list shows user, disabled, and project pending approval.
	out.Reset()
	if code := cmdMCPManage(cli.Invocation{Group: "mcp", Command: "list"}, &out); code != outcome.ExitDone {
		t.Fatalf("list code=%d err=%q", code, stderr.String())
	}
	for _, want := range []string{"docs", "user", "echo-stdio", "disabled", "proj-srv", "project", "pending approval"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("list output missing %q:\n%s", want, out.String())
		}
	}

	// 7. status ACTUALLY probes live docs server (connected, 1 tools, tok) and skips disabled/pending.
	out.Reset()
	if code := cmdMCPManage(cli.Invocation{Group: "mcp", Command: "status"}, &out); code != outcome.ExitDone {
		t.Fatalf("status code=%d out=%q err=%q", code, out.String(), stderr.String())
	}
	for _, want := range []string{"docs", "connected", "1 tools", "tok", "echo-stdio", "disabled", "proj-srv", "pending"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("status output missing %q:\n%s", want, out.String())
		}
	}

	// 8. status <name> probes single server; unknown server returns ExitError.
	out.Reset()
	if code := cmdMCPManage(cli.Invocation{Group: "mcp", Command: "status", Positionals: []string{"docs"}}, &out); code != outcome.ExitDone || !strings.Contains(out.String(), "connected") {
		t.Fatalf("status docs code=%d out=%q", code, out.String())
	}
	if code := cmdMCPManage(cli.Invocation{Group: "mcp", Command: "status", Positionals: []string{"missing"}}, &out); code == outcome.ExitDone {
		t.Fatal("status missing should fail")
	}

	// 9. get <name> prints full config, header names (never values, SEC-2), and live tools + token cost.
	out.Reset()
	if code := cmdMCPManage(cli.Invocation{Group: "mcp", Command: "get", Positionals: []string{"docs"}}, &out); code != outcome.ExitDone {
		t.Fatalf("get docs code=%d err=%q", code, stderr.String())
	}
	for _, want := range []string{"name:", "docs", "headers:       Authorization", "search_code", "schema tokens"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("get docs missing %q:\n%s", want, out.String())
		}
	}
	if strings.Contains(out.String(), "live-secret") || strings.Contains(out.String(), "Bearer ") {
		t.Fatalf("get docs leaked header value:\n%s", out.String())
	}

	// 10. doctor passes (ok for docs & disabled, warn for pending project).
	out.Reset()
	if code := cmdMCPManage(cli.Invocation{Group: "mcp", Command: "doctor"}, &out); code != outcome.ExitDone {
		t.Fatalf("doctor code=%d out=%q err=%q", code, out.String(), stderr.String())
	}
	if !strings.Contains(out.String(), "OK") || !strings.Contains(out.String(), "WARN") {
		t.Errorf("doctor output unexpected:\n%s", out.String())
	}

	// 11. enable + remove.
	out.Reset()
	if code := cmdMCPManage(cli.Invocation{Group: "mcp", Command: "enable", Positionals: []string{"echo-stdio"}}, &out); code != outcome.ExitDone {
		t.Fatalf("enable code=%d", code)
	}
	if code := cmdMCPManage(cli.Invocation{Group: "mcp", Command: "remove", Positionals: []string{"echo-stdio"}}, &out); code != outcome.ExitDone {
		t.Fatalf("remove code=%d", code)
	}

	// 12. reset-project-choices clears trust entries for current repo.
	trust, err := mcp.LoadTrustStore(mcp.DefaultTrustPath())
	if err != nil {
		t.Fatal(err)
	}
	if err := trust.Approve(repo, "proj-srv", "abc123"); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if code := cmdMCPManage(cli.Invocation{Group: "mcp", Command: "reset-project-choices"}, &out); code != outcome.ExitDone || !strings.Contains(out.String(), "reset 1") {
		t.Fatalf("reset-project-choices code=%d out=%q err=%q", code, out.String(), stderr.String())
	}
}

func TestCmdMCPImportDryRunAndApply(t *testing.T) {
	_, _, stderr := setupMCPCmdTestEnv(t)
	home, _ := os.UserHomeDir()

	// Seed a claude-code config with one server containing a raw secret header.
	if err := os.WriteFile(filepath.Join(home, ".claude.json"), []byte(`{
		"mcpServers": {
			"github": {
				"type": "http",
				"url": "https://api.githubcopilot.com/mcp",
				"headers": {
					"Authorization": "Bearer ghp_012345678901234567890123456789",
					"X-App": "${GH_APP}"
				}
			}
		}
	}`), 0o644); err != nil {
		t.Fatal(err)
	}

	// Dry-run prints plan without modifying mcp.json.
	var out bytes.Buffer
	code := cmdMCPManage(cli.Invocation{
		Group:       "mcp",
		Command:     "import",
		Positionals: []string{"claude-code"},
	}, &out)
	if code != outcome.ExitDone || !strings.Contains(out.String(), "dry-run") || !strings.Contains(out.String(), "github") {
		t.Fatalf("import dry-run code=%d out=%q err=%q", code, out.String(), stderr.String())
	}
	cfg, _ := mcp.LoadConfig(globalMCPConfigPath())
	if len(cfg.Servers) != 0 {
		t.Fatalf("dry-run modified mcp.json: %+v", cfg.Servers)
	}

	// --apply writes sanitized config with zero secrets.
	out.Reset()
	code = cmdMCPManage(cli.Invocation{
		Group:       "mcp",
		Command:     "import",
		Positionals: []string{"claude-code"},
		Bools:       map[string]bool{"apply": true},
	}, &out)
	if code != outcome.ExitDone || !strings.Contains(out.String(), "imported 1") {
		t.Fatalf("import --apply code=%d out=%q err=%q", code, out.String(), stderr.String())
	}
	raw, err := os.ReadFile(globalMCPConfigPath())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "ghp_") {
		t.Fatalf("import --apply leaked secret into mcp.json:\n%s", string(raw))
	}
	if !strings.Contains(string(raw), "${GH_APP}") {
		t.Fatalf("import --apply dropped safe header ref:\n%s", string(raw))
	}
}

func TestCmdMCPLoginAndLogout(t *testing.T) {
	_, kr, stderr := setupMCPCmdTestEnv(t)

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/oauth-authorization-server":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"issuer":                           srv.URL,
				"authorization_endpoint":           srv.URL + "/auth",
				"token_endpoint":                   srv.URL + "/token",
				"registration_endpoint":            srv.URL + "/register",
				"code_challenge_methods_supported": []string{"S256"},
			})
		case "/register":
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{"client_id": "cli-test-client"})
		case "/token":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token": "cli-oauth-access",
				"token_type":   "Bearer",
				"expires_in":   3600,
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	mcpHTTPClient = srv.Client()
	mcpOpenBrowserFn = func(authURL string) error {
		u, _ := url.Parse(authURL)
		q := u.Query()
		go func() {
			resp, err := http.Get(q.Get("redirect_uri") + "?code=ok-code&state=" + url.QueryEscape(q.Get("state")))
			if err == nil {
				resp.Body.Close()
			}
		}()
		return nil
	}

	var out bytes.Buffer
	if code := cmdMCPManage(cli.Invocation{
		Group:       "mcp",
		Command:     "add",
		Positionals: []string{"oauth-srv"},
		Flags:       map[string]string{"http": srv.URL + "/mcp"},
	}, &out); code != outcome.ExitDone {
		t.Fatalf("add oauth-srv failed: %q", stderr.String())
	}

	out.Reset()
	if code := cmdMCPManage(cli.Invocation{
		Group:       "mcp",
		Command:     "login",
		Positionals: []string{"oauth-srv"},
	}, &out); code != outcome.ExitDone {
		t.Fatalf("login code=%d out=%q err=%q", code, out.String(), stderr.String())
	}
	if strings.Contains(out.String(), "cli-oauth-access") {
		t.Fatal("login printed raw access token to stdout")
	}
	tok, err := mcp.LoadOAuthToken(context.Background(), kr, mcp.ServerConfig{Name: "oauth-srv"})
	if err != nil || tok.AccessToken != "cli-oauth-access" {
		t.Fatalf("keyring token = %+v err=%v", tok, err)
	}

	out.Reset()
	if code := cmdMCPManage(cli.Invocation{
		Group:       "mcp",
		Command:     "logout",
		Positionals: []string{"oauth-srv"},
	}, &out); code != outcome.ExitDone || !strings.Contains(out.String(), "removed OAuth credentials") {
		t.Fatalf("logout code=%d out=%q err=%q", code, out.String(), stderr.String())
	}
	if _, err := mcp.LoadOAuthToken(context.Background(), kr, mcp.ServerConfig{Name: "oauth-srv"}); err == nil {
		t.Fatal("expected token removed after logout")
	}
}

// Regression: `gty mcp get` must not panic slicing ConfigSHA256 when a server
// with Scope="project" lives in user config (ConfigSHA256 initially empty).
func TestCmdMCPGetProjectScopeInUserConfigNoPanic(t *testing.T) {
	_, _, stderr := setupMCPCmdTestEnv(t)

	cfg := &mcp.Config{}
	if err := cfg.AddServer(mcp.ServerConfig{
		Name:      "proj-in-user",
		Transport: mcp.HTTP,
		URL:       "http://127.0.0.1:1/mcp",
		Scope:     mcp.ScopeProject,
	}); err != nil {
		t.Fatal(err)
	}
	if err := cfg.Save(globalMCPConfigPath()); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	code := cmdMCPManage(cli.Invocation{
		Group:       "mcp",
		Command:     "get",
		Positionals: []string{"proj-in-user"},
	}, &out)
	if code != outcome.ExitDone {
		t.Fatalf("get proj-in-user code=%d err=%q", code, stderr.String())
	}
	if !strings.Contains(out.String(), "trust:") || !strings.Contains(out.String(), "sha256:") {
		t.Fatalf("get proj-in-user missing trust/sha256 line:\n%s", out.String())
	}
}
