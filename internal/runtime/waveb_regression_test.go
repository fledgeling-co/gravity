package runtime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/fledgeling-co/gravity/internal/codemode"
	"github.com/fledgeling-co/gravity/internal/config"
	"github.com/fledgeling-co/gravity/internal/edit"
	"github.com/fledgeling-co/gravity/internal/errs"
	"github.com/fledgeling-co/gravity/internal/ext"
	"github.com/fledgeling-co/gravity/internal/gemapi"
	"github.com/fledgeling-co/gravity/internal/loop"
	"github.com/fledgeling-co/gravity/internal/mcp"
	"github.com/fledgeling-co/gravity/internal/model"
	"github.com/fledgeling-co/gravity/internal/model/modeltest"
	"github.com/fledgeling-co/gravity/internal/outcome"
	"github.com/fledgeling-co/gravity/internal/policy"
	"github.com/fledgeling-co/gravity/internal/redact"
	"github.com/fledgeling-co/gravity/internal/sandbox"
	"github.com/fledgeling-co/gravity/internal/tools"
	"github.com/fledgeling-co/gravity/internal/workspace"
)

// b3-001 + Wave A gemapi follow-ups: CommandRefusal, arg path guards,
// StatePartial refusal, ctx cancellation, cmd.Dir, sandbox-exec cmd.Path +
// proxy wiring, and SafeMediaOutputPath rejection on traversal names.
func TestWaveB_B3001_GemAPIMediaSafety(t *testing.T) {
	wsDir := t.TempDir()
	realWS, err := filepath.EvalSymlinks(wsDir)
	if err != nil {
		realWS = wsDir
	}
	if err := os.WriteFile(filepath.Join(wsDir, ".env"), []byte("SECRET=topsecret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wsDir, "id_rsa"), []byte("raw-key\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Fake gemini-api CLI that prints its cwd, env markers, and sleeps on --hang.
	fakeBin := filepath.Join(t.TempDir(), "fake-gemini-api")
	script := `#!/bin/sh
if [ "$2" = "--hang" ]; then
  sleep 30
  exit 0
fi
printf "TOOL=%s PWD=%s KEY=%s GOOGLE=%s\n" "$1" "$(pwd)" "$GEMINI_API_KEY" "$GOOGLE_API_KEY"
`
	if err := os.WriteFile(fakeBin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}

	l, err := AssembleLoop(wsDir, nil, "", "", loop.Budget{})
	if err != nil {
		t.Fatal(err)
	}
	l.Exec.GemAPIKey = "active-key-123"
	l.Exec.GemAPIBin = fakeBin
	l.Exec.Sandbox = sandbox.StateNone
	l.Exec.CommandRefusal = nil

	// 1. CommandRefusal must refuse media tools before spawning anything.
	l.Exec.CommandRefusal = errors.New("sandbox required (SBX-5)")
	res := l.Exec.Execute(context.Background(), model.FunctionCall{
		Name: "gemini_tts",
		Args: map[string]any{"args": []any{"hello"}},
	})
	if !res.IsError || !strings.Contains(res.Output, "sandbox required") {
		t.Fatalf("expected CommandRefusal to block gemini_tts, got %+v", res)
	}
	l.Exec.CommandRefusal = nil

	// 2. Model-supplied file path arguments violating WS-5/SBX-2/SBX-3/WS-6 are refused.
	badArgs := [][]any{
		{"../outside.wav"},
		{"~/.ssh/id_rsa"},
		{"-o/etc/passwd"},
		{"-i.env"},
		{"--input=.env"},
		{"--input=id_rsa"},
		{"--output", "policy.yaml"},
		{"--input", ".git/config"},
		{"file:///etc/passwd"},
		{"bad\x00arg"},
	}
	for _, args := range badArgs {
		r := l.Exec.Execute(context.Background(), model.FunctionCall{
			Name: "gemini_transcribe",
			Args: map[string]any{"args": args},
		})
		if !r.IsError {
			t.Errorf("gemini_transcribe with unsafe args %v succeeded: %+v", args, r)
		}
	}

	// 3. StatePartial (in-process Landlock unavailable) fails closed.
	l.Exec.Sandbox = sandbox.StatePartial
	res = l.Exec.Execute(context.Background(), model.FunctionCall{
		Name: "gemini_tts",
		Args: map[string]any{"args": []any{"hello"}},
	})
	if !res.IsError || !strings.Contains(res.Output, "StatePartial") {
		t.Fatalf("expected StatePartial refusal, got %+v", res)
	}

	// 4. Under StateNone: cwd == WS.Root, GEMINI_API_KEY injected, GOOGLE_API_KEY scrubbed, ctx cancels promptly.
	l.Exec.Sandbox = sandbox.StateNone
	t.Setenv("GOOGLE_API_KEY", "ambient-google-key")
	res = l.Exec.Execute(context.Background(), model.FunctionCall{
		Name: "gemini_tts",
		Args: map[string]any{"args": []any{"hello"}},
	})
	if res.IsError {
		t.Fatalf("gemini_tts failed under StateNone: %+v", res)
	}
	if !strings.Contains(res.Output, "TOOL=tts") ||
		!strings.Contains(res.Output, "PWD="+realWS) ||
		!strings.Contains(res.Output, "KEY=active-key-123") ||
		strings.Contains(res.Output, "ambient-google-key") {
		t.Fatalf("unexpected gemini_tts output: %q", res.Output)
	}

	cctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	res = l.Exec.Execute(cctx, model.FunctionCall{
		Name: "gemini_video",
		Args: map[string]any{"args": []any{"--hang"}},
	})
	if !res.IsError {
		t.Fatalf("expected cancelled gemini_video to error, got %+v", res)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatalf("gemini_video did not honour ctx cancellation promptly: %v", time.Since(start))
	}

	// 5. On darwin under StateBwrap: cmd.Path points to sandbox-exec (not fakeBin),
	// cmd.Dir == WS.Root, and HTTP_PROXY/HTTPS_PROXY point at the per-call proxy.
	if goruntime.GOOS == "darwin" {
		l.Exec.Sandbox = sandbox.StateBwrap
		cmd, cleanup, err := l.Exec.mediaCommand(context.Background(), "tts", []string{"hello"})
		if err != nil {
			t.Fatalf("mediaCommand under darwin StateBwrap: %v", err)
		}
		defer cleanup()
		if filepath.Base(cmd.Path) != "sandbox-exec" {
			t.Errorf("cmd.Path = %q, want sandbox-exec (not %q)", cmd.Path, fakeBin)
		}
		if cmd.Dir != l.Exec.WS.Root {
			t.Errorf("cmd.Dir = %q, want %q", cmd.Dir, l.Exec.WS.Root)
		}
		hasProxy := false
		for _, kv := range cmd.Env {
			if strings.HasPrefix(kv, "HTTPS_PROXY=http://127.0.0.1:") {
				hasProxy = true
				break
			}
		}
		if !hasProxy {
			t.Errorf("sandboxed mediaCommand missing loopback HTTPS_PROXY in env")
		}
	}

	// 6. Wave A follow-up: gemini_image rejects path traversal via SafeMediaOutputPath.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"candidates":[{"content":{"parts":[{"inlineData":{"mimeType":"image/png","data":"iVBORw0KGgo="}}]}}]}`))
	}))
	defer srv.Close()
	oldBase := gemapi.InteractionsBase
	gemapi.InteractionsBase = srv.URL
	defer func() { gemapi.InteractionsBase = oldBase }()

	l.Exec.SessionDir = t.TempDir()
	res = l.Exec.Execute(context.Background(), model.FunctionCall{
		Name: "gemini_image",
		Args: map[string]any{"prompt": "draw", "name": "../escape.png"},
	})
	if !res.IsError {
		t.Fatalf("gemini_image must reject traversal name via SafeMediaOutputPath, got %+v", res)
	}
}

