package codemode

import (
	"bufio"
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fledgeling-co/gravity/internal/errs"
	"github.com/fledgeling-co/gravity/internal/policy"
)

func startTestRPCServer(t *testing.T, ctx context.Context, cfg RPCServerConfig) *RPCServer {
	t.Helper()
	if cfg.Workspace == "" {
		cfg.Workspace = t.TempDir()
	}
	if cfg.Mode == "" {
		cfg.Mode = policy.ModeAuto
	}
	srv, err := StartRPCServer(ctx, cfg)
	if err != nil {
		t.Fatalf("StartRPCServer: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	return srv
}

// b3-013: nested run_command with background=true is refused before policy
// and dispatch, so no detached process can outlive Code Mode.
func TestRPCRejectsNestedBackgroundCommand(t *testing.T) {
	var dispatched atomic.Int64
	srv := startTestRPCServer(t, context.Background(), RPCServerConfig{
		Dispatch: func(_ context.Context, tool string, _ map[string]any) ToolResponse {
			dispatched.Add(1)
			return ToolResponse{Output: "ran:" + tool}
		},
	})
	resp, err := CallRPC(context.Background(), srv.SocketPath(), srv.Token(), "run_command", map[string]any{
		"command":    "echo hi",
		"background": true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.OK || !resp.IsError || resp.Reason != string(errs.ReasonPolicyApprovalRequired) ||
		resp.Error != "background commands are not permitted in code mode" {
		t.Fatalf("background run_command not refused: %+v", resp)
	}
	if n := dispatched.Load(); n != 0 {
		t.Fatalf("background run_command reached Dispatch %d times", n)
	}

	// The same command in the foreground is still dispatched.
	resp, err = CallRPC(context.Background(), srv.SocketPath(), srv.Token(), "run_command", map[string]any{
		"command":    "echo hi",
		"background": false,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !resp.OK || resp.Output != "ran:run_command" || dispatched.Load() != 1 {
		t.Fatalf("foreground run_command = %+v (dispatched %d)", resp, dispatched.Load())
	}
}

// b3-003: the reviewer attached to the parent ctx is consulted for nested
// run_command after the policy gate and before Dispatch; a refusal never
// reaches Dispatch.
func TestRPCNestedRunCommandConsultsCtxReviewer(t *testing.T) {
	var (
		mu       sync.Mutex
		reviewed []string
	)
	reviewer := func(_ context.Context, command string) error {
		mu.Lock()
		reviewed = append(reviewed, command)
		mu.Unlock()
		if strings.Contains(command, "deploy") {
			return errors.New("crosses the sandbox to production")
		}
		return nil
	}
	var dispatched []string
	var dmu sync.Mutex
	ctx := WithCommandReviewer(context.Background(), reviewer)
	srv := startTestRPCServer(t, ctx, RPCServerConfig{
		Policy: policy.Policy{Rules: []policy.Rule{{Effect: policy.Deny, Tool: "run_command", CommandPrefix: "curl"}}},
		Dispatch: func(_ context.Context, tool string, args map[string]any) ToolResponse {
			if tool != "run_command" {
				return ToolResponse{Output: "ran:" + tool}
			}
			cmd, _ := args["command"].(string)
			dmu.Lock()
			dispatched = append(dispatched, cmd)
			dmu.Unlock()
			return ToolResponse{Output: "ok"}
		},
	})

	resp, err := CallRPC(context.Background(), srv.SocketPath(), srv.Token(), "run_command", map[string]any{"command": "make deploy"})
	if err != nil {
		t.Fatal(err)
	}
	if resp.OK || !resp.IsError || resp.Reason != string(errs.ReasonPolicyApprovalRequired) ||
		resp.Error != "auto-mode reviewer refused: crosses the sandbox to production" {
		t.Fatalf("reviewer refusal not surfaced: %+v", resp)
	}

	resp, err = CallRPC(context.Background(), srv.SocketPath(), srv.Token(), "run_command", map[string]any{"command": "echo fine"})
	if err != nil {
		t.Fatal(err)
	}
	if !resp.OK {
		t.Fatalf("reviewer-approved command refused: %+v", resp)
	}

	// A policy denial short-circuits before the reviewer is consulted.
	resp, err = CallRPC(context.Background(), srv.SocketPath(), srv.Token(), "run_command", map[string]any{"command": "curl https://example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if resp.OK {
		t.Fatalf("policy-denied command dispatched: %+v", resp)
	}

	// Non-command tools are not sent to the command reviewer.
	if _, err := CallRPC(context.Background(), srv.SocketPath(), srv.Token(), "list_dir", nil); err != nil {
		t.Fatal(err)
	}

	mu.Lock()
	gotReviewed := append([]string(nil), reviewed...)
	mu.Unlock()
	if strings.Join(gotReviewed, "|") != "make deploy|echo fine" {
		t.Errorf("reviewer saw %q, want only the two policy-allowed commands", gotReviewed)
	}
	dmu.Lock()
	defer dmu.Unlock()
	if strings.Join(dispatched, "|") != "echo fine" {
		t.Errorf("dispatched commands = %q, want only the approved one", dispatched)
	}
}

// b3-003: RPCServerConfig.Reviewer takes precedence over the ctx reviewer.
func TestRPCConfigReviewerOverridesCtx(t *testing.T) {
	ctx := WithCommandReviewer(context.Background(), func(context.Context, string) error { return errors.New("ctx reviewer") })
	srv := startTestRPCServer(t, ctx, RPCServerConfig{
		Reviewer: func(context.Context, string) error { return errors.New("config reviewer") },
		Dispatch: func(context.Context, string, map[string]any) ToolResponse { return ToolResponse{Output: "ok"} },
	})
	resp, err := CallRPC(context.Background(), srv.SocketPath(), srv.Token(), "run_command", map[string]any{"command": "echo hi"})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Error != "auto-mode reviewer refused: config reviewer" {
		t.Fatalf("config reviewer not preferred: %+v", resp)
	}
}

func TestCommandReviewerContextHelpers(t *testing.T) {
	base := context.Background()
	if CommandReviewerFrom(base) != nil {
		t.Fatal("empty ctx should carry no reviewer")
	}
	if WithCommandReviewer(base, nil) != base {
		t.Fatal("attaching a nil reviewer should return ctx unchanged")
	}
	called := false
	ctx := WithCommandReviewer(base, func(context.Context, string) error { called = true; return nil })
	child, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	r := CommandReviewerFrom(child)
	if r == nil {
		t.Fatal("reviewer lost through a derived ctx")
	}
	_ = r(child, "x")
	if !called {
		t.Fatal("retrieved reviewer is not the attached one")
	}
}

// b3-003: pipeline run_command steps flow through the RPC bridge, so the
// reviewer attached to Runner.Run's ctx refuses them before Dispatch.
func TestPipelineRunCommandStepConsultsCtxReviewer(t *testing.T) {
	var dispatched atomic.Int64
	r := NewRunner(Config{
		Enabled:   true,
		Workspace: t.TempDir(),
		Sandbox:   fullSandboxOutcome(),
		Mode:      policy.ModeAuto,
		Dispatch: func(context.Context, string, map[string]any) ToolResponse {
			dispatched.Add(1)
			return ToolResponse{Output: "ran"}
		},
	})
	ctx := WithCommandReviewer(context.Background(), func(_ context.Context, cmd string) error {
		if strings.HasPrefix(cmd, "git push") {
			return errors.New("pushes to a remote")
		}
		return nil
	})
	res, err := r.Run(ctx, ExecRequest{
		Mode: "pipeline",
		Steps: []Step{
			{ID: "ok", Tool: "run_command", Args: map[string]any{"command": "echo safe"}},
			{ID: "push", Tool: "run_command", Args: map[string]any{"command": "git push origin feature"}},
		},
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(res.Steps) != 2 || !res.Steps[0].OK {
		t.Fatalf("unexpected steps: %+v", res.Steps)
	}
	if res.Steps[1].OK || res.Steps[1].Reason != string(errs.ReasonPolicyApprovalRequired) ||
		res.Steps[1].Error != "auto-mode reviewer refused: pushes to a remote" {
		t.Fatalf("reviewer did not refuse the pipeline step: %+v", res.Steps[1])
	}
	if dispatched.Load() != 1 || res.ExitCode == 0 {
		t.Fatalf("dispatched=%d exit=%d; the refused step must not dispatch", dispatched.Load(), res.ExitCode)
	}
}

// b3-014: Close closes idle client connections instead of waiting out the
// per-connection read grace.
func TestRPCCloseClosesIdleConnections(t *testing.T) {
	srv, err := StartRPCServer(context.Background(), RPCServerConfig{
		Workspace: t.TempDir(),
		Mode:      policy.ModeAuto,
		Dispatch:  func(context.Context, string, map[string]any) ToolResponse { return ToolResponse{} },
	})
	if err != nil {
		t.Fatal(err)
	}
	conn, err := net.Dial("unix", srv.SocketPath())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	waitForConns(t, srv, 1)

	done := make(chan error, 1)
	start := time.Now()
	go func() { done <- srv.Close() }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Close blocked on an idle client connection")
	}
	if el := time.Since(start); el > 2*time.Second {
		t.Errorf("Close took %v with an idle client", el)
	}
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := conn.Read(make([]byte, 1)); err == nil {
		t.Error("server side of the idle connection was not closed")
	}
	if _, err := os.Stat(srv.SocketDir()); !os.IsNotExist(err) {
		t.Errorf("socket dir survived Close: %v", err)
	}
}

// b3-014: at most maxConcurrentRPCConns connections are served at once;
// further clients wait until a slot frees and are then served.
func TestRPCConcurrentConnectionCap(t *testing.T) {
	srv := startTestRPCServer(t, context.Background(), RPCServerConfig{
		Dispatch: func(_ context.Context, tool string, _ map[string]any) ToolResponse {
			return ToolResponse{Output: "ran:" + tool}
		},
	})
	var idle []net.Conn
	for i := 0; i < maxConcurrentRPCConns+4; i++ {
		c, err := net.Dial("unix", srv.SocketPath())
		if err != nil {
			t.Fatalf("dial %d: %v", i, err)
		}
		idle = append(idle, c)
	}
	waitForConns(t, srv, maxConcurrentRPCConns)
	time.Sleep(150 * time.Millisecond)
	srv.connMu.Lock()
	served := len(srv.conns)
	srv.connMu.Unlock()
	if served != maxConcurrentRPCConns {
		t.Fatalf("serving %d connections, want cap %d", served, maxConcurrentRPCConns)
	}
	for _, c := range idle {
		_ = c.Close()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	resp, err := CallRPC(ctx, srv.SocketPath(), srv.Token(), "list_dir", nil)
	if err != nil || !resp.OK {
		t.Fatalf("call after freeing slots: %+v, %v", resp, err)
	}
}

// b3-014: CallRPC refuses an unbounded response line instead of buffering it.
func TestCallRPCBoundsResponseLine(t *testing.T) {
	dir, err := os.MkdirTemp("", "gcmt-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "r.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		_, _ = bufio.NewReader(c).ReadString('\n')
		chunk := []byte(strings.Repeat("x", 64<<10))
		for i := 0; i < (maxRPCRequestLineBytes/len(chunk))+4; i++ {
			if _, err := c.Write(chunk); err != nil {
				return
			}
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err = CallRPC(ctx, sock, "tok", "list_dir", nil)
	if err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("CallRPC err = %v, want a size-limit error", err)
	}
}

func waitForConns(t *testing.T, srv *RPCServer, n int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		srv.connMu.Lock()
		got := len(srv.conns)
		srv.connMu.Unlock()
		if got >= n {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("server tracked %d connections, want %d", got, n)
		}
		time.Sleep(5 * time.Millisecond)
	}
}
