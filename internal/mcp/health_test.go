package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fledgeling-co/gravity/internal/errs"
	"github.com/fledgeling-co/gravity/internal/keyring"
	"github.com/fledgeling-co/gravity/internal/sandbox"
)

func TestProbeServerLiveTimeoutDisabledPendingAndAuth(t *testing.T) {
	// Live healthy HTTP MCP server.
	okSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
					{"name": "list_issues", "description": "List repository issues", "inputSchema": map[string]any{"type": "object"}},
					{"name": "create_issue", "description": "Create an issue", "inputSchema": map[string]any{"type": "object"}},
				},
			},
		})
	}))
	defer okSrv.Close()

	// Slow HTTP server exceeding probe timeout.
	slowSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(2 * time.Second):
		case <-r.Context().Done():
		}
	}))
	defer slowSrv.Close()

	// Unauthorized 401 server.
	unauthSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "token expired", http.StatusUnauthorized)
	}))
	defer unauthSrv.Close()

	// Never-dialed server for disabled + unapproved project checks.
	var forbiddenHits atomic.Int32
	forbiddenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		forbiddenHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer forbiddenSrv.Close()

	repo := t.TempDir()
	trust, err := LoadTrustStore(filepath.Join(t.TempDir(), "mcp-trust.json"))
	if err != nil {
		t.Fatal(err)
	}
	opts := ProbeOptions{
		Timeout:    150 * time.Millisecond,
		TrustStore: trust,
		RepoRoot:   repo,
		Dial:       DialOptions{Keyring: keyring.NewMemory()},
	}

	// 1. Healthy server probe.
	rOK := ProbeServer(context.Background(), ServerConfig{
		Name: "ok", Transport: HTTP, URL: okSrv.URL, Scope: ScopeUser,
	}, opts)
	if rOK.State != StateConnected || rOK.ToolCount != 2 || rOK.SchemaTokens <= 0 || rOK.Latency <= 0 {
		t.Fatalf("healthy probe = %+v", rOK)
	}

	// 2. Bounded timeout probe.
	start := time.Now()
	rSlow := ProbeServer(context.Background(), ServerConfig{
		Name: "slow", Transport: HTTP, URL: slowSrv.URL, Scope: ScopeUser,
	}, opts)
	elapsed := time.Since(start)
	var ge *errs.Error
	if rSlow.State != StateError || !errors.As(rSlow.Err, &ge) || ge.Reason != errs.ReasonMCPUnreachable {
		t.Fatalf("slow probe = %+v, want StateError + MCP_UNREACHABLE", rSlow)
	}
	if elapsed > time.Second {
		t.Fatalf("bounded probe took %v, want <1s", elapsed)
	}

	// 3. HTTP 401 sets NeedsAuth and ReasonMCPOAuthFailed.
	rAuth := ProbeServer(context.Background(), ServerConfig{
		Name: "unauth", Transport: HTTP, URL: unauthSrv.URL, Scope: ScopeUser,
	}, opts)
	if rAuth.State != StateError || !rAuth.NeedsAuth || !errors.As(rAuth.Err, &ge) || ge.Reason != errs.ReasonMCPOAuthFailed {
		t.Fatalf("unauth probe = %+v, want StateError + NeedsAuth + MCP_OAUTH_FAILED", rAuth)
	}

	// 4. Disabled server never dialed.
	rDisabled := ProbeServer(context.Background(), ServerConfig{
		Name: "off", Transport: HTTP, URL: forbiddenSrv.URL, Disabled: true, Scope: ScopeUser,
	}, opts)
	if rDisabled.State != StateDisabled {
		t.Fatalf("disabled probe = %+v, want StateDisabled", rDisabled)
	}

	// 5. Unapproved project server never dialed.
	rPending := ProbeServer(context.Background(), ServerConfig{
		Name: "proj", Transport: HTTP, URL: forbiddenSrv.URL, Scope: ScopeProject,
	}, opts)
	if rPending.State != StatePending || !rPending.PendingApproval || !errors.As(rPending.Err, &ge) || ge.Reason != errs.ReasonMCPProjectUnapproved {
		t.Fatalf("pending probe = %+v, want StatePending + MCP_PROJECT_UNAPPROVED", rPending)
	}
	if forbiddenHits.Load() != 0 {
		t.Fatalf("disabled or pending server was dialed (%d hits)", forbiddenHits.Load())
	}

	// 6. Doctor aggregates findings.
	findings := Doctor(context.Background(), []ServerConfig{
		{Name: "ok", Transport: HTTP, URL: okSrv.URL, Scope: ScopeUser},
		{Name: "off", Transport: HTTP, URL: forbiddenSrv.URL, Disabled: true, Scope: ScopeUser},
		{Name: "proj", Transport: HTTP, URL: forbiddenSrv.URL, Scope: ScopeProject},
		{Name: "unauth", Transport: HTTP, URL: unauthSrv.URL, Scope: ScopeUser},
	}, opts)
	if len(findings) != 4 {
		t.Fatalf("Doctor returned %d findings, want 4", len(findings))
	}
	if findings[0].Status != "ok" || findings[1].Status != "ok" || findings[2].Status != "warn" || findings[3].Status != "fail" {
		t.Fatalf("Doctor statuses = %+v", findings)
	}
}

