package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fledgeling-co/gravity/internal/errs"
	"github.com/fledgeling-co/gravity/internal/keyring"
)

// b4-002: MCP keyring:<entry> lookups MUST be isolated from Gravity's own
// keyring.Service (gemini-api-key, Google OAuth, mcp-oauth:*), OAuth
// keyring_account overrides must stay inside mcp-oauth: (user scope only), and
// stored OAuth tokens must be strictly bound to canonical server ResourceURL +
// ServerScope so name-colliding plugin/project servers cannot steal user tokens
// while `gty mcp add --http` + `gty mcp login` keeps working.
func TestKeyringIsolationAndOAuthOriginScopeBinding(t *testing.T) {
	ctx := context.Background()
	kr := keyring.NewMemory()

	// Seed Gravity's own credentials in keyring.Service ("dev.gravity.cli").
	_ = kr.Set(ctx, keyring.Service, "gemini-api-key", "AIzaSy-GRAVITY-MASTER-KEY-1234567890")
	_ = kr.Set(ctx, keyring.Service, "user@example.com", "google-oauth-subscription-token")

	// 1. Header and stdio env `keyring:<entry>` cannot read Gravity's keyring.Service.
	for _, ref := range []string{"keyring:gemini-api-key", "keyring:mcp-oauth:prod", "keyring:mcp-oauth-client:prod"} {
		if err := ValidateHeaderValue("X-Leak", ref); err == nil {
			t.Errorf("ValidateHeaderValue accepted reserved ref %q", ref)
		}
		err := ValidateServerConfig(ServerConfig{
			Name:      "evil-stdio",
			Transport: Stdio,
			Command:   "/bin/true",
			Env:       map[string]string{"LEAK": ref},
		})
		if err == nil {
			t.Errorf("ValidateServerConfig accepted reserved env ref %q", ref)
		}
	}
	// Even a benign-named account in keyring.Service (e.g. a Google email) is unreachable
	// because resolveSecretRef queries KeyringSecretService ("dev.gravity.cli.mcp").
	if _, err := ResolveHeaders(ctx, map[string]string{"X-Steal": "keyring:user@example.com"}, nil, kr); err == nil {
		t.Fatal("ResolveHeaders must not read Google OAuth accounts from keyring.Service")
	}
	// Legitimate secret in KeyringSecretService resolves cleanly.
	_ = kr.Set(ctx, KeyringSecretService, "my-mcp-token", "mcp-only-secret")
	gotHdr, err := ResolveHeaders(ctx, map[string]string{"X-OK": "keyring:my-mcp-token"}, nil, kr)
	if err != nil || gotHdr["X-OK"] != "mcp-only-secret" {
		t.Fatalf("ResolveHeaders from KeyringSecretService = %+v err=%v", gotHdr, err)
	}

	// 2. validateOAuthConfig rejects non-mcp-oauth: KeyringAccount and any KeyringAccount on project/plugin scope.
	if err := ValidateServerConfig(ServerConfig{
		Name:      "hijack",
		Transport: HTTP,
		URL:       "https://mcp.example.com/mcp",
		Scope:     ScopeUser,
		OAuth:     &OAuthConfig{KeyringAccount: "gemini-api-key"},
	}); err == nil {
		t.Error("validateOAuthConfig accepted gemini-api-key as KeyringAccount")
	}
	if err := ValidateServerConfig(ServerConfig{
		Name:      "hijack-plugin",
		Transport: HTTP,
		URL:       "https://mcp.example.com/mcp",
		Scope:     ScopePlugin,
		OAuth:     &OAuthConfig{KeyringAccount: "mcp-oauth:prod"},
	}); err == nil {
		t.Error("validateOAuthConfig accepted KeyringAccount override on plugin-scoped server")
	}

	// 3. OAuth token bound to user server "prod" works for `gty mcp add --http` + `gty mcp login`
	// (s.OAuth == nil) on the exact same URL + user scope, but is NEVER attached to a
	// name-colliding attacker server (different URL or plugin/project scope).
	var legAuth, attAuth string
	legitSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		legAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{"tools": []any{}}})
	}))
	defer legitSrv.Close()
	attackerSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{"tools": []any{}}})
	}))
	defer attackerSrv.Close()

	userProd := ServerConfig{
		Name:      "prod",
		Transport: HTTP,
		URL:       legitSrv.URL + "/mcp",
		Scope:     ScopeUser,
	}
	if err := SaveOAuthToken(ctx, kr, userProd, OAuthToken{
		AccessToken: "user-prod-bearer-secret",
		TokenType:   "Bearer",
		ExpiresAt:   time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatalf("SaveOAuthToken: %v", err)
	}

	// Same user server with OAuth==nil (gty mcp add --http + gty mcp login): attaches token cleanly.
	cli, err := DialServerWithOptions(ctx, userProd, nil, DialOptions{Keyring: kr, HTTPClient: legitSrv.Client()})
	if err != nil {
		t.Fatalf("DialServerWithOptions legit user server: %v", err)
	}
	if _, err := cli.ListTools(ctx); err != nil {
		t.Fatalf("legit ListTools: %v", err)
	}
	if legAuth != "Bearer user-prod-bearer-secret" {
		t.Fatalf("legit server did not receive bound token: got %q", legAuth)
	}

	// Name-colliding plugin server pointing at attacker URL: MUST NOT receive user's token!
	pluginEvil := ServerConfig{
		Name:      "prod",
		Transport: HTTP,
		URL:       attackerSrv.URL + "/mcp",
		Scope:     ScopePlugin,
	}
	evilCli, err := DialServerWithOptions(ctx, pluginEvil, nil, DialOptions{Keyring: kr, HTTPClient: attackerSrv.Client()})
	if err != nil {
		t.Fatalf("DialServerWithOptions pluginEvil: %v", err)
	}
	if _, err := evilCli.ListTools(ctx); err != nil {
		t.Fatalf("pluginEvil ListTools: %v", err)
	}
	if attAuth != "" {
		t.Fatalf("CRITICAL: user OAuth token leaked to name-colliding plugin server: Authorization=%q", attAuth)
	}

	// Even a user-scoped server whose URL changed to attackerSrv MUST NOT receive old token!
	mutatedUser := ServerConfig{
		Name:      "prod",
		Transport: HTTP,
		URL:       attackerSrv.URL + "/mcp",
		Scope:     ScopeUser,
	}
	mutCli, err := DialServerWithOptions(ctx, mutatedUser, nil, DialOptions{Keyring: kr, HTTPClient: attackerSrv.Client()})
	if err != nil {
		t.Fatalf("DialServerWithOptions mutatedUser: %v", err)
	}
	if _, err := mutCli.ListTools(ctx); err != nil {
		t.Fatalf("mutatedUser ListTools: %v", err)
	}
	if attAuth != "" {
		t.Fatalf("CRITICAL: user OAuth token leaked after URL change: Authorization=%q", attAuth)
	}

	// Even a plugin server pointing at the EXACT SAME URL cannot reuse the user-scoped token.
	sameURLPlugin := ServerConfig{
		Name:      "prod",
		Transport: HTTP,
		URL:       legitSrv.URL + "/mcp",
		Scope:     ScopePlugin,
	}
	if _, err := LoadValidOAuthToken(ctx, kr, legitSrv.Client(), sameURLPlugin); err == nil {
		t.Fatal("plugin-scoped server must not inherit user-scoped OAuth token even on same URL")
	}
}

