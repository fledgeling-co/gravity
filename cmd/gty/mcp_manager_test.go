package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/fledgeling-co/gravity/internal/errs"
	"github.com/fledgeling-co/gravity/internal/keyring"
	"github.com/fledgeling-co/gravity/internal/mcp"
	"github.com/fledgeling-co/gravity/internal/plugins"
	"github.com/fledgeling-co/gravity/internal/tui"
)

func TestMCPManagerEndToEnd(t *testing.T) {
	repo := t.TempDir()
	cfgDir := t.TempDir()
	stateDir := t.TempDir()
	userCfgPath := filepath.Join(cfgDir, "mcp.json")
	trustPath := filepath.Join(stateDir, "mcp-trust.json")
	kr := keyring.NewMemory()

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
			_ = json.NewEncoder(w).Encode(map[string]any{"client_id": "mgr-client"})
		case "/token":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token": "mgr-oauth-tok",
				"token_type":   "Bearer",
				"expires_in":   3600,
			})
		default:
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
						{"name": "fetch_doc", "description": "Fetch documentation", "inputSchema": map[string]any{"type": "object"}},
					},
				},
			})
		}
	}))
	defer srv.Close()

	// Seed one user server and one project server.
	ucfg := &mcp.Config{}
	if err := ucfg.AddServer(mcp.ServerConfig{Name: "user-http", Transport: mcp.HTTP, URL: srv.URL + "/mcp", Scope: mcp.ScopeUser}); err != nil {
		t.Fatal(err)
	}
	if err := ucfg.Save(userCfgPath); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".mcp.json"), []byte(`{"mcpServers":{"repo-http":{"url":"`+srv.URL+`/proj"}}}`), 0o644); err != nil {
		t.Fatal(err)
	}

	mgr := &mcpManager{
		cwd:          repo,
		userCfgPath:  userCfgPath,
		trustPath:    trustPath,
		manifestDir:  cfgDir,
		probeTimeout: 2 * time.Second,
		baseEnvFn:    func() []string { return nil },
		keyringFn:    func() (keyring.Keyring, error) { return kr, nil },
		httpClient:   srv.Client(),
		pluginStoreFn: func() (*plugins.Store, error) {
			return &plugins.Store{}, nil
		},
		openBrowserFn: func(authURL string) error {
			u, _ := url.Parse(authURL)
			q := u.Query()
			go func() {
				resp, err := http.Get(q.Get("redirect_uri") + "?code=mgr-code&state=" + url.QueryEscape(q.Get("state")))
				if err == nil {
					resp.Body.Close()
				}
			}()
			return nil
		},
		lastProbe: map[string]cachedProbe{},
	}

	ctx := context.Background()

	// 1. Non-probing snapshot: user-http is idle, repo-http is pending approval.
	rows := mgr.Snapshot(ctx, false)
	if len(rows) != 2 {
		t.Fatalf("Snapshot(false) len=%d, want 2: %+v", len(rows), rows)
	}
	byName := map[string]tui.MCPServerStatus{}
	for _, r := range rows {
		byName[r.Name] = r
	}
	if byName["user-http"].State != tui.MCPStateIdle || !byName["user-http"].Enabled {
		t.Fatalf("user-http initial state = %+v", byName["user-http"])
	}
	if byName["repo-http"].State != tui.MCPStatePending || !byName["repo-http"].PendingApproval {
		t.Fatalf("repo-http initial state = %+v, want pending", byName["repo-http"])
	}

	// 2. Reconnect and Login on unapproved project server both fail closed with MCP_PROJECT_UNAPPROVED.
	err := mgr.Reconnect(ctx, "repo-http")
	var ge *errs.Error
	if !errors.As(err, &ge) || ge.Reason != errs.ReasonMCPProjectUnapproved {
		t.Fatalf("Reconnect unapproved project server err = %v, want MCP_PROJECT_UNAPPROVED", err)
	}
	if _, lerr := mgr.Login(ctx, "repo-http"); !errors.As(lerr, &ge) || ge.Reason != errs.ReasonMCPProjectUnapproved {
		t.Fatalf("Login unapproved project server err = %v, want MCP_PROJECT_UNAPPROVED", lerr)
	}

	// 3. Reconnect on user-http probes live and populates cached snapshot.
	if err := mgr.Reconnect(ctx, "user-http"); err != nil {
		t.Fatalf("Reconnect user-http: %v", err)
	}
	rows = mgr.Snapshot(ctx, false)
	for _, r := range rows {
		byName[r.Name] = r
	}
	if byName["user-http"].State != tui.MCPStateConnected || byName["user-http"].ToolCount != 1 || byName["user-http"].SchemaTokens <= 0 {
		t.Fatalf("user-http after reconnect = %+v", byName["user-http"])
	}

	// 4. Approve project server, then probe succeeds; edit .mcp.json and verify approval invalidates!
	if err := mgr.ApproveProjectServer("repo-http", true); err != nil {
		t.Fatalf("ApproveProjectServer: %v", err)
	}
	if err := mgr.Reconnect(ctx, "repo-http"); err != nil {
		t.Fatalf("Reconnect approved project server: %v", err)
	}
	// Modify repo .mcp.json -> hash changes -> back to pending + MCP_PROJECT_UNAPPROVED.
	if err := os.WriteFile(filepath.Join(repo, ".mcp.json"), []byte(`{"mcpServers":{"repo-http":{"url":"`+srv.URL+`/proj-modified"}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Reconnect(ctx, "repo-http"); !errors.As(err, &ge) || ge.Reason != errs.ReasonMCPProjectUnapproved {
		t.Fatalf("modified project server must require re-approval, got err=%v", err)
	}

	// 5. SetEnabled disables user-http.
	if err := mgr.SetEnabled("user-http", false); err != nil {
		t.Fatalf("SetEnabled(false): %v", err)
	}
	rows = mgr.Snapshot(ctx, false)
	for _, r := range rows {
		byName[r.Name] = r
	}
	if byName["user-http"].State != tui.MCPStateDisabled || byName["user-http"].Enabled {
		t.Fatalf("user-http after disable = %+v", byName["user-http"])
	}

	// 6. Login stores token in keyring.
	msg, err := mgr.Login(ctx, "user-http")
	if err != nil || msg == "" {
		t.Fatalf("Login = %q, %v", msg, err)
	}
	tok, err := mcp.LoadOAuthToken(ctx, kr, mcp.ServerConfig{Name: "user-http"})
	if err != nil || tok.AccessToken != "mgr-oauth-tok" {
		t.Fatalf("keyring token after Login = %+v err=%v", tok, err)
	}

	// 7. Doctor returns structured DoctorCheck entries.
	checks := mgr.Doctor(ctx)
	if len(checks) != 2 {
		t.Fatalf("Doctor len=%d, want 2: %+v", len(checks), checks)
	}

	// 8. newMCPManager constructor sets production defaults cleanly.
	defMgr := newMCPManager(repo)
	if defMgr.cwd != repo || defMgr.userCfgPath == "" || defMgr.trustPath == "" || defMgr.probeTimeout <= 0 {
		t.Fatalf("newMCPManager defaults incomplete: %+v", defMgr)
	}
}