func TestProbeServerStdioCachesManifest(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "fakemcp")
	if out, err := exec.Command("go", "build", "-o", bin, "./testdata/fakemcp").CombinedOutput(); err != nil {
		t.Fatalf("build fakemcp: %v\n%s", err, out)
	}
	manDir := t.TempDir()
	sc := ServerConfig{Name: "fake", Transport: Stdio, Command: bin, Scope: ScopeUser}
	opts := ProbeOptions{Timeout: 5 * time.Second, ManifestDir: manDir}

	r := ProbeServer(context.Background(), sc, opts)
	if r.State != StateConnected || r.ToolCount != 1 || r.Tools[0].Name != "echo" || r.SchemaTokens <= 0 {
		t.Fatalf("stdio probe = %+v", r)
	}

	// InspectServer reads cached manifest without spawning.
	insp := InspectServer(sc, opts)
	if insp.State != StateIdle || insp.ToolCount != 1 || insp.SchemaTokens != r.SchemaTokens {
		t.Fatalf("InspectServer after probe = %+v", insp)
	}
}

// SBX-6: StatePartial (in-process Landlock) and unavailable sandbox must fail
// closed with SANDBOX_UNAVAILABLE in both DialServerSandboxed and ProbeServer
// (never spawning unwrapped and never misclassifying as MCP_UNREACHABLE).
func TestProbeServerSandboxPartialAndUnavailableFailClosed(t *testing.T) {
	sc := ServerConfig{Name: "stdio-sbx", Transport: Stdio, Command: "/bin/echo", Scope: ScopeUser}
	ws := t.TempDir()
	home := t.TempDir()

	for _, tc := range []struct {
		name    string
		outcome sandbox.Outcome
	}{
		{"unavailable", sandbox.Outcome{State: sandbox.StateNone, CommandsAllowed: false}},
		{"state_partial_landlock", sandbox.Outcome{State: sandbox.StatePartial, CommandsAllowed: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sbx := SandboxOptions{
				Enforce:   true,
				Outcome:   tc.outcome,
				Workspace: ws,
				Home:      home,
			}
			_, err := DialServerSandboxed(context.Background(), sc, nil, sbx)
			var ge *errs.Error
			if !errors.As(err, &ge) || ge.Reason != errs.ReasonSandboxUnavailable {
				t.Fatalf("DialServerSandboxed(%s) err = %v, want SANDBOX_UNAVAILABLE", tc.name, err)
			}

			res := ProbeServer(context.Background(), sc, ProbeOptions{
				Timeout: 2 * time.Second,
				Dial:    DialOptions{Sandbox: sbx},
			})
			if res.State != StateError || !errors.As(res.Err, &ge) || ge.Reason != errs.ReasonSandboxUnavailable {
				t.Fatalf("ProbeServer(%s) = %+v, want StateError + SANDBOX_UNAVAILABLE", tc.name, res)
			}
		})
	}
}