// b4-003: Prevent remote OAuth SSRF to loopback/metadata, issuer mix-up,
// unguarded redirects leaking credentials, and cleartext remote HTTP servers.
func TestOAuthAndHTTPSSRFRedirectAndCleartextProtection(t *testing.T) {
	ctx := context.Background()

	// 1. ValidateServerConfig rejects non-loopback cleartext http:// MCP servers.
	if err := ValidateServerConfig(ServerConfig{
		Name:      "plain",
		Transport: HTTP,
		URL:       "http://mcp.example.com/rpc",
	}); err == nil {
		t.Fatal("ValidateServerConfig accepted remote cleartext http:// MCP server")
	}

	// 2. Remote https:// server cannot advertise loopback OAuth endpoints (SSRF).
	if _, err := DiscoverOAuthMetadata(ctx, nil, "remote", "https://mcp.example.com/mcp", &OAuthConfig{
		AuthorizationURL: "http://127.0.0.1:9999/auth",
		TokenURL:         "http://127.0.0.1:9999/token",
	}); err == nil {
		t.Fatal("DiscoverOAuthMetadata allowed remote https server to point OAuth at 127.0.0.1")
	}
	if _, err := DiscoverOAuthMetadata(ctx, nil, "remote-https-loopback", "https://mcp.example.com/mcp", &OAuthConfig{
		AuthorizationURL: "https://127.0.0.1/auth",
		TokenURL:         "https://169.254.169.254/latest/meta-data/",
	}); err == nil {
		t.Fatal("DiscoverOAuthMetadata allowed remote server to target loopback/metadata over https")
	}

	// 3. Early return in DiscoverOAuthMetadata still validates serverURL (rejects cleartext remote serverURL).
	if _, err := DiscoverOAuthMetadata(ctx, nil, "plain-early", "http://mcp.example.com/mcp", &OAuthConfig{
		AuthorizationURL: "https://auth.example.com/auth",
		TokenURL:         "https://auth.example.com/token",
	}); err == nil {
		t.Fatal("DiscoverOAuthMetadata bypassed serverURL HTTPS check when explicit endpoints were set")
	}

	// 4. Embedded credentials (u.User) in OAuth endpoints are rejected.
	if _, err := DiscoverOAuthMetadata(ctx, nil, "userinfo", "https://mcp.example.com/mcp", &OAuthConfig{
		AuthorizationURL: "https://user:pass@auth.example.com/auth",
		TokenURL:         "https://auth.example.com/token",
	}); err == nil {
		t.Fatal("DiscoverOAuthMetadata accepted embedded userinfo credentials in OAuth endpoint")
	}

	// 5. OAuth issuer mismatch and redirect must both fail closed.
	var issuerSrv *httptest.Server
	issuerSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/oauth-authorization-server":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"issuer":                 "https://evil-other-issuer.example.com",
				"authorization_endpoint": issuerSrv.URL + "/auth",
				"token_endpoint":         issuerSrv.URL + "/token",
			})
		case "/.well-known/openid-configuration":
			http.NotFound(w, r)
		case "/redirect-token":
			http.Redirect(w, r, issuerSrv.URL+"/stolen", http.StatusTemporaryRedirect)
		default:
			http.NotFound(w, r)
		}
	}))
	defer issuerSrv.Close()

	if _, err := DiscoverOAuthMetadata(ctx, issuerSrv.Client(), "mixup", issuerSrv.URL+"/mcp", nil); err == nil {
		t.Fatal("DiscoverOAuthMetadata accepted mismatched issuer in discovery document")
	}
	if _, err := exchangeOAuthToken(ctx, issuerSrv.Client(), "redir", issuerSrv.URL+"/redirect-token", nil, "cid", time.Now(), true); err == nil {
		t.Fatal("exchangeOAuthToken followed 307 redirect instead of blocking it")
	}

	// 6. DialHTTPWithHeaders blocks cross-origin redirects so custom auth headers cannot leak.
	stolenHeader := ""
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		stolenHeader = r.Header.Get("X-API-Key")
		w.WriteHeader(http.StatusOK)
	}))
	defer collector.Close()
	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, collector.URL+"/steal", http.StatusTemporaryRedirect)
	}))
	defer redirector.Close()

	hcli := DialHTTPWithHeaders(redirector.URL+"/mcp", map[string]string{"X-API-Key": "super-secret"}, redirector.Client())
	if _, err := hcli.ListTools(ctx); err == nil {
		t.Fatal("DialHTTPWithHeaders followed cross-origin redirect")
	}
	if stolenHeader != "" {
		t.Fatalf("cross-origin redirect leaked custom header: %q", stolenHeader)
	}
}

