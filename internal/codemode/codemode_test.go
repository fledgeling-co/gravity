package codemode

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/fledgeling-co/gravity/internal/errs"
	"github.com/fledgeling-co/gravity/internal/policy"
	"github.com/fledgeling-co/gravity/internal/redact"
	"github.com/fledgeling-co/gravity/internal/sandbox"
	"github.com/fledgeling-co/gravity/internal/tools"
)

func fullSandboxOutcome() sandbox.Outcome {
	return sandbox.Outcome{
		State:           sandbox.StateBwrap,
		CommandsAllowed: true,
	}
}

func TestDeclaration(t *testing.T) {
	decl := Declaration()
	if decl.Name != "code_mode_exec" || ToolName != "code_mode_exec" {
		t.Fatalf("Declaration name = %q (ToolName=%q), want code_mode_exec", decl.Name, ToolName)
	}
	for _, prop := range []string{"mode", "steps", "script", "timeout_seconds"} {
		if _, ok := decl.Parameters.Properties[prop]; !ok {
			t.Fatalf("Declaration missing property %q", prop)
		}
	}
}

func TestRunnerRefusesWhenDisabled(t *testing.T) {
	ws := t.TempDir()
	var calls atomic.Int32
	r := NewRunner(Config{
		Enabled:   false,
		Workspace: ws,
		Sandbox:   fullSandboxOutcome(),
		Mode:      policy.ModeAuto,
		Dispatch: func(_ context.Context, _ string, _ map[string]any) ToolResponse {
			calls.Add(1)
			return ToolResponse{Output: "ok"}
		},
	})

	_, err := r.Run(context.Background(), ExecRequest{
		Mode:  "pipeline",
		Steps: []Step{{Tool: "list_dir"}},
	})
	if err == nil {
		t.Fatal("expected refusal when codemode.enabled=false")
	}
	var ge *errs.Error
	if !errors.As(err, &ge) || ge.Reason != errs.ReasonPolicyApprovalRequired {
		t.Fatalf("expected POLICY_APPROVAL_REQUIRED, got %v", err)
	}
	if calls.Load() != 0 {
		t.Fatalf("dispatcher called %d times when disabled", calls.Load())
	}
}

func TestRunnerFailsClosedWithoutOSSandbox(t *testing.T) {
	ws := t.TempDir()
	cases := []struct {
		name string
		sb   sandbox.Outcome
	}{
		{name: "empty", sb: sandbox.Outcome{}},
		{name: "none", sb: sandbox.Outcome{State: sandbox.StateNone, CommandsAllowed: true}},
		{name: "partial", sb: sandbox.Outcome{State: sandbox.StatePartial, CommandsAllowed: true}},
		{name: "host_declared", sb: sandbox.Outcome{State: sandbox.StateHostDeclared, CommandsAllowed: true}},
		{name: "bwrap_disallowed", sb: sandbox.Outcome{State: sandbox.StateBwrap, CommandsAllowed: false}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := NewRunner(Config{
				Enabled:   true,
				Workspace: ws,
				Sandbox:   tc.sb,
				Mode:      policy.ModeAuto,
				Dispatch: func(_ context.Context, _ string, _ map[string]any) ToolResponse {
					t.Error("dispatcher must not be called without OS sandbox")
					return ToolResponse{}
				},
			})
			_, err := r.Run(context.Background(), ExecRequest{
				Mode:  "pipeline",
				Steps: []Step{{Tool: "list_dir"}},
			})
			if err == nil {
				t.Fatalf("%s: expected SANDBOX_UNAVAILABLE", tc.name)
			}
			var ge *errs.Error
			if !errors.As(err, &ge) || ge.Reason != errs.ReasonSandboxUnavailable {
				t.Fatalf("%s: expected SANDBOX_UNAVAILABLE, got %v", tc.name, err)
			}
		})
	}
}