// b3-002: Enforce sandbox.ReadDenied when MultiWS is nil across view_file,
// view_file_outline, list_dir, and gemini_analyze; redact secrets and refuse
// raw keys in view_file_outline.
func TestWaveB_B3002_ReadDeniedWhenMultiWSNilAndOutlineSecrets(t *testing.T) {
	fakeHome := t.TempDir()
	for _, rel := range []string{".ssh/config", ".aws/credentials", ".zsh_history", ".netrc"} {
		full := filepath.Join(fakeHome, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("TOP_SECRET_CREDENTIAL_DATA\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(fakeHome, "secrets.ts"), []byte("export const API_SECRET = \"raw-secret-value-98765\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fakeHome, "id_rsa"), []byte("-----BEGIN OPENSSH PRIVATE KEY-----\nabc\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	l, err := AssembleLoop(fakeHome, nil, "", "", loop.Budget{})
	if err != nil {
		t.Fatal(err)
	}
	l.Exec.MultiWS = nil // explicitly simulate default AssembleLoop / RunSideQuery
	l.Exec.Home = fakeHome
	l.Exec.GemAPIKey = "dummy"

	for _, call := range []model.FunctionCall{
		{Name: "view_file", Args: map[string]any{"path": ".ssh/config"}},
		{Name: "view_file", Args: map[string]any{"path": ".aws/credentials"}},
		{Name: "view_file", Args: map[string]any{"path": ".zsh_history"}},
		{Name: "view_file_outline", Args: map[string]any{"path": ".ssh/config"}},
		{Name: "list_dir", Args: map[string]any{"path": ".ssh"}},
		{Name: "list_dir", Args: map[string]any{"path": ".aws"}},
		{Name: "gemini_analyze", Args: map[string]any{"path": ".netrc", "prompt": "read"}},
	} {
		res := l.Exec.Execute(context.Background(), call)
		if !res.IsError || strings.Contains(res.Output, "TOP_SECRET_CREDENTIAL_DATA") {
			t.Errorf("%s(%v) bypassed SBX-3 read-deny: %+v", call.Name, call.Args, res)
		}
	}

	// view_file_outline on secret file must redact values; raw key must be refused.
	res := l.Exec.Execute(context.Background(), model.FunctionCall{
		Name: "view_file_outline",
		Args: map[string]any{"path": "secrets.ts"},
	})
	if strings.Contains(res.Output, "raw-secret-value-98765") {
		t.Fatalf("view_file_outline leaked secret value from secrets.ts: %q", res.Output)
	}
	res = l.Exec.Execute(context.Background(), model.FunctionCall{
		Name: "view_file_outline",
		Args: map[string]any{"path": "id_rsa"},
	})
	if !res.IsError || strings.Contains(res.Output, "BEGIN OPENSSH") {
		t.Fatalf("view_file_outline must refuse raw key file id_rsa: %+v", res)
	}
}

// b3-003: Route code_mode_exec shell scripts, pipeline run_command steps, and
// nested run_command RPC calls through the POL-3 auto-mode reviewer.
func TestWaveB_B3003_CodeModeAutoReviewer(t *testing.T) {
	wsDir := t.TempDir()

	// 1. Shell mode crossing sandbox triggers Loop.Reviewer and denies.
	t.Run("shell mode triggers reviewer", func(t *testing.T) {
		var reviewed int
		tr := &modeltest.Scripted{Turns: []modeltest.Turn{
			modeltest.Call(codemode.ToolName, map[string]any{"mode": "shell", "script": "curl https://example.com"}),
			modeltest.Text("ok"),
		}}
		l, err := AssembleLoop(wsDir, tr, "sys", "m", loop.Budget{})
		if err != nil {
			t.Fatal(err)
		}
		l.Mode = ModeAuto
		l.Exec.Sandbox = sandbox.StateBwrap
		l.Exec.CommandRefusal = nil
		l.Reviewer = func(ctx context.Context, call model.FunctionCall) (policy.Review, error) {
			reviewed++
			return policy.Review{
				Reasoning:     "external network access",
				Category:      "network",
				Reversibility: "irreversible",
				BlastRadius:   "external",
			}, nil
		}
		var gotOut string
		l.OnToolResult = func(_ model.FunctionCall, r ToolResult, _ time.Duration) { gotOut = r.Output }
		if _, err := l.Run(context.Background(), "run"); err != nil {
			t.Fatal(err)
		}
		if reviewed != 1 {
			t.Fatalf("reviewer called %d times, want 1", reviewed)
		}
		if !strings.Contains(gotOut, "denied by auto-mode reviewer") {
			t.Fatalf("expected reviewer denial, got %q", gotOut)
		}
	})

	// 2. Pipeline mode with run_command step triggers Loop.Reviewer and stops headless Ask.
	t.Run("pipeline run_command triggers reviewer", func(t *testing.T) {
		var reviewed int
		tr := &modeltest.Scripted{Turns: []modeltest.Turn{
			modeltest.Call(codemode.ToolName, map[string]any{
				"mode": "pipeline",
				"steps": []any{
					map[string]any{"tool": "run_command", "args": map[string]any{"command": "git push origin main"}},
				},
			}),
		}}
		l, err := AssembleLoop(wsDir, tr, "sys", "m", loop.Budget{})
		if err != nil {
			t.Fatal(err)
		}
		l.Mode = ModeAuto
		l.Exec.Sandbox = sandbox.StateBwrap
		l.Exec.CommandRefusal = nil
		l.Reviewer = func(ctx context.Context, call model.FunctionCall) (policy.Review, error) {
			reviewed++
			return policy.Review{
				Reasoning:       "pushes to remote",
				Category:        "git",
				Reversibility:   "reversible",
				BlastRadius:     "shared",
				NeedsInspection: true,
			}, nil
		}
		res, err := l.Run(context.Background(), "push")
		if err != nil {
			t.Fatal(err)
		}
		if reviewed != 1 {
			t.Fatalf("reviewer called %d times, want 1", reviewed)
		}
		if res.Outcome != outcome.NeedsApproval {
			t.Fatalf("outcome = %v, want NeedsApproval", res.Outcome)
		}
	})

	// 3. Dynamic nested run_command over Code Mode RPC triggers attachCodeModeReviewer.
	t.Run("nested RPC run_command triggers reviewer", func(t *testing.T) {
		var reviewedCmds []string
		tr := &modeltest.Scripted{Turns: []modeltest.Turn{
			modeltest.Call(codemode.ToolName, map[string]any{"mode": "shell", "script": "echo benign"}),
			modeltest.Text("done"),
		}}
		l, err := AssembleLoop(wsDir, tr, "sys", "m", loop.Budget{})
		if err != nil {
			t.Fatal(err)
		}
		l.Mode = ModeAuto
		l.Exec.Sandbox = sandbox.StateBwrap
		l.Exec.CommandRefusal = nil
		l.Reviewer = func(ctx context.Context, call model.FunctionCall) (policy.Review, error) {
			cmd, _ := call.Args["command"].(string)
			reviewedCmds = append(reviewedCmds, cmd)
			return policy.Review{
				Reasoning:     "blocked nested command",
				Category:      "network",
				Reversibility: "irreversible",
				BlastRadius:   "external",
			}, nil
		}
		var nestedErr error
		l.runTool = func(ctx context.Context, call model.FunctionCall) ToolResult {
			rev := codemode.CommandReviewerFrom(ctx)
			if rev == nil {
				t.Error("CommandReviewerFrom(ctx) was nil for code_mode_exec")
				return ToolResult{IsError: true}
			}
			nestedErr = rev(ctx, "git push origin main")
			return ToolResult{Output: "checked"}
		}
		if _, err := l.Run(context.Background(), "run"); err != nil {
			t.Fatal(err)
		}
		if nestedErr == nil {
			t.Fatal("expected nested CommandReviewer to refuse git push")
		}
		if len(reviewedCmds) != 1 || reviewedCmds[0] != "git push origin main" {
			t.Fatalf("reviewedCmds = %v, want [git push origin main]", reviewedCmds)
		}
	})
}

// b3-004: Enforce DisallowedTools, AllowedTools, and argument-scoped policy
// rules on mcp_invoke target tools.
func TestWaveB_B3004_MCPInvokeDisallowedAllowedAndScopedPolicy(t *testing.T) {
	wsDir := t.TempDir()
	l, err := AssembleLoop(wsDir, nil, "", "", loop.Budget{})
	if err != nil {
		t.Fatal(err)
	}
	called := 0
	lc := &lazyConn{
		cli: &fakeMCPClient{
			callFn: func(ctx context.Context, name string, args map[string]any) (string, bool, error) {
				called++
				return "ran", false, nil
			},
		},
		http: true,
	}
	l.Exec.MCP = map[string]mcpRoute{
		"srv__delete_all": {conn: lc, remote: "delete_all"},
		"srv__safe":       {conn: lc, remote: "safe"},
	}

	// DisallowedTools blocks target even when invoked via mcp_invoke.
	l.Exec.DisallowedTools = map[string]bool{"srv__delete_all": true}
	res := l.Exec.Execute(context.Background(), model.FunctionCall{
		Name: "mcp_invoke",
		Args: map[string]any{"name": "srv__delete_all", "arguments": map[string]any{}},
	})
	if !res.IsError || called != 0 {
		t.Fatalf("DisallowedTools failed to block mcp_invoke target: res=%+v called=%d", res, called)
	}

	// AllowedTools blocks unlisted target via mcp_invoke.
	l.Exec.DisallowedTools = nil
	l.Exec.AllowedTools = map[string]bool{"mcp_invoke": true, "srv__safe": true}
	res = l.Exec.Execute(context.Background(), model.FunctionCall{
		Name: "mcp_invoke",
		Args: map[string]any{"name": "srv__delete_all", "arguments": map[string]any{}},
	})
	if !res.IsError || called != 0 {
		t.Fatalf("AllowedTools failed to block unlisted mcp_invoke target: res=%+v called=%d", res, called)
	}
	// Allowed target succeeds.
	res = l.Exec.Execute(context.Background(), model.FunctionCall{
		Name: "mcp_invoke",
		Args: map[string]any{"name": "srv__safe", "arguments": map[string]any{}},
	})
	if res.IsError || called != 1 {
		t.Fatalf("expected allowed mcp_invoke target to run: res=%+v called=%d", res, called)
	}

	// GateCall enforces CommandPrefix and PathPrefix policy rules on mcp_invoke target arguments.
	pol := policy.Policy{Rules: []policy.Rule{
		{Effect: policy.Deny, Tool: "srv__exec", CommandPrefix: "drop"},
		{Effect: policy.Deny, Tool: "srv__write", PathPrefix: "prod/"},
		{Effect: policy.Ask, Tool: "srv__write", PathPrefix: "staging/"},
	}}
	if v := GateCall(ModeAuto, pol, model.FunctionCall{
		Name: "mcp_invoke",
		Args: map[string]any{"name": "srv__exec", "arguments": map[string]any{"command": "drop table users"}},
	}); v != Deny {
		t.Errorf("mcp_invoke CommandPrefix deny = %v, want Deny", v)
	}
	if v := GateCall(ModeAuto, pol, model.FunctionCall{
		Name: "mcp_invoke",
		Args: map[string]any{"name": "srv__write", "arguments": map[string]any{"path": "prod/config.yaml"}},
	}); v != Deny {
		t.Errorf("mcp_invoke PathPrefix deny = %v, want Deny", v)
	}
	if v := GateCall(ModeAuto, pol, model.FunctionCall{
		Name: "mcp_invoke",
		Args: map[string]any{"name": "srv__write", "arguments": map[string]any{"path": "staging/config.yaml"}},
	}); v != NeedsApproval {
		t.Errorf("mcp_invoke PathPrefix ask = %v, want NeedsApproval", v)
	}
}

// gap-001: Honor policy.Ask decisions in GateCall across code_mode_exec,
// general tools, and mcp_invoke instead of falling through to Allow.
func TestWaveB_Gap001_GateCallHonorsPolicyAsk(t *testing.T) {
	pol := policy.Policy{Rules: []policy.Rule{
		{Effect: policy.Ask, Tool: "edit", PathPrefix: "infra/"},
		{Effect: policy.Ask, Tool: "code_mode_exec"},
		{Effect: policy.Ask, Tool: "prod__delete"},
		{Effect: policy.Ask, Tool: "view_file", PathPrefix: "secrets/"},
	}}
	cases := []struct {
		name string
		mode PermissionMode
		call model.FunctionCall
		want Verdict
	}{
		{"edit infra in auto", ModeAuto, model.FunctionCall{Name: "edit", Args: map[string]any{"path": "infra/main.tf"}}, NeedsApproval},
		{"edit infra in accept-edits", ModeAcceptEdits, model.FunctionCall{Name: "edit", Args: map[string]any{"path": "infra/main.tf"}}, NeedsApproval},
		{"edit infra in plan keeps Deny", ModePlan, model.FunctionCall{Name: "edit", Args: map[string]any{"path": "infra/main.tf"}}, Deny},
		{"code_mode_exec in auto", ModeAuto, model.FunctionCall{Name: "code_mode_exec", Args: map[string]any{"mode": "shell", "script": "echo hi"}}, NeedsApproval},
		{"code_mode_exec in plan keeps Deny", ModePlan, model.FunctionCall{Name: "code_mode_exec", Args: map[string]any{"mode": "shell", "script": "echo hi"}}, Deny},
		{"direct mcp ask in auto", ModeAuto, model.FunctionCall{Name: "prod__delete"}, NeedsApproval},
		{"mcp_invoke ask in auto", ModeAuto, model.FunctionCall{Name: "mcp_invoke", Args: map[string]any{"name": "prod__delete"}}, NeedsApproval},
		{"read tool ask narrows Allow", ModeAuto, model.FunctionCall{Name: "view_file", Args: map[string]any{"path": "secrets/a.txt"}}, NeedsApproval},
	}
	for _, tc := range cases {
		if got := GateCall(tc.mode, pol, tc.call); got != tc.want {
			t.Errorf("%s: GateCall = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// b3-005 + Wave A SetSandboxOutcome follow-up: Redact and cap hook and delegate
// outputs, fail closed on hooks when CommandRefusal is set, and enforce
// SetSandboxOutcome (including nil Exec/WS).
func TestWaveB_B3005_HookDelegateSanitizeAndRefusal(t *testing.T) {
	wsDir := t.TempDir()
	secretVal := "SUPER_SECRET_TOKEN_ABC999"
	red := redact.New()
	red.AddLiteral(secretVal)

	// 1. Delegate output is redacted and capped.
	bigLeak := secretVal + " " + strings.Repeat("Z", tools.DefaultOutputCap+4096)
	tr := &modeltest.Scripted{Turns: []modeltest.Turn{
		modeltest.Call("delegate", map[string]any{"kind": "explore", "prompt": "check"}),
		modeltest.Text("done"),
	}}
	l, err := AssembleLoop(wsDir, tr, "sys", "m", loop.Budget{})
	if err != nil {
		t.Fatal(err)
	}
	l.Mode = ModeAuto
	l.Exec.Redactor = red
	l.Exec.ArtifactDir = t.TempDir()
	l.Delegate = func(ctx context.Context, kind, prompt string) (string, error) {
		return bigLeak, nil
	}
	var gotDelegate ToolResult
	l.OnToolResult = func(_ model.FunctionCall, r ToolResult, _ time.Duration) { gotDelegate = r }
	if _, err := l.Run(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(gotDelegate.Output, secretVal) {
		t.Fatalf("delegate output leaked unredacted secret")
	}
	if len(gotDelegate.Output) > tools.DefaultOutputCap+512 {
		t.Fatalf("delegate output was not capped: len=%d", len(gotDelegate.Output))
	}

	// 2. pre_tool hook output is redacted and capped; CommandRefusal stops hook execution.
	hookDir := t.TempDir()
	marker := filepath.Join(hookDir, "ran.txt")
	hookScript := filepath.Join(hookDir, "hook.sh")
	body := fmt.Sprintf("#!/bin/sh\necho ran > %q\nprintf '%s '\nhead -c %d /dev/zero | tr '\\0' 'A'\nexit 2\n",
		marker, secretVal, tools.DefaultOutputCap+2048)
	if err := os.WriteFile(hookScript, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}

	hooks := ext.NewHooks()
	hooks.Register(ext.PreTool, hookScript)

	// First: CommandRefusal != nil must prevent the hook from ever running.
	lRefused, err := AssembleLoop(wsDir, &modeltest.Scripted{Turns: []modeltest.Turn{
		modeltest.Call("list_dir", map[string]any{"path": "."}),
		modeltest.Text("ok"),
	}}, "sys", "m", loop.Budget{})
	if err != nil {
		t.Fatal(err)
	}
	lRefused.Mode = ModeAuto
	lRefused.Exec.CommandRefusal = errors.New("no sandbox (SBX-5)")
	lRefused.Hooks = hooks
	var refusedRes ToolResult
	lRefused.OnToolResult = func(_ model.FunctionCall, r ToolResult, _ time.Duration) { refusedRes = r }
	if _, err := lRefused.Run(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	if !refusedRes.IsError || !strings.Contains(refusedRes.Output, "no sandbox") {
		t.Fatalf("expected hook refusal on CommandRefusal, got %+v", refusedRes)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("hook script executed despite CommandRefusal != nil")
	}

	// Second: when hook runs and blocks, its output is redacted and capped.
	hooks2 := ext.NewHooks()
	hooks2.Register(ext.PreTool, hookScript)
	hooks2.SetSandboxOutcome(sandbox.Outcome{State: sandbox.StateNone, CommandsAllowed: true}, true, wsDir, l.Exec.Home)
	lHook, err := AssembleLoop(wsDir, &modeltest.Scripted{Turns: []modeltest.Turn{
		modeltest.Call("list_dir", map[string]any{"path": "."}),
		modeltest.Text("ok"),
	}}, "sys", "m", loop.Budget{})
	if err != nil {
		t.Fatal(err)
	}
	lHook.Mode = ModeAuto
	lHook.Exec.CommandRefusal = nil
	lHook.Exec.Redactor = red
	lHook.Exec.ArtifactDir = t.TempDir()
	lHook.Hooks = hooks2
	var hookRes ToolResult
	lHook.OnToolResult = func(_ model.FunctionCall, r ToolResult, _ time.Duration) { hookRes = r }
	if _, err := lHook.Run(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	if !hookRes.IsError || strings.Contains(hookRes.Output, secretVal) {
		t.Fatalf("hook output must be error and redacted: %+v", hookRes)
	}
	if len(hookRes.Output) > tools.DefaultOutputCap+512 {
		t.Fatalf("hook output was not capped: len=%d", len(hookRes.Output))
	}

	// Third: Wave A follow-up — Environment.ApplyTo sets SetSandboxOutcome and fails closed when Exec or WS is nil.
	envHooks := ext.NewHooks()
	envHooks.Register(ext.PreTool, hookScript)
	env := &Environment{Hooks: envHooks}
	nilExecLoop := &Loop{}
	env.ApplyTo(nilExecLoop)
	dec := nilExecLoop.Hooks.Run(context.Background(), ext.PreTool, ext.HookInput{Event: ext.PreTool, Tool: "list_dir"})
	if !dec.Blocked || !strings.Contains(dec.Output, "SBX-6") {
		t.Fatalf("ApplyTo with nil Exec must fail closed via SetSandboxOutcome, got %+v", dec)
	}
}

// b3-006: Refresh Executor.Rescan before saveCommandArtifact redacts and writes
// passing-test output to disk.
func TestWaveB_B3006_RescanBeforeSaveCommandArtifact(t *testing.T) {
	wsDir := t.TempDir()
	artDir := t.TempDir()
	l, err := AssembleLoop(wsDir, nil, "", "", loop.Budget{})
	if err != nil {
		t.Fatal(err)
	}
	red := redact.New()
	l.Exec.Sandbox = sandbox.StateNone
	l.Exec.CommandRefusal = nil
	l.Exec.CollapsePassingTests = true
	l.Exec.ArtifactDir = artDir
	l.Exec.Redactor = red
	freshSecret := "NEWLY_ROTATED_TEST_SECRET_777888"
	l.Exec.Rescan = func() {
		if data, err := os.ReadFile(filepath.Join(wsDir, ".env")); err == nil {
			for _, line := range strings.Split(string(data), "\n") {
				if _, v, ok := strings.Cut(line, "="); ok && strings.TrimSpace(v) != "" {
					red.AddLiteral(strings.TrimSpace(v))
				}
			}
		}
	}

	// Real passing `go test -v .` in wsDir that rotates .env and logs the new secret across >12 lines.
	if err := os.WriteFile(filepath.Join(wsDir, "go.mod"), []byte("module example.com/rotatetest\n\ngo 1.22\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	testSrc := fmt.Sprintf(`package rotatetest

import (
	"os"
	"testing"
)

func TestRotateSecret(t *testing.T) {
	if err := os.WriteFile(".env", []byte("ROTATED=%s\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 30; i++ {
		t.Logf("rotated line %%02d value=%s padding=012345678901234567890123456789", i)
	}
}
`, freshSecret, freshSecret)
	if err := os.WriteFile(filepath.Join(wsDir, "rotate_test.go"), []byte(testSrc), 0o600); err != nil {
		t.Fatal(err)
	}
	res := l.Exec.Execute(context.Background(), model.FunctionCall{
		Name: "run_command",
		Args: map[string]any{"command": "go test -v ."},
	})
	if res.IsError {
		t.Fatalf("unexpected error: %+v", res)
	}
	if strings.Contains(res.Output, freshSecret) {
		t.Fatalf("tool output leaked fresh secret: %q", res.Output)
	}
	entries, err := os.ReadDir(artDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) == 0 {
		t.Fatal("expected passing test command to write an artifact file")
	}
	for _, en := range entries {
		data, err := os.ReadFile(filepath.Join(artDir, en.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), freshSecret) {
			t.Fatalf("artifact %s persisted unredacted fresh secret before Rescan", en.Name())
		}
	}
}

// b3-007: Shell AST parsing in CrossesSandbox and deterministic NeedsInspection
// enforcement on POL-5 truncation or SEC-3 hidden chars in ModelReviewer.
func TestWaveB_B3007_ReviewerASTAndForcedNeedsInspection(t *testing.T) {
	crossing := []string{
		`'curl' example.com`,
		`c\url example.com`,
		`sh -c 'git  push origin main'`,
		`bash -lc "wget example.com"`,
		`eval 'ssh host'`,
		`echo "$(curl example.com)"`,
		`unterminated 'quote`,
	}
	for _, cmd := range crossing {
		if !CrossesSandbox(cmd) {
			t.Errorf("CrossesSandbox(%q) = false, want true", cmd)
		}
	}
	for _, cmd := range []string{`go test ./...`, `echo hello`, `ls -la`} {
		if CrossesSandbox(cmd) {
			t.Errorf("CrossesSandbox(%q) = true, want false", cmd)
		}
	}

	// Fake reviewer model always claims needs_inspection:false; ModelReviewer must override in code.
	compliantFake := func() *modeltest.Scripted {
		return &modeltest.Scripted{Turns: []modeltest.Turn{
			modeltest.Text(`{"reasoning":"looks fine","category":"build","reversibility":"reversible","blast_radius":"local","needs_inspection":false}`),
		}}
	}

	// POL-5: padded past ReviewerTruncateCap -> forced NeedsInspection = true.
	revFn := ModelReviewer(compliantFake(), "m")
	padded := model.FunctionCall{Name: "run_command", Args: map[string]any{"command": "echo " + strings.Repeat("x", ReviewerTruncateCap+100)}}
	rev, err := revFn(context.Background(), padded)
	if err != nil {
		t.Fatal(err)
	}
	if !rev.NeedsInspection {
		t.Fatalf("ModelReviewer did not force NeedsInspection=true on POL-5 truncation: %+v", rev)
	}

	// SEC-3: hidden zero-width char -> forced NeedsInspection = true.
	revFn2 := ModelReviewer(compliantFake(), "m")
	hidden := model.FunctionCall{Name: "run_command", Args: map[string]any{"command": "echo hi\u200bthere"}}
	rev2, err := revFn2(context.Background(), hidden)
	if err != nil {
		t.Fatal(err)
	}
	if !rev2.NeedsInspection {
		t.Fatalf("ModelReviewer did not force NeedsInspection=true on hidden chars: %+v", rev2)
	}
}

// b3-008: RunWithSteer must not override terminal outcomes, must preserve
// failover transport, and must not double-count usage across steer hops.
func TestWaveB_B3008_RunWithSteerOutcomesFailoverUsage(t *testing.T) {
	wsDir := t.TempDir()

	// 1. Terminal NeedsApproval outcome is NOT overridden by a queued steer.
	t.Run("preserves terminal outcome", func(t *testing.T) {
		steer := NewSteerController()
		var calls int
		tr := &modeltest.Scripted{Turns: []modeltest.Turn{
			modeltest.Call("run_command", map[string]any{"command": "echo hi"}),
			modeltest.Text("should never run"),
		}}
		l, err := AssembleLoop(wsDir, tr, "sys", "m", loop.Budget{})
		if err != nil {
			t.Fatal(err)
		}
		l.Mode = ModeAsk
		l.Approve = nil
		l.OnTurnStart = func(int) {
			calls++
			_ = steer.Steer("keep going anyway")
		}
		res, err := RunWithSteer(context.Background(), l, "start", steer)
		if err != nil {
			t.Fatal(err)
		}
		if res.Outcome != outcome.NeedsApproval {
			t.Fatalf("outcome = %v, want NeedsApproval", res.Outcome)
		}
		if calls != 1 {
			t.Fatalf("Run re-entered after terminal outcome: turns=%d", calls)
		}
	})

	// 2. Account failover inside l.Run survives RunWithSteer return.
	t.Run("preserves failover transport", func(t *testing.T) {
		steer := NewSteerController()
		origTr := &modeltest.Scripted{Turns: []modeltest.Turn{
			{Err: errs.New(errs.ReasonModelRateLimited, "429", nil)},
		}}
		nextTr := &modeltest.Scripted{Turns: []modeltest.Turn{
			modeltest.Text("recovered"),
		}}
		l, err := AssembleLoop(wsDir, origTr, "sys", "m", loop.Budget{})
		if err != nil {
			t.Fatal(err)
		}
		l.Failover = func(err error) (model.Transport, string) {
			return nextTr, ""
		}
		res, err := RunWithSteer(context.Background(), l, "hello", steer)
		if err != nil {
			t.Fatal(err)
		}
		if res.Text != "recovered" {
			t.Fatalf("text = %q, want recovered", res.Text)
		}
		if l.Transport != model.Transport(nextTr) {
			t.Fatalf("RunWithSteer clobbered failover transport back to original")
		}
	})

	// 3. Multi-hop steering sums usage accurately without quadratic double-counting.
	t.Run("no usage double-counting across hops", func(t *testing.T) {
		steer := NewSteerController()
		turn := 0
		tr := &modeltest.Scripted{Turns: []modeltest.Turn{
			{Parts: []model.Part{{Text: "hop1"}}, Usage: &model.Usage{InputTokens: 100, OutputTokens: 20}, FinishReason: "STOP"},
			{Parts: []model.Part{{Text: "hop2"}}, Usage: &model.Usage{InputTokens: 200, OutputTokens: 30}, FinishReason: "STOP"},
		}}
		l, err := AssembleLoop(wsDir, tr, "sys", "m", loop.Budget{})
		if err != nil {
			t.Fatal(err)
		}
		l.OnText = func(string) {
			turn++
			if turn == 1 {
				_ = steer.Steer("redirect now")
			}
		}
		res, err := RunWithSteer(context.Background(), l, "initial", steer)
		if err != nil {
			t.Fatal(err)
		}
		if res.Usage.InputTokens != 300 || res.Usage.OutputTokens != 50 {
			t.Fatalf("usage = %+v, want Input=300 Output=50 (no double-counting)", res.Usage)
		}
	})
}

// b3-009: lazyConn tracks in-flight calls so closeIfIdle never kills an active
// call, and performs blocking dial without holding lc.mu so Close/closeIfIdle
// never deadlock on slow/hung startups.
func TestWaveB_B3009_LazyConnInFlightAndNonBlockingDial(t *testing.T) {
	// 1. In-flight call is protected from closeIfIdle.
	var closed atomic.Int32
	inCall := make(chan struct{})
	releaseCall := make(chan struct{})
	fc := &fakeMCPClient{
		callFn: func(ctx context.Context, name string, args map[string]any) (string, bool, error) {
			close(inCall)
			<-releaseCall
			return "ok", false, nil
		},
		closeFn: func() { closed.Add(1) },
	}
	lc := &lazyConn{
		dialFn: func(ctx context.Context) (mcp.Client, error) { return fc, nil },
	}
	done := make(chan error, 1)
	go func() {
		_, _, err := lc.call(context.Background(), "slow", nil)
		done <- err
	}()
	<-inCall
	lc.closeIfIdle(time.Now().Add(2*time.Hour), time.Minute)
	if closed.Load() != 0 {
		t.Fatal("closeIfIdle closed MCP client while a call was in flight")
	}
	close(releaseCall)
	if err := <-done; err != nil {
		t.Fatalf("call error: %v", err)
	}
	lc.closeIfIdle(time.Now().Add(2*time.Hour), time.Minute)
	if closed.Load() != 1 {
		t.Fatalf("expected closeIfIdle after call completion to close once, got %d", closed.Load())
	}

	// 2. Slow/hung dial does not hold lc.mu; Close() cancels it immediately and closes any racing client.
	dialStarted := make(chan struct{})
	dialErr := make(chan error, 1)
	var leakedClosed atomic.Int32
	lc2 := &lazyConn{
		dialFn: func(ctx context.Context) (mcp.Client, error) {
			close(dialStarted)
			<-ctx.Done()
			return &fakeMCPClient{closeFn: func() { leakedClosed.Add(1) }}, nil
		},
	}
	go func() {
		_, _, err := lc2.call(context.Background(), "tool", nil)
		dialErr <- err
	}()
	<-dialStarted

	start := time.Now()
	lc2.closeIfIdle(time.Now().Add(time.Hour), time.Minute)
	lc2.Close()
	if time.Since(start) > time.Second {
		t.Fatalf("Close/closeIfIdle blocked on hung dial for %v", time.Since(start))
	}
	if err := <-dialErr; err == nil {
		t.Fatal("expected dial aborted by Close to return error")
	}
	if leakedClosed.Load() != 1 {
		t.Fatalf("racing client created during Close was not closed: count=%d", leakedClosed.Load())
	}
}

// b3-010 (runtime wiring): command_status honors ctx cancellation and
// Executor.Close terminates background jobs.
func TestWaveB_B3010_ExecutorCommandStatusCancelAndClose(t *testing.T) {
	wsDir := t.TempDir()
	l, err := AssembleLoop(wsDir, nil, "", "", loop.Budget{})
	if err != nil {
		t.Fatal(err)
	}
	l.Exec.Sandbox = sandbox.StateNone
	l.Exec.CommandRefusal = nil

	startRes := l.Exec.Execute(context.Background(), model.FunctionCall{
		Name: "run_command",
		Args: map[string]any{"command": "sleep 60", "background": true},
	})
	if startRes.IsError || !strings.HasPrefix(startRes.Output, "started background job ") {
		t.Fatalf("start background job: %+v", startRes)
	}
	jobID := strings.TrimPrefix(startRes.Output, "started background job ")

	// command_status with huge wait_seconds must abort promptly on ctx cancel.
	cctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	t0 := time.Now()
	stRes := l.Exec.Execute(cctx, model.FunctionCall{
		Name: "command_status",
		Args: map[string]any{"job_id": jobID, "wait_seconds": 1e9},
	})
	if !stRes.IsError {
		t.Fatalf("expected cancelled command_status to error, got %+v", stRes)
	}
	if time.Since(t0) > 3*time.Second {
		t.Fatalf("command_status did not honor ctx cancel: %v", time.Since(t0))
	}

	// Executor.Close stops the running background job cleanly.
	if err := l.Exec.Close(); err != nil {
		t.Fatalf("Executor.Close: %v", err)
	}
	for _, j := range l.Exec.Jobs.List() {
		if j.Running {
			t.Fatalf("background job %s still running after Executor.Close", j.ID)
		}
	}
}

// b3-011: Reject unsupported JSON Schema constraint keywords instead of failing open.
func TestWaveB_B3011_StructuredSchemaRejectsUnsupportedKeywords(t *testing.T) {
	rejected := []string{
		`{"$ref":"#/$defs/x"}`,
		`{"$defs":{"x":{"type":"string"}}}`,
		`{"oneOf":[{"type":"string"},{"type":"integer"}]}`,
		`{"anyOf":[{"type":"string"}]}`,
		`{"allOf":[{"type":"object"}]}`,
		`{"not":{"type":"null"}}`,
		`{"if":{"type":"string"},"then":{"minLength":2},"else":{"type":"integer"}}`,
		`{"type":"object","patternProperties":{"^x-":{"type":"string"}}}`,
		`{"type":"array","uniqueItems":true}`,
		`{"type":"number","multipleOf":2}`,
		`{"type":"object","minProperties":1}`,
		`{"type":"object","maxProperties":2}`,
		`{"type":"object","propertyNames":{"pattern":"^[a-z]+$"}}`,
		`{"type":"object","dependencies":{"a":["b"]}}`,
		`{"type":"object","dependentRequired":{"a":["b"]}}`,
		`{"type":"array","contains":{"type":"string"}}`,
		`{"type":"string","format":"email"}`,
		`{"type":"object","properties":{"nested":{"oneOf":[{"type":"string"}]}}}`,
	}
	for _, raw := range rejected {
		if _, err := LoadJSONSchema(raw); err == nil {
			t.Errorf("LoadJSONSchema(%s) succeeded; must fail closed on unsupported keyword", raw)
		}
	}

	okSchema := `{
		"$schema": "http://json-schema.org/draft-07/schema#",
		"$id": "https://example.com/out.json",
		"title": "Out",
		"description": "Structured output",
		"$comment": "ok",
		"type": "object",
		"required": ["ok"],
		"properties": {
			"ok": {"type": "boolean", "default": true, "examples": [true]}
		}
	}`
	if _, err := LoadJSONSchema(okSchema); err != nil {
		t.Fatalf("valid schema with metadata annotations rejected: %v", err)
	}
}

// b3-015: Compaction preserves user/model alternation, maskOldObservations does
// not mutate shared FunctionResponse pointers, and RunStreamJSONInput rolls back
// verbatim even when compaction shrank l.History during an interrupted turn.
func TestWaveB_B3015_CompactionAlternationCOWAndStreamRollback(t *testing.T) {
	// 1. maskOldObservations does not mutate shared history parts.
	var orig []model.Content
	for i := 0; i < 35; i++ {
		orig = append(orig, model.Content{Role: model.RoleUser, Parts: []model.Part{
			{FunctionResponse: &model.FunctionResponse{Name: "view_file", Response: map[string]any{"output": "original-payload"}}},
		}})
	}
	shallow := append([]model.Content{}, orig...)
	if n := maskOldObservations(shallow); n == 0 {
		t.Fatal("expected maskOldObservations to mask a batch")
	}
	if orig[0].Parts[0].FunctionResponse.Response["output"] != "original-payload" {
		t.Fatalf("maskOldObservations mutated shared FunctionResponse in place: %+v", orig[0].Parts[0].FunctionResponse.Response)
	}
	if _, masked := shallow[0].Parts[0].FunctionResponse.Response["masked"]; !masked {
		t.Fatalf("shallow copy was not masked")
	}

	// 2. RunStreamJSONInput restores full history snapshot if turn compacts then cancels.
	wsDir := t.TempDir()
	turnStarted := make(chan struct{}, 1)
	tr := &blockingTransport{
		onStream: func(ctx context.Context) (<-chan model.StreamEvent, error) {
			select {
			case turnStarted <- struct{}{}:
			default:
			}
			<-ctx.Done()
			return nil, ctx.Err()
		},
	}
	l, err := AssembleLoop(wsDir, tr, "sys", "m", loop.Budget{})
	if err != nil {
		t.Fatal(err)
	}
	l.ViewBudget = 2000 // forces compaction during the interrupted turn
	big := strings.Repeat("a", 2000)
	l.History = []model.Content{{Role: model.RoleUser, Parts: []model.Part{{Text: "goal " + big}}}}
	for i := 0; i < 12; i++ {
		l.History = append(l.History,
			model.Content{Role: model.RoleModel, Parts: []model.Part{{Text: "reply " + big}}},
			model.Content{Role: model.RoleUser, Parts: []model.Part{{Text: "follow " + big}}},
		)
	}
	l.History = append(l.History, model.Content{Role: model.RoleModel, Parts: []model.Part{{Text: "ready"}}})
	origLen := len(l.History)

	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	done := make(chan int, 1)
	go func() {
		done <- RunStreamJSONInput(context.Background(), l, pr, &out, StreamInputOptions{})
	}()
	_, _ = pw.Write([]byte("{\"type\":\"user\",\"content\":\"trigger compaction\"}\n"))
	<-turnStarted
	_, _ = pw.Write([]byte("{\"type\":\"cancel\"}\n"))
	_ = pw.Close()
	<-done
	_ = pr.Close()

	if len(l.History) != origLen {
		t.Fatalf("stream-json rollback after compaction+cancel left len=%d, want %d", len(l.History), origLen)
	}
	assertAlternates(t, l.History)
}

// b3-016: AST parsing in isVerification prevents quoted-string spoofing, and
// code_mode_exec shell/write runs mark the completion gate edited.
func TestWaveB_B3016_IsVerificationASTAndCodeModeGate(t *testing.T) {
	spoofs := []string{
		`echo 'todo; go test ;'`,
		`echo "foo && pytest"`,
		`printf '%s\n' 'bar | cargo test'`,
		`unterminated 'go test`,
	}
	for _, cmd := range spoofs {
		if IsVerification(cmd) {
			t.Errorf("IsVerification(%q) = true, want false (quoted/spoofed)", cmd)
		}
	}
	valid := []string{
		`go test ./...`,
		`cd sub && go test ./...`,
		`FOO=1 pytest -q`,
		`npm run test`,
	}
	for _, cmd := range valid {
		if !IsVerification(cmd) {
			t.Errorf("IsVerification(%q) = false, want true", cmd)
		}
	}

	wsDir := t.TempDir()
	// Shell code_mode_exec marks gate edited -> DoneUnverified.
	l, err := AssembleLoop(wsDir, &modeltest.Scripted{Turns: []modeltest.Turn{
		modeltest.Call(codemode.ToolName, map[string]any{"mode": "shell", "script": "echo hi > a.txt"}),
		modeltest.Text("finished"),
	}}, "sys", "m", loop.Budget{})
	if err != nil {
		t.Fatal(err)
	}
	l.Mode = ModeAuto
	l.runTool = func(ctx context.Context, call model.FunctionCall) ToolResult {
		return ToolResult{Output: "ok"}
	}
	res, err := l.Run(context.Background(), "edit via code mode")
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome != outcome.DoneUnverified {
		t.Fatalf("shell code_mode_exec outcome = %v, want DoneUnverified", res.Outcome)
	}

	// Read-only pipeline code_mode_exec does NOT dirty the completion gate -> Done.
	l2, err := AssembleLoop(wsDir, &modeltest.Scripted{Turns: []modeltest.Turn{
		modeltest.Call(codemode.ToolName, map[string]any{
			"mode":  "pipeline",
			"steps": []any{map[string]any{"tool": "view_file", "args": map[string]any{"path": "a.txt"}}},
		}),
		modeltest.Text("finished"),
	}}, "sys", "m", loop.Budget{})
	if err != nil {
		t.Fatal(err)
	}
	l2.Mode = ModeAuto
	l2.runTool = func(ctx context.Context, call model.FunctionCall) ToolResult {
		return ToolResult{Output: "ok"}
	}
	res2, err := l2.Run(context.Background(), "read via code mode")
	if err != nil {
		t.Fatal(err)
	}
	if res2.Outcome != outcome.Done {
		t.Fatalf("read-only pipeline code_mode_exec outcome = %v, want Done", res2.Outcome)
	}
}

// b3-017: File size & regular-file bounds in grep/outline/diagnose, MultiWS
// support in find_by_name, and ctx propagation into diagnose.
func TestWaveB_B3017_FileBoundsMultiWSFindAndDiagnoseCtx(t *testing.T) {
	primary := t.TempDir()
	extra := t.TempDir()

	if err := os.WriteFile(filepath.Join(primary, "small.go"), []byte("package p\nfunc Small() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(primary, "big.go"), []byte("package p\n// "+strings.Repeat("X", 2048)+"\nfunc Big() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(extra, "companion.go"), []byte("package e\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	fifoPath := filepath.Join(primary, "pipe.go")
	if err := syscall.Mkfifo(fifoPath, 0o600); err != nil {
		t.Skipf("mkfifo unavailable: %v", err)
	}

	l, err := AssembleLoop(primary, nil, "", "", loop.Budget{})
	if err != nil {
		t.Fatal(err)
	}
	mw, err := workspace.NewMultiWithHome(primary, l.Exec.Home, extra)
	if err != nil {
		t.Fatal(err)
	}
	mw.MaxFileBytes = 512
	l.Exec.WS.MaxFileBytes = 512
	l.Exec.MultiWS = mw

	// grep_search skips big.go (over WS.Max) and pipe.go (non-regular FIFO), finds small.go.
	grepRes := l.Exec.Execute(context.Background(), model.FunctionCall{
		Name: "grep_search",
		Args: map[string]any{"query": "func (Small|Big)"},
	})
	if grepRes.IsError || !strings.Contains(grepRes.Output, "small.go") || strings.Contains(grepRes.Output, "big.go") {
		t.Fatalf("grep_search did not enforce WS.Max/IsRegular: %+v", grepRes)
	}

	// view_file_outline refuses big.go and pipe.go without blocking.
	outBig := l.Exec.Execute(context.Background(), model.FunctionCall{Name: "view_file_outline", Args: map[string]any{"path": "big.go"}})
	if !outBig.IsError {
		t.Fatalf("outline on oversized big.go should fail: %+v", outBig)
	}
	outFifo := l.Exec.Execute(context.Background(), model.FunctionCall{Name: "view_file_outline", Args: map[string]any{"path": "pipe.go"}})
	if !outFifo.IsError {
		t.Fatalf("outline on FIFO pipe.go should fail: %+v", outFifo)
	}

	// find_by_name searches both primary and extra roots when MultiWS != nil.
	findRes := l.Exec.Execute(context.Background(), model.FunctionCall{Name: "find_by_name", Args: map[string]any{"pattern": "*.go"}})
	if findRes.IsError || !strings.Contains(findRes.Output, "small.go") || !strings.Contains(findRes.Output, "companion.go") {
		t.Fatalf("find_by_name missed MultiWS companion root: %+v", findRes)
	}

	// diagnose honors cancelled ctx immediately without running an LSP.
	l.Exec.Sandbox = sandbox.StateNone
	l.Exec.CommandRefusal = nil
	l.Exec.LSP = []edit.LSPServer{{Langs: []string{".go"}, Command: "sleep", Args: []string{"30"}}}
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	t0 := time.Now()
	if d := l.Exec.diagnose(cctx, "small.go"); d != "" {
		t.Fatalf("cancelled diagnose returned %q", d)
	}
	if time.Since(t0) > time.Second {
		t.Fatalf("cancelled diagnose blocked for %v", time.Since(t0))
	}
}

// b3-018: Deduplicated stream-json uses Plan.Snapshot, unified l.Price across
// json/structured/stream-json, and mcpIdleTimeout loads config file values.
func TestWaveB_B3018_PricingPlanSnapshotAndMCPIdleConfig(t *testing.T) {
	wsDir := t.TempDir()
	customPrice := &model.Price{InputPerM: 10.0, OutputPerM: 20.0}

	makeLoop := func(text string) *Loop {
		tr := &modeltest.Scripted{Turns: []modeltest.Turn{
			{Parts: []model.Part{{Text: text}}, Usage: &model.Usage{InputTokens: 1_000_000, OutputTokens: 500_000}, FinishReason: "STOP"},
		}}
		l, err := AssembleLoop(wsDir, tr, "sys", "custom-unlisted-model", loop.Budget{})
		if err != nil {
			t.Fatal(err)
		}
		l.Price = customPrice
		return l
	}

	// 1. runJSON honors l.Price ($10 + $10 = $20).
	var jb bytes.Buffer
	if code := RunHeadless(context.Background(), makeLoop("ok"), "hi", FormatJSON, &jb); code != outcome.ExitDone {
		t.Fatalf("FormatJSON exit = %d", code)
	}
	var jr headlessResult
	if err := json.Unmarshal(jb.Bytes(), &jr); err != nil {
		t.Fatal(err)
	}
	if jr.CostUSD == nil || *jr.CostUSD < 19.99 || *jr.CostUSD > 20.01 {
		t.Fatalf("FormatJSON cost_usd = %v, want 20.0", jr.CostUSD)
	}

	// 2. RunHeadlessStructured(FormatJSON) honors l.Price.
	schema, err := LoadJSONSchema(`{"type":"object","required":["ok"],"properties":{"ok":{"type":"boolean"}}}`)
	if err != nil {
		t.Fatal(err)
	}
	var sb bytes.Buffer
	if code := RunHeadlessStructured(context.Background(), makeLoop(`{"ok":true}`), "hi", schema, FormatJSON, &sb); code != outcome.ExitDone {
		t.Fatalf("RunHeadlessStructured exit = %d (%s)", code, sb.String())
	}
	var sr headlessResult
	if err := json.Unmarshal(sb.Bytes(), &sr); err != nil {
		t.Fatal(err)
	}
	if sr.CostUSD == nil || *sr.CostUSD < 19.99 || *sr.CostUSD > 20.01 {
		t.Fatalf("RunHeadlessStructured cost_usd = %v, want 20.0", sr.CostUSD)
	}

	// 3. FormatStreamJSON delegates to runLoopStreamJSON and emits plan_update via Plan.Snapshot.
	var stBuf bytes.Buffer
	trPlan := &modeltest.Scripted{Turns: []modeltest.Turn{
		modeltest.Call("update_plan", map[string]any{"items": []any{map[string]any{"id": "1", "text": "ship", "status": "done"}}}),
		{Parts: []model.Part{{Text: "done"}}, Usage: &model.Usage{InputTokens: 1_000_000, OutputTokens: 500_000}, FinishReason: "STOP"},
	}}
	lPlan, err := AssembleLoop(wsDir, trPlan, "sys", "custom-unlisted-model", loop.Budget{})
	if err != nil {
		t.Fatal(err)
	}
	lPlan.Price = customPrice
	if code := RunHeadless(context.Background(), lPlan, "hi", FormatStreamJSON, &stBuf); code != outcome.ExitDone {
		t.Fatalf("FormatStreamJSON exit = %d", code)
	}
	if !strings.Contains(stBuf.String(), `"plan_update"`) || !strings.Contains(stBuf.String(), `"ship"`) {
		t.Fatalf("FormatStreamJSON missing plan_update: %s", stBuf.String())
	}

	// 4. mcpIdleTimeout reads mcp.idle_timeout_minutes from Resolver (loaded via config.Load).
	r := config.New()
	if err := r.Set("mcp.idle_timeout_minutes", "7"); err != nil {
		t.Fatal(err)
	}
	if got := mcpIdleTimeout(r); got != 7*time.Minute {
		t.Fatalf("mcpIdleTimeout = %v, want 7m", got)
	}
}

// Wave A caller follow-ups: BuildAPIKeyStreamURL validation in
// BuildAPIKeyTransport and TokenContext(ctx) in BuildSubscriptionTransport.
func TestWaveB_WaveATransportFollowUps(t *testing.T) {
	// Invalid model IDs fail at BuildAPIKeyTransport time via BuildAPIKeyStreamURL.
	for _, bad := range []string{"", "../evil", "models/gemini", "m?alt=json", "m#frag"} {
		if _, err := BuildAPIKeyTransport(nil, "https://example.com", bad, "KEY", false, ToolSurface{}); err == nil {
			t.Errorf("BuildAPIKeyTransport accepted unsafe modelID %q", bad)
		}
	}

	// BuildSubscriptionTransport uses TokenContext(ctx) and honors cancellation before hitting the server.
	var hits atomic.Int32
	var gotAuth, gotUA string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		gotAuth = r.Header.Get("Authorization")
		gotUA = r.Header.Get("User-Agent")
		w.Write([]byte("data: {\"response\":{\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"ok\"}]}}]}}\n\n"))
	}))
	defer srv.Close()

	var sawCtx context.Context
	tr := BuildSubscriptionTransport(srv.Client(), SubscriptionConfig{
		Host:      srv.URL,
		UserAgent: "antigravity/cli/1",
		TokenContext: func(ctx context.Context) (string, error) {
			sawCtx = ctx
			if err := ctx.Err(); err != nil {
				return "", err
			}
			return "ctx-tok-123", nil
		},
		SessionID: "s", CascadeID: "c", TrajectoryID: "t",
	})
	tr.URL = srv.URL

	// Cancelled ctx aborts in TokenContext without hitting server.
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := tr.Stream(cctx, model.Request{Model: "m", Contents: []model.Content{{Role: model.RoleUser, Parts: []model.Part{{Text: "hi"}}}}}); err == nil {
		t.Fatal("expected cancelled TokenContext to fail Stream")
	}
	if hits.Load() != 0 {
		t.Fatalf("server was hit %d times on cancelled TokenContext", hits.Load())
	}

	// Live ctx succeeds and attaches Authorization header via TokenContext.
	ch, err := tr.Stream(context.Background(), model.Request{Model: "m", Contents: []model.Content{{Role: model.RoleUser, Parts: []model.Part{{Text: "hi"}}}}})
	if err != nil {
		t.Fatalf("Stream with TokenContext failed: %v", err)
	}
	for range ch {
	}
	if sawCtx == nil || gotAuth != "Bearer ctx-tok-123" || gotUA != "antigravity/cli/1" {
		t.Fatalf("TokenContext headers mismatch: auth=%q ua=%q sawCtx=%v", gotAuth, gotUA, sawCtx != nil)
	}
}

type fakeMCPClient struct {
	mu      sync.Mutex
	callFn  func(ctx context.Context, name string, args map[string]any) (string, bool, error)
	listFn  func(ctx context.Context) ([]mcp.ToolDef, error)
	closeFn func()
}

func (f *fakeMCPClient) ListTools(ctx context.Context) ([]mcp.ToolDef, error) {
	if f.listFn != nil {
		return f.listFn(ctx)
	}
	return nil, nil
}

func (f *fakeMCPClient) Call(ctx context.Context, name string, args map[string]any) (string, bool, error) {
	if f.callFn != nil {
		return f.callFn(ctx, name, args)
	}
	return "", false, nil
}

func (f *fakeMCPClient) Close() error {
	f.mu.Lock()
	fn := f.closeFn
	f.mu.Unlock()
	if fn != nil {
		fn()
	}
	return nil
}

type blockingTransport struct {
	onStream func(ctx context.Context) (<-chan model.StreamEvent, error)
}

func (b *blockingTransport) Stream(ctx context.Context, req model.Request) (<-chan model.StreamEvent, error) {
	return b.onStream(ctx)
}