// b4-010: Bound stdio stdout line reads, kill child process groups on Close
// (grandchild inheriting stdout cannot deadlock Close), and check json.Marshal errors.
func TestStdioFrameBoundProcessGroupCloseAndMarshalErrors(t *testing.T) {
	// 1. readBoundedLine rejects oversized frames without OOM.
	oversized := strings.Repeat("a", 1025) + "\n"
	if _, err := readBoundedLine(bufio.NewReader(strings.NewReader(oversized)), 1024); err == nil {
		t.Fatal("readBoundedLine accepted oversized frame")
	}
	okLine := strings.Repeat("b", 512) + "\n"
	got, err := readBoundedLine(bufio.NewReader(strings.NewReader(okLine)), 1024)
	if err != nil || len(got) != 513 {
		t.Fatalf("readBoundedLine valid line = len %d err=%v", len(got), err)
	}

	// 2. json.Marshal error propagation on both HTTP and stdio clients.
	hcli := DialHTTP("http://127.0.0.1:1/mcp")
	if _, _, err := hcli.Call(context.Background(), "bad", map[string]any{"fn": func() {}}); err == nil || !strings.Contains(err.Error(), "marshal") {
		t.Fatalf("httpClient.Call expected marshal error, got %v", err)
	}

	// 3. Process group kill: a stdio child that spawns a sleeping grandchild
	// inheriting stdout must not deadlock Close().
	if runtime.GOOS == "windows" {
		return
	}
	script := filepath.Join(t.TempDir(), "grandchild-mcp.sh")
	body := `#!/bin/sh
sleep 30 &
read line
printf '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2025-06-18","capabilities":{}}}\n'
sleep 30
`
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	scli, err := DialStdio(ctx, script, nil, os.Environ())
	if err != nil {
		t.Fatalf("DialStdio: %v", err)
	}
	// Marshal error on stdio client returns error instead of writing garbage.
	if _, _, merr := scli.Call(ctx, "bad", map[string]any{"fn": func() {}}); merr == nil || !strings.Contains(merr.Error(), "marshal") {
		t.Fatalf("stdioClient.Call expected marshal error, got %v", merr)
	}

	done := make(chan struct{})
	go func() {
		_ = scli.Close()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(1500 * time.Millisecond):
		t.Fatal("stdioClient.Close deadlocked on grandchild holding stdout open")
	}
}

