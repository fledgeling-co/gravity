package mcp

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fledgeling-co/gravity/internal/errs"
	"github.com/fledgeling-co/gravity/internal/keyring"
)

// EXT-1 & MCP-1: MCP servers round-trip through the config with Disabled,
// secret-safe Headers, OAuth metadata, and Scope; validation catches missing
// transport fields and invalid scopes.
func TestConfigRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mcp.json")
	c := &Config{}
	if err := c.AddServer(ServerConfig{
		Name:      "router",
		Transport: HTTP,
		URL:       "http://127.0.0.1:8879/mcp",
		Scope:     ScopeUser,
		Headers: map[string]string{
			"Authorization": "Bearer ${ROUTER_TOKEN}",
			"X-Key":         "keyring:mcp-router-key",
		},
		OAuth: &OAuthConfig{
			Issuer:   "https://auth.example.com",
			ClientID: "gravity-client",
			Scopes:   []string{"mcp:tools"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if err := c.AddServer(ServerConfig{
		Name:      "local",
		Transport: Stdio,
		Command:   "/usr/bin/some-mcp",
		Disabled:  true,
		Scope:     ScopeUser,
	}); err != nil {
		t.Fatal(err)
	}
	if err := c.AddServer(ServerConfig{Name: "bad", Transport: Stdio}); err == nil {
		t.Error("a stdio server with no command should be rejected")
	}
	if err := c.AddServer(ServerConfig{Name: "badscope", Transport: Stdio, Command: "x", Scope: "global"}); err == nil {
		t.Error("invalid scope should be rejected")
	}
	if err := c.Save(path); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("mcp.json mode = %o, want 0600", info.Mode().Perm())
	}
	c2, err := LoadConfig(path)
	if err != nil || len(c2.Servers) != 2 {
		t.Fatalf("reloaded %d servers err=%v", len(c2.Servers), err)
	}
	router, ok := c2.GetServer("router")
	if !ok || router.Headers["Authorization"] != "Bearer ${ROUTER_TOKEN}" || router.OAuth == nil || router.OAuth.ClientID != "gravity-client" {
		t.Fatalf("router round-trip mismatch: %+v", router)
	}
	local, ok := c2.GetServer("local")
	if !ok || !local.Disabled {
		t.Fatalf("local disabled flag lost: %+v", local)
	}
	if len(c2.EnabledServers()) != 1 || c2.EnabledServers()[0].Name != "router" {
		t.Fatalf("EnabledServers = %+v, want [router]", c2.EnabledServers())
	}
	if !c2.SetDisabled("local", false) || len(c2.EnabledServers()) != 2 {
		t.Fatalf("SetDisabled failed: %+v", c2.Servers)
	}
	if !c2.RemoveServer("local") || c2.RemoveServer("nope") {
		t.Error("remove semantics wrong")
	}
}

func TestLoadConfigMissing(t *testing.T) {
	c, err := LoadConfig(filepath.Join(t.TempDir(), "none.json"))
	if err != nil || len(c.Servers) != 0 {
		t.Errorf("missing config should be empty, got %d err=%v", len(c.Servers), err)
	}
}

// MCP-1 / SEC-1 / CFG-5: literal secrets and non-reference values in Headers,
// Env, URL, and Args must be refused with ReasonSecretInConfig without echoing
// the secret value.
func TestValidateHeadersRejectsLiteralSecrets(t *testing.T) {
	literalSecret := "ghp_1234567890abcdefghij1234567890"
	badCases := []struct {
		name string
		srv  ServerConfig
	}{
		{
			name: "literal bearer token",
			srv: ServerConfig{
				Name: "api", Transport: HTTP, URL: "https://mcp.example.com",
				Headers: map[string]string{"Authorization": "Bearer " + literalSecret},
			},
		},
		{
			name: "literal non-pattern header",
			srv: ServerConfig{
				Name: "api", Transport: HTTP, URL: "https://mcp.example.com",
				Headers: map[string]string{"X-Api-Key": "my-raw-literal-key"},
			},
		},
		{
			name: "bearer with literal suffix",
			srv: ServerConfig{
				Name: "api", Transport: HTTP, URL: "https://mcp.example.com",
				Headers: map[string]string{"Authorization": "Bearer hardcoded123"},
			},
		},
		{
			name: "url userinfo credentials",
			srv: ServerConfig{
				Name: "api", Transport: HTTP, URL: "https://user:supersecret@mcp.example.com/mcp",
			},
		},
		{
			name: "secret in env",
			srv: ServerConfig{
				Name: "cli", Transport: Stdio, Command: "/usr/bin/tool",
				Env: map[string]string{"TOKEN": literalSecret},
			},
		},
		{
			name: "secret in args",
			srv: ServerConfig{
				Name: "cli", Transport: Stdio, Command: "/usr/bin/tool",
				Args: []string{"--token", literalSecret},
			},
		},
	}

	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			c := &Config{}
			err := c.AddServer(tc.srv)
			if err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
			var ge *errs.Error
			if !errors.As(err, &ge) || ge.Reason != errs.ReasonSecretInConfig {
				t.Fatalf("err = %v, want ReasonSecretInConfig", err)
			}
			if strings.Contains(err.Error(), literalSecret) || strings.Contains(err.Error(), "supersecret") || strings.Contains(err.Error(), "my-raw-literal-key") {
				t.Fatalf("error message echoed rejected secret: %q", err.Error())
			}
		})
	}
}