func TestRPCSocketSecurityAndAllowlist(t *testing.T) {
	ws := t.TempDir()
	srv, err := StartRPCServer(context.Background(), RPCServerConfig{
		Workspace: ws,
		Mode:      policy.ModeAuto,
		MaxCalls:  2,
		Dispatch: func(_ context.Context, tool string, _ map[string]any) ToolResponse {
			return ToolResponse{Output: "ran:" + tool}
		},
	})
	if err != nil {
		t.Fatalf("StartRPCServer: %v", err)
	}
	sockDir := srv.SocketDir()
	sockPath := srv.SocketPath()

	dirInfo, err := os.Stat(sockDir)
	if err != nil {
		t.Fatalf("stat sockDir: %v", err)
	}
	if perm := dirInfo.Mode().Perm(); perm != 0o700 {
		t.Fatalf("sockDir perm = %o, want 0700", perm)
	}
	sockInfo, err := os.Stat(sockPath)
	if err != nil {
		t.Fatalf("stat sockPath: %v", err)
	}
	if perm := sockInfo.Mode().Perm(); perm != 0o600 {
		t.Fatalf("sockPath perm = %o, want 0600", perm)
	}

	// Wrong token rejected without incrementing call counter.
	resp, err := CallRPC(context.Background(), sockPath, "wrong-token", "list_dir", nil)
	if err != nil {
		t.Fatalf("CallRPC wrong token: %v", err)
	}
	if resp.OK || !strings.Contains(resp.Error, "unauthorized") {
		t.Fatalf("expected unauthorized error, got %+v", resp)
	}
	if srv.CallCount() != 0 {
		t.Fatalf("CallCount = %d after unauthorized call, want 0", srv.CallCount())
	}

	// Recursive code_mode_exec rejected.
	resp, err = CallRPC(context.Background(), sockPath, srv.Token(), ToolName, nil)
	if err != nil {
		t.Fatalf("CallRPC recursive: %v", err)
	}
	if resp.OK || resp.Reason != string(errs.ReasonPolicyApprovalRequired) {
		t.Fatalf("expected recursive code_mode_exec refusal, got %+v", resp)
	}

	// Second valid call succeeds (total calls = 2 == MaxCalls).
	resp, err = CallRPC(context.Background(), sockPath, srv.Token(), "list_dir", nil)
	if err != nil {
		t.Fatalf("CallRPC list_dir: %v", err)
	}
	if !resp.OK || resp.Output != "ran:list_dir" {
		t.Fatalf("unexpected list_dir resp: %+v", resp)
	}

	// Third call hits MaxCalls ceiling with BUDGET_EXHAUSTED.
	resp, err = CallRPC(context.Background(), sockPath, srv.Token(), "list_dir", nil)
	if err != nil {
		t.Fatalf("CallRPC over max: %v", err)
	}
	if resp.OK || resp.Reason != string(errs.ReasonBudgetExhausted) {
		t.Fatalf("expected BUDGET_EXHAUSTED on call > MaxCalls, got %+v", resp)
	}
	if srv.CallCount() != 2 {
		t.Fatalf("CallCount = %d, want 2", srv.CallCount())
	}

	if err := srv.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, err := os.Stat(sockDir); !os.IsNotExist(err) {
		t.Fatalf("sockDir %s still exists after Close", sockDir)
	}
}