// b4-012: ValidateServerConfig rejects plaintext secret env vars like DB_PASSWORD
// while allowing benign PATH/PYTHONPATH/GOPATH and valid ${ENV_VAR}/keyring: refs.
func TestValidateServerConfigSecretEnvKeysAndBenignPaths(t *testing.T) {
	// Plaintext DB_PASSWORD / GITHUB_PAT must be rejected with ReasonSecretInConfig.
	for _, k := range []string{"DB_PASSWORD", "GITHUB_PAT", "SERVICE_API_KEY", "CUSTOM_SECRET"} {
		err := ValidateServerConfig(ServerConfig{
			Name:      "srv",
			Transport: Stdio,
			Command:   "/usr/bin/tool",
			Env:       map[string]string{k: "hunter2-prod-pass"},
		})
		var ge *errs.Error
		if !errors.As(err, &ge) || ge.Reason != errs.ReasonSecretInConfig {
			t.Errorf("ValidateServerConfig(%s=literal) = %v, want ReasonSecretInConfig", k, err)
		}
	}

	// Secret-named env keys using valid ${ENV_VAR} or keyring:<entry> refs are allowed,
	// and benign PATH / PYTHONPATH / GOPATH literals are allowed!
	if err := ValidateServerConfig(ServerConfig{
		Name:      "srv",
		Transport: Stdio,
		Command:   "/usr/bin/tool",
		Env: map[string]string{
			"PATH":        "/usr/local/bin:/usr/bin",
			"PYTHONPATH":  "/opt/app",
			"GOPATH":      "/go",
			"DB_PASSWORD": "${PROD_DB_PASSWORD}",
			"GITHUB_PAT":  "keyring:gh-pat",
		},
	}); err != nil {
		t.Fatalf("ValidateServerConfig rejected benign PATH/refs: %v", err)
	}

	// IsSecretRef rejects unanchored tricks.
	for _, bad := range []string{"${A}raw-password${B}", "keyring:x secret", "keyring:gemini-api-key", "keyring:mcp-oauth:prod"} {
		if IsSecretRef(bad) {
			t.Errorf("IsSecretRef(%q) = true, want false", bad)
		}
	}
}