func TestResolveHeadersEnvAndKeyring(t *testing.T) {
	kr := keyring.NewMemory()
	if err := kr.Set(context.Background(), KeyringSecretService, "mcp-linear", "lin_secret_value"); err != nil {
		t.Fatal(err)
	}
	headers := map[string]string{
		"Authorization": "Bearer ${API_TOKEN}",
		"X-Linear":      "keyring:mcp-linear",
		"X-Basic":       "Basic keyring:mcp-linear",
	}
	got, err := ResolveHeaders(context.Background(), headers, []string{"API_TOKEN=tok_from_env"}, kr)
	if err != nil {
		t.Fatalf("ResolveHeaders: %v", err)
	}
	if got["Authorization"] != "Bearer tok_from_env" {
		t.Errorf("Authorization = %q, want Bearer tok_from_env", got["Authorization"])
	}
	if got["X-Linear"] != "lin_secret_value" {
		t.Errorf("X-Linear = %q, want lin_secret_value", got["X-Linear"])
	}
	if got["X-Basic"] != "Basic lin_secret_value" {
		t.Errorf("X-Basic = %q, want Basic lin_secret_value", got["X-Basic"])
	}
	// Original map must stay untouched (references only, never secrets).
	if headers["Authorization"] != "Bearer ${API_TOKEN}" || headers["X-Linear"] != "keyring:mcp-linear" {
		t.Fatalf("ResolveHeaders mutated input map: %+v", headers)
	}

	// Missing env var fails closed.
	if _, err := ResolveHeaders(context.Background(), map[string]string{"X-A": "${MISSING_VAR}"}, []string{}, kr); err == nil {
		t.Error("expected missing env var to fail")
	}
	// Missing keyring entry fails closed.
	if _, err := ResolveHeaders(context.Background(), map[string]string{"X-A": "keyring:no-such"}, nil, kr); err == nil {
		t.Error("expected missing keyring entry to fail")
	}
	// CRLF in resolved value is rejected (header injection defense).
	if _, err := ResolveHeaders(context.Background(), map[string]string{"X-A": "${BAD}"}, []string{"BAD=ok\r\nEvil: 1"}, kr); err == nil {
		t.Error("expected CRLF in resolved header value to fail")
	}
}

func TestDialServerSkipsDisabled(t *testing.T) {
	sc := ServerConfig{
		Name:      "off",
		Transport: HTTP,
		URL:       "http://127.0.0.1:1/unreachable",
		Disabled:  true,
	}
	_, err := DialServer(context.Background(), sc, nil)
	if !errors.Is(err, ErrServerDisabled) {
		t.Fatalf("DialServer on disabled HTTP server = %v, want ErrServerDisabled", err)
	}

	stdio := ServerConfig{
		Name:      "off-stdio",
		Transport: Stdio,
		Command:   "/nonexistent/binary",
		Disabled:  true,
	}
	_, err = DialServerSandboxed(context.Background(), stdio, nil, SandboxOptions{})
	if !errors.Is(err, ErrServerDisabled) {
		t.Fatalf("DialServerSandboxed on disabled stdio server = %v, want ErrServerDisabled", err)
	}

	// LoadManifest must also treat disabled servers as unavailable.
	dir := t.TempDir()
	enabled := stdio
	enabled.Disabled = false
	if err := SaveManifest(dir, enabled, []ToolDef{{Name: "ping"}}); err != nil {
		t.Fatal(err)
	}
	if _, ok := LoadManifest(dir, stdio); ok {
		t.Error("LoadManifest should return false for a disabled server")
	}
}