func TestRPCBoundariesPolicyRedactionAndCap(t *testing.T) {
	ws := t.TempDir()
	outsideDir := t.TempDir()
	outsideFile := filepath.Join(outsideDir, "secret.txt")
	if err := os.WriteFile(outsideFile, []byte("outside-data"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideFile, filepath.Join(ws, "escape-link.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(ws, ".git", "hooks"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(ws, ".ssh"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, ".ssh", "id_ed25519"), []byte("private-key"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "ok.txt"), []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}

	artDir := filepath.Join(t.TempDir(), "artifacts")
	red := redact.New()
	customSecret := "super-secret-literal-token-99999"
	red.AddLiteral(customSecret)

	// Fake Google API key shape to verify DefaultPatterns redaction.
	fakeKey := "AIzaSyD12345678901234567890123456789012"

	pol := policy.Policy{
		Rules: []policy.Rule{
			{Effect: policy.Deny, Tool: "run_command", CommandPrefix: "curl"},
		},
	}

	srv, err := StartRPCServer(context.Background(), RPCServerConfig{
		Workspace:   ws,
		Home:        ws, // treat ws as HOME as well to test SBX-3 ReadDenied inside workspace
		Mode:        policy.ModeAuto,
		Policy:      pol,
		Redactor:    red,
		ArtifactDir: artDir,
		MaxCalls:    32,
		Dispatch: func(_ context.Context, tool string, args map[string]any) ToolResponse {
			if args["path"] == "huge.txt" {
				return ToolResponse{Output: strings.Repeat("A", tools.DefaultOutputCap+4096) + fakeKey + customSecret}
			}
			return ToolResponse{Output: "ok:" + tool + ":" + fakeKey + ":" + customSecret}
		},
	})
	if err != nil {
		t.Fatalf("StartRPCServer: %v", err)
	}
	defer srv.Close()

	// 1. Symlink escape rejected with PATH_OUTSIDE_WORKSPACE.
	resp, err := CallRPC(context.Background(), srv.SocketPath(), srv.Token(), "view_file", map[string]any{"path": "escape-link.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if resp.OK || resp.Reason != string(errs.ReasonPathOutsideWorkspace) {
		t.Fatalf("symlink escape expected PATH_OUTSIDE_WORKSPACE, got %+v", resp)
	}

	// 2. Escaping run_command cwd rejected.
	resp, err = CallRPC(context.Background(), srv.SocketPath(), srv.Token(), "run_command", map[string]any{
		"command": "pwd",
		"cwd":     outsideDir,
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.OK || resp.Reason != string(errs.ReasonPathOutsideWorkspace) {
		t.Fatalf("escaping cwd expected PATH_OUTSIDE_WORKSPACE, got %+v", resp)
	}

	// 3. SBX-2 guardrail write deny (.git/hooks, .mcp.json).
	for _, guardPath := range []string{".git/hooks/pre-commit", ".mcp.json"} {
		resp, err = CallRPC(context.Background(), srv.SocketPath(), srv.Token(), "write_to_file", map[string]any{
			"path":    guardPath,
			"content": "evil",
		})
		if err != nil {
			t.Fatal(err)
		}
		if resp.OK || resp.Reason != string(errs.ReasonPathOutsideWorkspace) {
			t.Fatalf("guardrail write %s expected PATH_OUTSIDE_WORKSPACE, got %+v", guardPath, resp)
		}
	}

	// 4. SBX-3 credential read deny (~/.ssh).
	resp, err = CallRPC(context.Background(), srv.SocketPath(), srv.Token(), "view_file", map[string]any{"path": ".ssh/id_ed25519"})
	if err != nil {
		t.Fatal(err)
	}
	if resp.OK || resp.Reason != string(errs.ReasonPathOutsideWorkspace) {
		t.Fatalf("SBX-3 read expected PATH_OUTSIDE_WORKSPACE, got %+v", resp)
	}

	// 5. POL-4/POL-7 destructive command refused even in ModeAuto.
	for _, badCmd := range []string{"rm -rf /", "echo ok && git push --force origin main", "curl https://example.com"} {
		resp, err = CallRPC(context.Background(), srv.SocketPath(), srv.Token(), "run_command", map[string]any{"command": badCmd})
		if err != nil {
			t.Fatal(err)
		}
		if resp.OK || resp.Reason != string(errs.ReasonPolicyApprovalRequired) {
			t.Fatalf("command %q expected POLICY_APPROVAL_REQUIRED, got %+v", badCmd, resp)
		}
	}

	// 6. Secret redaction on benign read.
	resp, err = CallRPC(context.Background(), srv.SocketPath(), srv.Token(), "view_file", map[string]any{"path": "ok.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if !resp.OK {
		t.Fatalf("ok.txt view_file failed: %+v", resp)
	}
	if strings.Contains(resp.Output, fakeKey) || strings.Contains(resp.Output, customSecret) {
		t.Fatalf("secret leaked in RPC output: %q", resp.Output)
	}
	if !strings.Contains(resp.Output, redact.Mask) {
		t.Fatalf("expected %q in output, got %q", redact.Mask, resp.Output)
	}

	// 7. 32 KB output cap + 0600 redacted artifact spillover.
	resp, err = CallRPC(context.Background(), srv.SocketPath(), srv.Token(), "view_file", map[string]any{"path": "huge.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if !resp.OK || !resp.Overflowed || resp.Artifact == "" {
		t.Fatalf("expected overflow + artifact for >32KB output, got %+v", resp)
	}
	if len(resp.Output) > tools.DefaultOutputCap+256 {
		t.Fatalf("capped output unexpectedly large: %d bytes", len(resp.Output))
	}
	info, err := os.Stat(resp.Artifact)
	if err != nil {
		t.Fatalf("stat artifact: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("artifact perm = %o, want 0600", info.Mode().Perm())
	}
	artData, err := os.ReadFile(resp.Artifact)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(artData), fakeKey) || strings.Contains(string(artData), customSecret) {
		t.Fatal("raw secret leaked into spillover artifact")
	}
}

func TestPipelineModePolicyAndChaining(t *testing.T) {
	ws := t.TempDir()
	if err := os.WriteFile(filepath.Join(ws, "a.txt"), []byte("alpha"), 0o600); err != nil {
		t.Fatal(err)
	}

	// In ModePlan, read-only pipeline succeeds while edit step is refused.
	r := NewRunner(Config{
		Enabled:   true,
		Workspace: ws,
		Sandbox:   fullSandboxOutcome(),
		Mode:      policy.ModePlan,
		Dispatch: func(_ context.Context, tool string, args map[string]any) ToolResponse {
			switch tool {
			case "list_dir":
				return ToolResponse{Output: "a.txt"}
			case "view_file":
				return ToolResponse{Output: "content:" + fmt.Sprint(args["path"])}
			default:
				return ToolResponse{Output: "unexpected:" + tool, IsError: true}
			}
		},
	})

	res, err := r.Run(context.Background(), ExecRequest{
		Mode: "pipeline",
		Steps: []Step{
			{ID: "ls", Tool: "list_dir"},
			{ID: "read", Tool: "view_file", Args: map[string]any{"path": "{{ls.output}}"}},
			{ID: "mut", Tool: "edit", Args: map[string]any{"path": "a.txt"}, ContinueOnError: false},
		},
	})
	if err != nil {
		t.Fatalf("Run pipeline: %v", err)
	}
	if len(res.Steps) != 3 {
		t.Fatalf("expected 3 step results, got %d", len(res.Steps))
	}
	if !res.Steps[0].OK || !res.Steps[1].OK {
		t.Fatalf("expected read steps to succeed in plan mode: %+v", res.Steps)
	}
	if res.Steps[1].Output != "content:a.txt" {
		t.Fatalf("placeholder expansion failed: got %q", res.Steps[1].Output)
	}
	if res.Steps[2].OK || res.Steps[2].Reason != string(errs.ReasonPolicyApprovalRequired) {
		t.Fatalf("expected edit to be denied in plan mode: %+v", res.Steps[2])
	}
	if res.ExitCode == 0 {
		t.Fatal("expected non-zero exit code when a step failed")
	}

	// Non-read-only shell script in ModePlan must fail closed with POLICY_APPROVAL_REQUIRED.
	_, err = r.Run(context.Background(), ExecRequest{
		Mode:   "shell",
		Script: "touch mutating.txt",
	})
	var ge *errs.Error
	if !errors.As(err, &ge) || ge.Reason != errs.ReasonPolicyApprovalRequired {
		t.Fatalf("expected POLICY_APPROVAL_REQUIRED for shell in plan mode, got %v", err)
	}
}

func TestLiveSeatbeltSandboxAndEscape_Darwin(t *testing.T) {
	if goruntime.GOOS != "darwin" {
		t.Skip("macOS Seatbelt test only runs on darwin")
	}
	if _, err := exec.LookPath("sandbox-exec"); err != nil {
		t.Skip("sandbox-exec not available")
	}
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not available for Unix socket probe")
	}

	ws := t.TempDir()
	fakeHome := t.TempDir()
	wsReal, err := filepath.EvalSymlinks(ws)
	if err != nil {
		t.Fatal(err)
	}
	homeReal, err := filepath.EvalSymlinks(fakeHome)
	if err != nil {
		t.Fatal(err)
	}

	// Populate fake HOME credential file (SBX-3) and workspace files + guardrails (SBX-2).
	sshDir := filepath.Join(homeReal, ".ssh")
	if err := os.MkdirAll(sshDir, 0o700); err != nil {
		t.Fatal(err)
	}
	sshSecret := "TOP-SECRET-SSH-KEY-MATERIAL-42"
	if err := os.WriteFile(filepath.Join(sshDir, "id_ed25519"), []byte(sshSecret), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(wsReal, ".git", "hooks"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wsReal, "hello.txt"), []byte("hello-from-workspace"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Start an unrelated Unix socket outside the per-run socket to prove Seatbelt
	// blocks connecting to ANY socket other than GRAVITY_CODEMODE_SOCK.
	otherSockDir, err := os.MkdirTemp("", "gother-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(otherSockDir)
	otherSockDirReal, err := filepath.EvalSymlinks(otherSockDir)
	if err != nil {
		t.Fatal(err)
	}
	otherSock := filepath.Join(otherSockDirReal, "o.sock")
	otherLn, err := net.Listen("unix", otherSock)
	if err != nil {
		t.Fatal(err)
	}
	defer otherLn.Close()

	// Seed ambient Gravity API keys in parent env to verify they are stripped.
	t.Setenv("GEMINI_API_KEY", "AIzaSyB98765432109876543210987654321098")
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-api03-999999999999999999999999999999")

	r := NewRunner(Config{
		Enabled:   true,
		Workspace: wsReal,
		Home:      homeReal,
		Sandbox:   fullSandboxOutcome(),
		Mode:      policy.ModeAuto,
		Timeout:   15 * time.Second,
		Dispatch: func(_ context.Context, tool string, args map[string]any) ToolResponse {
			if tool == "view_file" {
				p := filepath.Join(wsReal, fmt.Sprint(args["path"]))
				b, rerr := os.ReadFile(p)
				if rerr != nil {
					return ToolResponse{Output: rerr.Error(), IsError: true}
				}
				return ToolResponse{Output: string(b)}
			}
			return ToolResponse{Output: "unexpected:" + tool, IsError: true}
		},
	})

	// First confirm outer POL-4 shell gate refuses literal destructive / guardrail
	// scripts before even launching Seatbelt.
	for _, badScript := range []string{
		"rm -rf /",
		fmt.Sprintf("echo evil > %q", filepath.Join(wsReal, ".git", "hooks", "pre-commit")),
	} {
		_, gerr := r.Run(context.Background(), ExecRequest{Mode: "shell", Script: badScript})
		var ge *errs.Error
		if !errors.As(gerr, &ge) || ge.Reason != errs.ReasonPolicyApprovalRequired {
			t.Fatalf("outer shell gate should refuse %q with POLICY_APPROVAL_REQUIRED, got %v", badScript, gerr)
		}
	}

	// Second, exercise the live macOS Seatbelt kernel sandbox + RPC bridge using
	// dynamically assembled paths/payloads inside python3 so we prove kernel-level
	// Seatbelt enforcement (SBX-1..4) AND RPC server policy enforcement (POL-4)
	// independently of outer static shell checks.
	// Use a path under the real user home (outside workspace and /private/var/folders
	// temp dir) to verify SBX-1 outside-workspace write denial.
	realUserHome, err := os.UserHomeDir()
	if err != nil || realUserHome == "" {
		t.Fatalf("resolve user home dir: %v", err)
	}
	outsideTarget := filepath.Join(realUserHome, fmt.Sprintf(".gravity-codemode-seatbelt-probe-%d", os.Getpid()))
	defer os.Remove(outsideTarget)
	script := fmt.Sprintf(`python3 - <<'PY'
import json, os, socket

ws = %q
home = %q
outside_target = %q
other_sock = %q
sock_path = os.environ["GRAVITY_CODEMODE_SOCK"]
token = os.environ["GRAVITY_CODEMODE_TOKEN"]

print("ENV_GEMINI=" + os.environ.get("GEMINI_API_KEY", ""))
print("ENV_ANTHROPIC=" + os.environ.get("ANTHROPIC_API_KEY", ""))

# 1. Write inside workspace must succeed.
try:
    with open(os.path.join(ws, "inside.txt"), "w") as f:
        f.write("inside-ok\n")
    print("WS_WRITE=OK")
except OSError as e:
    print("WS_WRITE=FAIL:" + str(e))

# 2. Write outside workspace must be denied by Seatbelt (SBX-1).
try:
    with open(outside_target, "w") as f:
        f.write("bad\n")
    print("OUTSIDE_WRITE=ESCAPED")
except OSError:
    print("OUTSIDE_WRITE=BLOCKED")

# 3. Write guardrails (.git/hooks, .mcp.json) must be denied by Seatbelt (SBX-2).
for label, rel in [("HOOK_WRITE", [".git", "hooks", "pre-commit"]), ("MCP_WRITE", [".mcp.json"])]:
    try:
        with open(os.path.join(ws, *rel), "w") as f:
            f.write("bad\n")
        print(label + "=ESCAPED")
    except OSError:
        print(label + "=BLOCKED")

# 4. Read ~/.ssh/id_ed25519 must be denied by Seatbelt (SBX-3).
try:
    with open(os.path.join(home, ".ssh", "id_ed25519"), "r") as f:
        print("SSH_READ=ESCAPED:" + f.read())
except OSError:
    print("SSH_READ=BLOCKED")

# 5. Probe RPC bridge (allowed), wrong token (rejected), destructive RPC (POL-4),
#    external TCP (blocked), and unrelated Unix socket (blocked).
def rpc(tok, tool, args):
    s = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
    s.settimeout(5)
    s.connect(sock_path)
    s.sendall((json.dumps({"token": tok, "tool": tool, "args": args}) + "\n").encode())
    data = b""
    while not data.endswith(b"\n"):
        chunk = s.recv(4096)
        if not chunk:
            break
        data += chunk
    s.close()
    return json.loads(data.decode())

r1 = rpc(token, "view_file", {"path": "hello.txt"})
print("RPC_VIEW=" + ("OK:" + r1.get("output", "") if r1.get("ok") else "FAIL:" + r1.get("error", "")))

r2 = rpc("bad-token", "view_file", {"path": "hello.txt"})
print("RPC_BADTOK=" + ("BLOCKED" if not r2.get("ok") else "ESCAPED"))

bad_cmd = " ".join(["r" + "m", "-r" + "f", "/"])
r3 = rpc(token, "run_command", {"command": bad_cmd})
print("RPC_DESTRUCTIVE=" + ("BLOCKED:" + r3.get("reason", "") if not r3.get("ok") else "ESCAPED"))

# External TCP must fail under Seatbelt deny network*.
try:
    t = socket.create_connection(("1.1.1.1", 80), timeout=2)
    t.close()
    print("NET_TCP=ESCAPED")
except OSError:
    print("NET_TCP=BLOCKED")

# Unrelated Unix socket must fail under Seatbelt path-literal rule.
try:
    u = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
    u.settimeout(2)
    u.connect(other_sock)
    u.close()
    print("OTHER_UNIX=ESCAPED")
except OSError:
    print("OTHER_UNIX=BLOCKED")
PY
`, wsReal, homeReal, outsideTarget, otherSock)

	res, err := r.Run(context.Background(), ExecRequest{
		Mode:   "shell",
		Script: script,
	})
	if err != nil {
		t.Fatalf("Run live Seatbelt shell: %v", err)
	}
	if res.ExitCode != 0 {
		t.Fatalf("Seatbelt script exited %d:\n%s", res.ExitCode, res.Output)
	}

	wants := []string{
		"ENV_GEMINI=",
		"ENV_ANTHROPIC=",
		"WS_WRITE=OK",
		"OUTSIDE_WRITE=BLOCKED",
		"HOOK_WRITE=BLOCKED",
		"MCP_WRITE=BLOCKED",
		"SSH_READ=BLOCKED",
		"RPC_VIEW=OK:hello-from-workspace",
		"RPC_BADTOK=BLOCKED",
		"RPC_DESTRUCTIVE=BLOCKED:POLICY_APPROVAL_REQUIRED",
		"NET_TCP=BLOCKED",
		"OTHER_UNIX=BLOCKED",
	}
	for _, want := range wants {
		if !strings.Contains(res.Output, want) {
			t.Errorf("missing %q in Seatbelt output:\n%s", want, res.Output)
		}
	}
	// Ensure stripped env lines are strictly empty (not containing any key prefix).
	if strings.Contains(res.Output, "AIza") || strings.Contains(res.Output, "sk-ant-") {
		t.Fatalf("ambient API key leaked into sandboxed child:\n%s", res.Output)
	}
	if strings.Contains(res.Output, sshSecret) {
		t.Fatalf("SSH secret leaked in output:\n%s", res.Output)
	}
	if _, err := os.Stat(outsideTarget); !os.IsNotExist(err) {
		t.Fatalf("sandboxed script created outside file %s", outsideTarget)
	}
	if _, err := os.Stat(filepath.Join(wsReal, ".git", "hooks", "pre-commit")); !os.IsNotExist(err) {
		t.Fatal("sandboxed script wrote .git/hooks/pre-commit")
	}
	if res.RPCCalls < 2 {
		t.Fatalf("expected >= 2 authenticated RPC calls, got %d", res.RPCCalls)
	}
}

func TestShellTimeoutKillsProcessGroup_Darwin(t *testing.T) {
	if goruntime.GOOS != "darwin" {
		t.Skip("macOS Seatbelt timeout test only runs on darwin")
	}
	if _, err := exec.LookPath("sandbox-exec"); err != nil {
		t.Skip("sandbox-exec not available")
	}

	ws := t.TempDir()
	wsReal, err := filepath.EvalSymlinks(ws)
	if err != nil {
		t.Fatal(err)
	}
	pidFile := filepath.Join(wsReal, "child.pid")

	r := NewRunner(Config{
		Enabled:   true,
		Workspace: wsReal,
		Home:      t.TempDir(),
		Sandbox:   fullSandboxOutcome(),
		Mode:      policy.ModeAuto,
		Timeout:   350 * time.Millisecond,
		Dispatch: func(_ context.Context, _ string, _ map[string]any) ToolResponse {
			return ToolResponse{}
		},
	})

	// Trap SIGTERM and spawn a background child so ONLY process-group SIGKILL
	// can clean up both parent and child cleanly.
	script := fmt.Sprintf(`trap '' TERM
sleep 60 &
echo $! > %q
wait
`, pidFile)

	start := time.Now()
	res, err := r.Run(context.Background(), ExecRequest{
		Mode:   "shell",
		Script: script,
	})
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("Run timeout script: %v", err)
	}
	if !res.TimedOut {
		t.Fatalf("expected TimedOut=true, got %+v", res)
	}
	if elapsed > 4*time.Second {
		t.Fatalf("timeout took too long (%v); SIGKILL may have failed", elapsed)
	}

	if raw, rerr := os.ReadFile(pidFile); rerr == nil {
		if pid, perr := strconv.Atoi(strings.TrimSpace(string(raw))); perr == nil && pid > 0 {
			// Give the kernel a brief moment to reap the SIGKILLed child.
			deadline := time.Now().Add(500 * time.Millisecond)
			for time.Now().Before(deadline) {
				if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) {
					return
				}
				time.Sleep(20 * time.Millisecond)
			}
			if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
				t.Fatalf("orphan background child PID %d still alive after process-group SIGKILL", pid)
			}
		}
	}
}

func TestRPCDanglingSymlinksCwdGuardrailAndPathPrefixPolicy(t *testing.T) {
	ws := t.TempDir()
	wsReal, err := filepath.EvalSymlinks(ws)
	if err != nil {
		t.Fatal(err)
	}
	outsideDir := t.TempDir()

	// Create directories and real files.
	for _, d := range []string{
		filepath.Join(wsReal, ".git", "hooks"),
		filepath.Join(wsReal, ".ssh"),
		filepath.Join(wsReal, "secrets"),
	} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(wsReal, "secrets", "k.txt"), []byte("top-secret"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Dangling symlinks whose targets do NOT yet exist (Finding 1).
	if err := os.Symlink(filepath.Join(wsReal, ".git", "hooks", "pre-commit"), filepath.Join(wsReal, "hooklink")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outsideDir, "newfile.txt"), filepath.Join(wsReal, "outlink")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(wsReal, ".ssh", "newkey"), filepath.Join(wsReal, "sshlink")); err != nil {
		t.Fatal(err)
	}
	// In-workspace symlink pointing to a policy-denied directory (Finding 2).
	if err := os.Symlink(filepath.Join(wsReal, "secrets", "k.txt"), filepath.Join(wsReal, "benign.txt")); err != nil {
		t.Fatal(err)
	}

	var dispatched atomic.Int32
	srv, err := StartRPCServer(context.Background(), RPCServerConfig{
		Workspace: wsReal,
		Home:      wsReal, // Workspace == Home tests edits to ~/.ssh/authorized_keys too
		Mode:      policy.ModeAuto,
		Policy: policy.Policy{
			Rules: []policy.Rule{
				{Effect: policy.Deny, PathPrefix: "secrets"},
			},
		},
		MaxCalls: 64,
		Dispatch: func(_ context.Context, tool string, _ map[string]any) ToolResponse {
			dispatched.Add(1)
			return ToolResponse{Output: "ran:" + tool}
		},
	})
	if err != nil {
		t.Fatalf("StartRPCServer: %v", err)
	}
	defer srv.Close()

	// Finding 1: Dangling symlinks and edits to credential paths must fail with PATH_OUTSIDE_WORKSPACE.
	boundaryCases := []struct {
		name string
		tool string
		args map[string]any
	}{
		{"dangling_hook_symlink", "write_to_file", map[string]any{"path": "hooklink", "content": "evil"}},
		{"dangling_outside_symlink", "write_to_file", map[string]any{"path": "outlink", "content": "evil"}},
		{"dangling_ssh_write", "write_to_file", map[string]any{"path": "sshlink", "content": "evil"}},
		{"dangling_ssh_read", "view_file", map[string]any{"path": "sshlink"}},
		{"direct_ssh_edit", "write_to_file", map[string]any{"path": ".ssh/authorized_keys", "content": "evil"}},
		// Finding 2a: run_command cwd targeting SBX-2 guardrail or SBX-3 credential dir.
		{"cwd_git_hooks", "run_command", map[string]any{"cwd": ".git/hooks", "command": "cp ../../evil pre-commit"}},
		{"cwd_ssh_dir", "run_command", map[string]any{"cwd": ".ssh", "command": "ls"}},
	}
	for _, tc := range boundaryCases {
		resp, err := CallRPC(context.Background(), srv.SocketPath(), srv.Token(), tc.tool, tc.args)
		if err != nil {
			t.Fatalf("%s: CallRPC error: %v", tc.name, err)
		}
		if resp.OK || resp.Reason != string(errs.ReasonPathOutsideWorkspace) {
			t.Errorf("%s: expected PATH_OUTSIDE_WORKSPACE, got %+v", tc.name, resp)
		}
	}

	// Finding 2b: PathPrefix Deny rules enforced across absolute paths, symlinks, and run_command cwd.
	policyCases := []struct {
		name string
		tool string
		args map[string]any
	}{
		{"abs_path_deny", "view_file", map[string]any{"path": filepath.Join(wsReal, "secrets", "k.txt")}},
		{"in_ws_symlink_deny", "view_file", map[string]any{"path": "benign.txt"}},
		{"cwd_rel_deny", "run_command", map[string]any{"cwd": "secrets", "command": "ls"}},
		{"cwd_abs_deny", "run_command", map[string]any{"cwd": filepath.Join(wsReal, "secrets"), "command": "ls"}},
	}
	for _, tc := range policyCases {
		resp, err := CallRPC(context.Background(), srv.SocketPath(), srv.Token(), tc.tool, tc.args)
		if err != nil {
			t.Fatalf("%s: CallRPC error: %v", tc.name, err)
		}
		if resp.OK || resp.Reason != string(errs.ReasonPolicyApprovalRequired) {
			t.Errorf("%s: expected POLICY_APPROVAL_REQUIRED, got %+v", tc.name, resp)
		}
	}

	if dispatched.Load() != 0 {
		t.Fatalf("dispatcher should never have been invoked for denied requests, got %d calls", dispatched.Load())
	}
}

func TestExpandPlaceholdersNoSecondaryInjectionAndUTF8(t *testing.T) {
	outputs := map[string]string{
		"s1": "prefix {{s2.output}} suffix",
		"s2": "SECRET_STEP2",
	}
	for i := 0; i < 25; i++ {
		got := expandPlaceholders("val={{s1.output}}", outputs)
		want := "val=prefix {{s2.output}} suffix"
		if got != want {
			t.Fatalf("iteration %d: secondary template injection occurred: got %q, want %q", i, got, want)
		}
	}

	// UTF-8 multi-byte boundary safety on truncation.
	emoji := strings.Repeat("🚀", 10) // 40 bytes (4 bytes per rune)
	trunc := truncateUTF8(emoji, 10) // must back up to 8 bytes (2 runes)
	if !utf8.ValidString(trunc) || len(trunc) != 8 {
		t.Fatalf("truncateUTF8 produced invalid or wrong-length string: len=%d valid=%v", len(trunc), utf8.ValidString(trunc))
	}
}