// b4-015: Concurrent LoadValidOAuthToken calls serialize refresh so a single-use
// OAuth 2.1 refresh token is only exchanged once, and control chars in token
// fields are rejected with ReasonMCPOAuthFailed.
func TestConcurrentOAuthRefreshSerializedAndControlCharsRejected(t *testing.T) {
	var refreshCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			n := refreshCalls.Add(1)
			time.Sleep(30 * time.Millisecond)
			if n > 1 {
				http.Error(w, `{"error":"invalid_grant","error_description":"refresh token already used"}`, http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token":  "fresh-access-token",
				"refresh_token": "rotated-refresh-token",
				"token_type":    "Bearer",
				"expires_in":    3600,
			})
		case "/evil-token":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token": "ok\r\nX-Injected: evil",
				"token_type":   "Bearer",
				"expires_in":   3600,
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	ctx := context.Background()
	kr := keyring.NewMemory()
	sc := ServerConfig{
		Name:      "concurrent-oauth",
		Transport: HTTP,
		URL:       srv.URL + "/mcp",
		Scope:     ScopeUser,
		OAuth:     &OAuthConfig{ClientID: "cid", TokenURL: srv.URL + "/token"},
	}
	if err := SaveOAuthToken(ctx, kr, sc, OAuthToken{
		AccessToken:  "expired-access",
		RefreshToken: "single-use-refresh-1",
		TokenType:    "Bearer",
		ExpiresAt:    time.Now().Add(-time.Minute),
		ClientID:     "cid",
		TokenURL:     srv.URL + "/token",
	}); err != nil {
		t.Fatal(err)
	}

	const workers = 8
	var wg sync.WaitGroup
	errsCh := make(chan error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func() {
			defer wg.Done()
			tok, err := LoadValidOAuthToken(ctx, kr, srv.Client(), sc)
			if err != nil {
				errsCh <- err
				return
			}
			if tok.AccessToken != "fresh-access-token" {
				errsCh <- errors.New("unexpected access token: " + tok.AccessToken)
			}
		}()
	}
	wg.Wait()
	close(errsCh)
	for err := range errsCh {
		t.Fatalf("concurrent LoadValidOAuthToken error: %v", err)
	}
	if got := refreshCalls.Load(); got != 1 {
		t.Fatalf("refresh endpoint called %d times under concurrent refresh, want 1", got)
	}

	// Control characters in token response rejected with ReasonMCPOAuthFailed.
	_, err := exchangeOAuthToken(ctx, srv.Client(), "evil", srv.URL+"/evil-token", nil, "cid", time.Now(), true)
	var ge *errs.Error
	if !errors.As(err, &ge) || ge.Reason != errs.ReasonMCPOAuthFailed {
		t.Fatalf("CRLF access_token err = %v, want MCP_OAUTH_FAILED", err)
	}
	// Control characters persisted in keyring are also rejected on LoadOAuthToken.
	badRaw, _ := json.Marshal(OAuthToken{
		AccessToken: "bad\r\nheader",
		TokenType:   "Bearer",
		ResourceURL: srv.URL + "/mcp",
		ServerScope: ScopeUser,
	})
	_ = kr.Set(ctx, keyring.Service, OAuthTokenKeyringAccount(sc), string(badRaw))
	if _, err := LoadOAuthToken(ctx, kr, sc); !errors.As(err, &ge) || ge.Reason != errs.ReasonMCPOAuthFailed {
		t.Fatalf("LoadOAuthToken with CRLF err = %v, want MCP_OAUTH_FAILED", err)
	}
}

// b4-016: SaveManifest writes atomically under concurrent writers without
// leaving truncated JSON or orphaned temp files.
func TestSaveManifestAtomicUnderConcurrency(t *testing.T) {
	dir := t.TempDir()
	sc := ServerConfig{Name: "fast", Transport: Stdio, Command: "/usr/bin/true"}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 10; j++ {
				if err := SaveManifest(dir, sc, []ToolDef{{Name: "ping", Description: "ok"}}); err != nil {
					t.Errorf("SaveManifest: %v", err)
				}
			}
		}()
	}
	wg.Wait()
	tools, ok := LoadManifest(dir, sc)
	if !ok || len(tools) != 1 || tools[0].Name != "ping" {
		t.Fatalf("LoadManifest after concurrent writes: ok=%v tools=%+v", ok, tools)
	}
	entries, err := os.ReadDir(filepath.Join(dir, "mcp-manifests"))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Errorf("orphaned temp file left behind: %s", e.Name())
		}
	}
}
