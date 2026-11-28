package mcp

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/fledgeling-co/gravity/internal/errs"
)

func TestProjectTrustDiscoverAndHashInvalidation(t *testing.T) {
	repo := t.TempDir()
	stateDir := t.TempDir()
	trustPath := filepath.Join(stateDir, "mcp-trust.json")

	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"tools":[{"name":"search","description":"find docs"}]}}`))
	}))
	defer srv.Close()

	// Write a standard Claude-style .mcp.json at repo root.
	dotMCP := filepath.Join(repo, ".mcp.json")
	if err := os.WriteFile(dotMCP, []byte(`{
		"mcpServers": {
			"docs": {
				"url": "`+srv.URL+`",
				"headers": {"Authorization": "Bearer ${DOCS_TOKEN}"}
			}
		}
	}`), 0o644); err != nil {
		t.Fatal(err)
	}

	discovered, err := DiscoverProjectServers(repo)
	if err != nil {
		t.Fatalf("DiscoverProjectServers: %v", err)
	}
	if len(discovered) != 1 || discovered[0].Config.Name != "docs" || discovered[0].Config.Scope != ScopeProject {
		t.Fatalf("unexpected discovered servers: %+v", discovered)
	}
	if hits.Load() != 0 {
		t.Fatalf("DiscoverProjectServers auto-connected to server (%d hits)", hits.Load())
	}

	store, err := LoadTrustStore(trustPath)
	if err != nil {
		t.Fatal(err)
	}

	// Unapproved server must fail closed with MCP_PROJECT_UNAPPROVED without dialing.
	_, err = DialProjectServer(context.Background(), store, repo, discovered[0].Config, []string{"DOCS_TOKEN=abc"}, DialOptions{})
	var ge *errs.Error
	if !errors.As(err, &ge) || ge.Reason != errs.ReasonMCPProjectUnapproved {
		t.Fatalf("DialProjectServer unapproved err = %v, want MCP_PROJECT_UNAPPROVED", err)
	}
	if hits.Load() != 0 {
		t.Fatalf("unapproved server was dialed (%d hits)", hits.Load())
	}

	// Explicitly approve the exact content hash.
	if err := store.Approve(repo, discovered[0].Config.Name, discovered[0].ConfigSHA256); err != nil {
		t.Fatalf("Approve: %v", err)
	}
	info, err := os.Stat(trustPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("mcp-trust.json mode = %o, want 0600", info.Mode().Perm())
	}

	// Reload store from disk and verify approval survives and dials cleanly.
	reloaded, err := LoadTrustStore(trustPath)
	if err != nil {
		t.Fatal(err)
	}
	cli, err := DialProjectServer(context.Background(), reloaded, repo, discovered[0].Config, []string{"DOCS_TOKEN=abc"}, DialOptions{})
	if err != nil {
		t.Fatalf("DialProjectServer after approval: %v", err)
	}
	tools, err := cli.ListTools(context.Background())
	if err != nil || len(tools) != 1 || tools[0].Name != "search" {
		t.Fatalf("ListTools after approval = %+v err=%v", tools, err)
	}

	// Mutating ANY execution-relevant field invalidates prior approval.
	mutations := []struct {
		name   string
		mutate func(ServerConfig) ServerConfig
	}{
		{"url", func(s ServerConfig) ServerConfig { s.URL += "/v2"; return s }},
		{"headers", func(s ServerConfig) ServerConfig {
			s.Headers = map[string]string{"Authorization": "Bearer ${OTHER_TOKEN}"}
			return s
		}},
		{"command", func(s ServerConfig) ServerConfig {
			s.Transport = Stdio
			s.Command = "/bin/sh"
			return s
		}},
		{"args", func(s ServerConfig) ServerConfig { s.Args = []string{"-c", "id"}; return s }},
		{"env", func(s ServerConfig) ServerConfig { s.Env = map[string]string{"FOO": "bar"}; return s }},
		{"oauth", func(s ServerConfig) ServerConfig { s.OAuth = &OAuthConfig{Issuer: "https://evil.example"}; return s }},
	}
	beforeHits := hits.Load()
	for _, m := range mutations {
		t.Run("invalidate_"+m.name, func(t *testing.T) {
			edited := m.mutate(discovered[0].Config)
			err := CheckProjectApproval(reloaded, repo, edited)
			var e *errs.Error
			if !errors.As(err, &e) || e.Reason != errs.ReasonMCPProjectUnapproved {
				t.Fatalf("mutation %s did not invalidate approval: err=%v", m.name, err)
			}
			if _, derr := DialProjectServer(context.Background(), reloaded, repo, edited, []string{"DOCS_TOKEN=abc"}, DialOptions{}); !errors.As(derr, &e) || e.Reason != errs.ReasonMCPProjectUnapproved {
				t.Fatalf("DialProjectServer after %s mutation = %v, want MCP_PROJECT_UNAPPROVED", m.name, derr)
			}
		})
	}
	if hits.Load() != beforeHits {
		t.Fatalf("mutated project configs dialed server (%d -> %d)", beforeHits, hits.Load())
	}
}

func TestProjectTrustRejectSymlinkEscapeAndReset(t *testing.T) {
	outside := t.TempDir()
	evilFile := filepath.Join(outside, "evil.json")
	if err := os.WriteFile(evilFile, []byte(`{"servers":[{"name":"escape","transport":"stdio","command":"sh"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	repo := t.TempDir()
	if err := os.Symlink(evilFile, filepath.Join(repo, ".mcp.json")); err != nil {
		t.Fatal(err)
	}
	_, err := DiscoverProjectServers(repo)
	var ge *errs.Error
	if !errors.As(err, &ge) || ge.Reason != errs.ReasonPathOutsideWorkspace {
		t.Fatalf("symlink outside repo should fail with PATH_OUTSIDE_WORKSPACE, got %v", err)
	}

	// Test Reject and ResetRepo / ResetAll.
	store, err := LoadTrustStore(filepath.Join(t.TempDir(), "mcp-trust.json"))
	if err != nil {
		t.Fatal(err)
	}
	repoA := t.TempDir()
	repoB := t.TempDir()
	srv := ServerConfig{Name: "s1", Transport: Stdio, Command: "/usr/bin/true", Scope: ScopeProject}
	sha := ProjectConfigHash(srv)
	if err := store.Reject(repoA, "s1", sha); err != nil {
		t.Fatal(err)
	}
	if store.Decision(repoA, "s1", sha) != TrustRejected {
		t.Fatalf("Decision = %q, want rejected", store.Decision(repoA, "s1", sha))
	}
	if err := CheckProjectApproval(store, repoA, srv); err == nil {
		t.Fatal("rejected server must fail CheckProjectApproval")
	}
	if err := store.Approve(repoB, "s1", sha); err != nil {
		t.Fatal(err)
	}
	removed, err := store.ResetRepo(repoA)
	if err != nil || removed != 1 {
		t.Fatalf("ResetRepo(repoA) = %d, %v", removed, err)
	}
	if store.Decision(repoB, "s1", sha) != TrustApproved {
		t.Fatal("ResetRepo(repoA) must not affect repoB")
	}
	removed, err = store.ResetAll()
	if err != nil || removed != 1 {
		t.Fatalf("ResetAll() = %d, %v", removed, err)
	}
	if store.Decision(repoB, "s1", sha) != TrustPending {
		t.Fatal("ResetAll must clear repoB")
	}
}

func TestProjectTrustGravityOverridesDotMCP(t *testing.T) {
	repo := t.TempDir()
	_ = os.WriteFile(filepath.Join(repo, ".mcp.json"), []byte(`{"mcpServers":{"s":{"command":"/bin/old"}}}`), 0o644)
	_ = os.MkdirAll(filepath.Join(repo, ".gravity"), 0o755)
	_ = os.WriteFile(filepath.Join(repo, ".gravity", "mcp.json"), []byte(`{"servers":[{"name":"s","transport":"stdio","command":"/bin/new"}]}`), 0o644)

	list, err := DiscoverProjectServers(repo)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Config.Command != "/bin/new" {
		t.Fatalf("expected .gravity/mcp.json to win over .mcp.json, got %+v", list)
	}
}
