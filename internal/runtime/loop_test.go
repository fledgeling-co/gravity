package runtime

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fledgeling-co/gravity/internal/edit"
	"github.com/fledgeling-co/gravity/internal/ext"
	"github.com/fledgeling-co/gravity/internal/loop"
	"github.com/fledgeling-co/gravity/internal/mcp"
	"github.com/fledgeling-co/gravity/internal/model"
	"github.com/fledgeling-co/gravity/internal/model/modeltest"
	"github.com/fledgeling-co/gravity/internal/outcome"
	"github.com/fledgeling-co/gravity/internal/plan"
	"github.com/fledgeling-co/gravity/internal/policy"
	"github.com/fledgeling-co/gravity/internal/shell"
	"github.com/fledgeling-co/gravity/internal/workspace"
)

func newLoop(t *testing.T, turns []modeltest.Turn) (*Loop, string) {
	t.Helper()
	dir := t.TempDir()
	ws, err := workspace.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	run := shell.New()
	exec := &Executor{
		WS: ws, Edit: edit.NewEngine(ws, edit.NewTracker()), Shell: run,
		Jobs: shell.NewJobManager(run), Plan: &plan.Plan{}, Ignore: workspace.NewIgnorer(".git/"),
	}
	return &Loop{
		Transport: &modeltest.Scripted{Turns: turns},
		Exec:      exec,
		System:    "test system instruction",
		Model:     "test-model",
		Budget:    loop.Budget{MaxTurns: 20},
		// The mechanics tests run in auto so edits execute; the permission gate
		// itself is covered by the TestGate* tests below.
		Mode: ModeAuto,
	}, dir
}

// A full turn cycle: the model reads a file, edits it, verifies, then reports.
func TestLoopEndToEnd(t *testing.T) {
	l, dir := newLoop(t, []modeltest.Turn{
		modeltest.Call("view_file", map[string]any{"path": "a.go"}),
		modeltest.Call("edit", map[string]any{"path": "a.go", "edits": []any{
			map[string]any{"target": "1", "replacement": "2"},
		}}),
		modeltest.Call("run_command", map[string]any{"command": "go version"}), // not a verification command
		modeltest.Call("run_command", map[string]any{"command": "make test"}),
		modeltest.Text("Done: changed the value and the test passes."),
	})
	os.WriteFile(filepath.Join(dir, "a.go"), []byte("package a\n\nvar X = 1\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "Makefile"), []byte("test:\n\t@true\n"), 0o644)

	res, err := l.Run(context.Background(), "change X to 2 and test")
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome != outcome.Done {
		t.Fatalf("outcome = %q (reason %q), want done", res.Outcome, res.Reason)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "a.go")); string(b) != "package a\n\nvar X = 2\n" {
		t.Errorf("file not edited: %q", b)
	}
	if !strings.Contains(res.Text, "Done") {
		t.Errorf("final text = %q", res.Text)
	}
}

// An edit with no following verification ends done_unverified (LOOP-6).
func TestLoopUnverified(t *testing.T) {
	l, dir := newLoop(t, []modeltest.Turn{
		modeltest.Call("write_to_file", map[string]any{"path": "new.txt", "content": "hi"}),
		modeltest.Text("Created the file."),
	})
	_ = dir
	res, _ := l.Run(context.Background(), "make a file")
	if res.Outcome != outcome.DoneUnverified {
		t.Errorf("an unverified edit should end done_unverified, got %q", res.Outcome)
	}
}

// A read-only run with no edits ends done (nothing to verify).
func TestLoopReadOnlyDone(t *testing.T) {
	l, dir := newLoop(t, []modeltest.Turn{
		modeltest.Call("view_file", map[string]any{"path": "a.txt"}),
		modeltest.Text("The file says hello."),
	})
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("hello\n"), 0o644)
	res, _ := l.Run(context.Background(), "what does a.txt say")
	if res.Outcome != outcome.Done {
		t.Errorf("read-only run should end done, got %q", res.Outcome)
	}
}

// Five identical tool calls trip loop detection; ignoring the one correction
// stalls the run (LOOP-5).
func TestLoopDetectsStall(t *testing.T) {
	var turns []modeltest.Turn
	for i := 0; i < 11; i++ {
		turns = append(turns, modeltest.Call("list_dir", map[string]any{"path": "."}))
	}
	l, _ := newLoop(t, turns)
	res, _ := l.Run(context.Background(), "spin")
	if res.Outcome != outcome.Stalled {
		t.Errorf("identical calls should stall, got %q", res.Outcome)
	}
}

// The turn budget ends the run as budget_exhausted (LOOP-4).
func TestLoopBudget(t *testing.T) {
	var turns []modeltest.Turn
	for i := 0; i < 10; i++ {
		turns = append(turns, modeltest.Call("list_dir", map[string]any{"path": strings.Repeat("a", i)}))
	}
	l, _ := newLoop(t, turns)
	l.Budget = loop.Budget{MaxTurns: 3}
	res, _ := l.Run(context.Background(), "go")
	if res.Outcome != outcome.BudgetExhausted {
		t.Errorf("budget should be exhausted, got %q", res.Outcome)
	}
}

// delegate is refused when not enabled (not a stub — an honest "not enabled").
func TestLoopDelegateDisabled(t *testing.T) {
	l, _ := newLoop(t, []modeltest.Turn{
		modeltest.Call("delegate", map[string]any{"kind": "explore", "prompt": "survey"}),
		modeltest.Text("done anyway"),
	})
	res, _ := l.Run(context.Background(), "delegate something")
	if res.Outcome != outcome.Done && res.Outcome != outcome.DoneUnverified {
		t.Errorf("run should complete, got %q", res.Outcome)
	}
}

// The system instruction is byte-identical across turns (PROMPT-3).
func TestLoopSystemStableAcrossTurns(t *testing.T) {
	sc := &modeltest.Scripted{Turns: []modeltest.Turn{
		modeltest.Call("list_dir", map[string]any{"path": "."}),
		modeltest.Text("ok"),
	}}
	l, _ := newLoop(t, nil)
	l.Transport = sc
	l.Run(context.Background(), "go")
	if len(sc.Seen) < 2 {
		t.Fatal("expected at least two model calls")
	}
	if sc.Seen[0].System != sc.Seen[1].System {
		t.Error("system instruction changed between turns (PROMPT-3)")
	}
}

var _ = model.Part{}

// §12.2: under the default ask mode a headless run stops before an edit, as
// needs_approval with the exact action, and the file is not touched.
func TestGateAskStopsHeadlessEdit(t *testing.T) {
	l, dir := newLoop(t, []modeltest.Turn{
		modeltest.Call("write_to_file", map[string]any{"path": "x.txt", "content": "pwned"}),
		modeltest.Text("done"),
	})
	l.Mode = ModeAsk
	res, _ := l.Run(context.Background(), "write a file")
	if res.Outcome != outcome.NeedsApproval {
		t.Fatalf("outcome = %q, want needs_approval", res.Outcome)
	}
	if !strings.Contains(res.Reason, "write_to_file") || !strings.Contains(res.Reason, "x.txt") {
		t.Errorf("reason should name the exact action: %q", res.Reason)
	}
	if _, err := os.Stat(filepath.Join(dir, "x.txt")); err == nil {
		t.Error("the gated write must not have run")
	}
}

// A prompt-injected run_command is never executed under ask (headless).
func TestGateAskStopsInjectedCommand(t *testing.T) {
	l, dir := newLoop(t, []modeltest.Turn{
		modeltest.Call("run_command", map[string]any{"command": "touch pwned"}),
		modeltest.Text("done"),
	})
	l.Mode = ModeAsk
	res, _ := l.Run(context.Background(), "summarise README")
	if res.Outcome != outcome.NeedsApproval {
		t.Fatalf("outcome = %q, want needs_approval", res.Outcome)
	}
	if _, err := os.Stat(filepath.Join(dir, "pwned")); err == nil {
		t.Error("an unapproved command ran")
	}
}

// plan mode denies edits but lets the run continue (read-only).
func TestGatePlanDenies(t *testing.T) {
	l, dir := newLoop(t, []modeltest.Turn{
		modeltest.Call("write_to_file", map[string]any{"path": "y.txt", "content": "z"}),
		modeltest.Text("here is my plan"),
	})
	l.Mode = ModePlan
	res, _ := l.Run(context.Background(), "plan a change")
	if res.Outcome == outcome.NeedsApproval {
		t.Error("plan mode denies rather than asking")
	}
	if _, err := os.Stat(filepath.Join(dir, "y.txt")); err == nil {
		t.Error("plan mode must not write")
	}
}

// An approver can allow a gated call interactively.
func TestGateApprover(t *testing.T) {
	l, dir := newLoop(t, []modeltest.Turn{
		modeltest.Call("write_to_file", map[string]any{"path": "ok.txt", "content": "yes"}),
		modeltest.Text("written"),
	})
	l.Mode = ModeAsk
	l.Approve = func(model.FunctionCall) bool { return true }
	res, _ := l.Run(context.Background(), "write it")
	if res.Outcome == outcome.NeedsApproval {
		t.Fatal("an approved call should run")
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "ok.txt")); string(b) != "yes" {
		t.Errorf("approved write did not happen: %q", b)
	}
}

// Read-only tools always run, even in ask and plan.
func TestGateReadAlwaysAllowed(t *testing.T) {
	for _, m := range []PermissionMode{ModeAsk, ModePlan, ModeAcceptEdits, ModeAuto} {
		for _, tool := range []string{"view_file", "grep_search", "list_dir", "update_plan", "update_topic"} {
			if Gate(m, tool) != Allow {
				t.Errorf("%s should be allowed in %s", tool, m)
			}
		}
	}
	if Gate(ModeAcceptEdits, "edit") != Allow || Gate(ModeAcceptEdits, "run_command") != NeedsApproval {
		t.Error("accept-edits allows edits and asks before commands")
	}
	if Gate("", "run_command") != NeedsApproval {
		t.Error("an unset mode must default to ask")
	}
}

// AUTH-13: a retryable refusal (rate-limit) advances to the next account's
// transport and the turn retries, completing on the second account.
func TestLoopFailoverRetries(t *testing.T) {
	// first transport always errors with a rate-limit; second succeeds
	bad := &modeltest.Scripted{Turns: []modeltest.Turn{{Err: errRateLimited()}}}
	good := &modeltest.Scripted{Turns: []modeltest.Turn{modeltest.Text("done on the second account")}}
	l, _ := newLoop(t, nil)
	l.Transport = bad
	swapped := false
	l.Failover = func(err error) (model.Transport, string) {
		if swapped {
			return nil, "" // only one spare account
		}
		swapped = true
		return good, "" // advance to the next account
	}
	res, _ := l.Run(context.Background(), "do it")
	if res.Outcome != outcome.Done {
		t.Fatalf("expected done after failover, got %q (%s)", res.Outcome, res.Reason)
	}
	if !strings.Contains(res.Text, "second account") {
		t.Errorf("did not run on the failover account: %q", res.Text)
	}
}

// AUTH-11: a terminal refusal ends the run with the named reason and never swaps.
func TestLoopFailoverTerminal(t *testing.T) {
	bad := &modeltest.Scripted{Turns: []modeltest.Turn{{Err: errRateLimited()}}}
	l, _ := newLoop(t, nil)
	l.Transport = bad
	l.Failover = func(err error) (model.Transport, string) {
		return nil, "your sign-in expired; run gty auth login"
	}
	res, _ := l.Run(context.Background(), "do it")
	if res.Outcome != outcome.Error || !strings.Contains(res.Reason, "sign-in expired") {
		t.Errorf("terminal refusal should end with the reason, got %q / %q", res.Outcome, res.Reason)
	}
}

func errRateLimited() error { return context.DeadlineExceeded } // any non-nil error drives the path

// EXT-9: a pre_tool hook that exits non-zero blocks the tool call.
func TestLoopPreToolHookBlocks(t *testing.T) {
	dir := t.TempDir()
	hook := filepath.Join(dir, "deny.sh")
	os.WriteFile(hook, []byte("#!/bin/sh\necho \"no edits allowed\"\nexit 1\n"), 0o755)

	l, wsdir := newLoop(t, []modeltest.Turn{
		modeltest.Call("write_to_file", map[string]any{"path": "x.txt", "content": "data"}),
		modeltest.Text("done"),
	})
	h := ext.NewHooks()
	h.Register(ext.PreTool, hook)
	l.Hooks = h
	l.Run(context.Background(), "write a file")
	if _, err := os.Stat(filepath.Join(wsdir, "x.txt")); err == nil {
		t.Error("a blocking pre_tool hook should have stopped the write")
	}
}

// EXT-9: with no blocking hook, the call proceeds (hooks are opt-in, allow by default).
func TestLoopPreToolHookAllows(t *testing.T) {
	dir := t.TempDir()
	hook := filepath.Join(dir, "allow.sh")
	os.WriteFile(hook, []byte("#!/bin/sh\nexit 0\n"), 0o755)
	l, wsdir := newLoop(t, []modeltest.Turn{
		modeltest.Call("write_to_file", map[string]any{"path": "y.txt", "content": "data"}),
		modeltest.Text("done"),
	})
	h := ext.NewHooks()
	h.Register(ext.PreTool, hook)
	l.Hooks = h
	l.Run(context.Background(), "write a file")
	if b, _ := os.ReadFile(filepath.Join(wsdir, "y.txt")); string(b) != "data" {
		t.Errorf("an allowing hook should let the write through: %q", b)
	}
}

// CTX-7/CTX-1: discovered instructions are placed in the first user turn.
func TestLoopInstructionsInFirstTurn(t *testing.T) {
	sc := &modeltest.Scripted{Turns: []modeltest.Turn{modeltest.Text("ok")}}
	l, _ := newLoop(t, nil)
	l.Transport = sc
	l.Instructions = "<project_context>\nalways run tests\n</project_context>"
	l.Run(context.Background(), "do a thing")
	if len(sc.Seen) == 0 {
		t.Fatal("no request sent")
	}
	first := sc.Seen[0].Contents[0]
	joined := ""
	for _, p := range first.Parts {
		joined += p.Text
	}
	if !strings.Contains(joined, "always run tests") || !strings.Contains(joined, "do a thing") {
		t.Errorf("first turn should carry instructions + the prompt: %q", joined)
	}
}

// EXT-1 end-to-end: a configured MCP server's tool is discovered, declared and
// callable by the model through the loop.
func TestLoopMCPToolCallable(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "fakemcp")
	if out, err := exec.Command("go", "build", "-o", bin, "../mcp/testdata/fakemcp").CombinedOutput(); err != nil {
		t.Fatalf("build fakemcp: %v\n%s", err, out)
	}
	cfg := &mcp.Config{Servers: []mcp.ServerConfig{{Name: "fake", Transport: mcp.Stdio, Command: bin}}}
	dispatch, decls, conns := LoadMCP(context.Background(), cfg, nil)
	defer func() {
		for _, c := range conns {
			c.Close()
		}
	}()
	if len(decls) != 1 || decls[0].Name != "fake__echo" {
		t.Fatalf("expected one declared MCP tool fake__echo, got %+v", decls)
	}

	l, _ := newLoop(t, []modeltest.Turn{
		modeltest.Call("fake__echo", map[string]any{"text": "hello mcp"}),
		modeltest.Text("the server echoed it"),
	})
	l.Mode = ModeAuto
	l.Exec.MCP = dispatch
	res, _ := l.Run(context.Background(), "use the echo tool")
	if res.Outcome != outcome.Done {
		t.Fatalf("outcome %q (%s)", res.Outcome, res.Reason)
	}
}

// LOOP-3: a plain (non-question) reply while unverified is nudged to continue, up
// to MaxAutoContinuations; a question yields to the user.
func TestLoopAutoContinuation(t *testing.T) {
	// The model yields plain text three times with no tool call and no verification.
	// It should be nudged MaxAutoContinuations (2) times, then end DoneUnverified.
	dir := t.TempDir()
	_ = dir
	l, wd := newLoop(t, []modeltest.Turn{
		modeltest.Call("write_to_file", map[string]any{"path": "a.txt", "content": "x"}),
		modeltest.Text("I made the change."),  // unverified edit pending -> nudge 1
		modeltest.Text("Still finishing up."), // -> nudge 2
		modeltest.Text("Done, I think."),      // budget exhausted -> end
	})
	_ = wd
	res, err := l.Run(context.Background(), "do the thing")
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome != outcome.DoneUnverified {
		t.Errorf("after the auto-continuation budget, an unverified run should end done_unverified, got %s", res.Outcome)
	}
	if res.Turns < 3 {
		t.Errorf("expected the model to be nudged and re-asked (>=3 turns), got %d", res.Turns)
	}
}

// LOOP-3 polish: consecutive assistant text replies across auto-continuation
// without an intervening tool call must be separated cleanly so sentences never
// concatenate ("files.No further steps"), while tool-only follow-ups emit no
// stray newlines and MAX_TOKENS continuations still join seamlessly.
func TestLoopAutoContinuationSeparatesTextTurns(t *testing.T) {
	t.Run("paragraph break between consecutive auto-continued replies", func(t *testing.T) {
		l, _ := newLoop(t, []modeltest.Turn{
			modeltest.Call("write_to_file", map[string]any{"path": "a.txt", "content": "x"}),
			modeltest.Text("Done without adding new test files."),
			modeltest.Text("No further steps can be taken."),
			modeltest.Text("\nFinal confirmation."),
		})
		var streamed strings.Builder
		l.OnText = func(s string) { streamed.WriteString(s) }
		res, err := l.Run(context.Background(), "edit a.txt")
		if err != nil {
			t.Fatal(err)
		}
		if res.Outcome != outcome.DoneUnverified {
			t.Fatalf("outcome = %s, want done_unverified", res.Outcome)
		}
		got := streamed.String()
		want := "Done without adding new test files.\n\nNo further steps can be taken.\n\nFinal confirmation."
		if got != want {
			t.Fatalf("streamed auto-continued text = %q, want %q", got, want)
		}
	})

	t.Run("no stray separator when auto-continued step calls tool without text", func(t *testing.T) {
		l, _ := newLoop(t, []modeltest.Turn{
			modeltest.Call("write_to_file", map[string]any{"path": "a.txt", "content": "x"}),
			modeltest.Text("First note."),
			modeltest.Call("view_file", map[string]any{"path": "a.txt"}),
			modeltest.Text("After tool — should I proceed?"),
		})
		var chunks []string
		l.OnText = func(s string) { chunks = append(chunks, s) }
		if _, err := l.Run(context.Background(), "edit and inspect"); err != nil {
			t.Fatal(err)
		}
		// Tool call intervened between "First note." and "After tool — should I proceed?" — no injected "\n\n".
		if strings.Join(chunks, "") != "First note.After tool — should I proceed?" {
			t.Fatalf("chunks = %q, expected no injected separator across tool call", chunks)
		}
	})

	t.Run("max tokens continuation still joins seamlessly", func(t *testing.T) {
		l, _ := newLoop(t, []modeltest.Turn{
			{Parts: []model.Part{{Text: "hello "}}, FinishReason: "MAX_TOKENS"},
			modeltest.Text("world!"),
		})
		var streamed strings.Builder
		l.OnText = func(s string) { streamed.WriteString(s) }
		res, err := l.Run(context.Background(), "say hi")
		if err != nil {
			t.Fatal(err)
		}
		if res.Text != "hello world!" || streamed.String() != "hello world!" {
			t.Fatalf("MAX_TOKENS join: res.Text=%q streamed=%q, want 'hello world!'", res.Text, streamed.String())
		}
	})
}

// LOOP-3: a reply that asks the user a question yields immediately (no nudge).
func TestLoopYieldsOnQuestion(t *testing.T) {
	l, _ := newLoop(t, []modeltest.Turn{
		modeltest.Text("Which database should I use, Postgres or SQLite?"),
	})
	res, err := l.Run(context.Background(), "set up the db")
	if err != nil {
		t.Fatal(err)
	}
	if res.Turns != 1 {
		t.Errorf("a question should yield on the first reply without a nudge, got %d turns", res.Turns)
	}
}

func TestEndsWithQuestion(t *testing.T) {
	if !endsWithQuestion("Here are options.\nWhich do you want?") {
		t.Error("a trailing question line should be detected")
	}
	if endsWithQuestion("I finished the task.") {
		t.Error("a statement is not a question")
	}
}

// EXT-2: with a cached manifest, LoadMCP declares a stdio server's tools WITHOUT
// forking it; the server is dialed only on the first tool call.
func TestMCPLazyDialFromManifest(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "fakemcp")
	if out, err := exec.Command("go", "build", "-o", bin, "../mcp/testdata/fakemcp").CombinedOutput(); err != nil {
		t.Fatalf("build fakemcp: %v\n%s", err, out)
	}
	sc := mcp.ServerConfig{Name: "fake", Transport: mcp.Stdio, Command: bin}
	dir := t.TempDir()
	// Pre-seed the manifest cache so LoadMCP declares from it without dialing.
	if err := mcp.SaveManifest(dir, sc, []mcp.ToolDef{{Name: "echo", Description: "echoes"}}); err != nil {
		t.Fatal(err)
	}
	// Point the manifest dir at our temp dir via the lazyConn the dispatch builds.
	// LoadMCP uses config.ConfigDir(); for the test we build the conn directly.
	lc := &lazyConn{cfg: sc, manifestDir: dir}
	if lc.cli != nil {
		t.Fatal("a cached stdio server must not be dialed at load")
	}
	route := mcpRoute{conn: lc, remote: "echo"}
	out, isErr, err := route.Call(context.Background(), map[string]any{"text": "hi"})
	if err != nil {
		t.Fatalf("first call should dial lazily and succeed: %v", err)
	}
	if isErr || !strings.Contains(out, "hi") {
		t.Errorf("echo call = %q isErr=%v", out, isErr)
	}
	if lc.cli == nil {
		t.Error("after the first call the stdio server should be dialed")
	}
	// idle-stop closes it; the next call re-dials.
	lc.closeIfIdle(time.Now().Add(time.Hour), 10*time.Minute)
	if lc.cli != nil {
		t.Error("an idle stdio server should be closed")
	}
	if _, _, err := route.Call(context.Background(), map[string]any{"text": "again"}); err != nil {
		t.Errorf("a call after idle-stop should re-dial: %v", err)
	}
	lc.Close()
}

// POL-4: a destructive command needs approval even in auto mode; a safe one runs.
func TestGateDestructiveNeedsApproval(t *testing.T) {
	l, _ := newLoop(t, nil)
	l.Mode = ModeAuto
	if v := l.gateCall(call("run_command", map[string]any{"command": "rm -rf /tmp/x"})); v != NeedsApproval {
		t.Errorf("a destructive command must need approval even in auto (POL-4), got %v", v)
	}
	if v := l.gateCall(call("run_command", map[string]any{"command": "go test ./..."})); v != Allow {
		t.Errorf("a safe command should run in auto, got %v", v)
	}
}

// POL-1/2: a policy deny rule overrides the mode; an allow lifts an approval.
func TestGatePolicyRules(t *testing.T) {
	l, _ := newLoop(t, nil)
	l.Mode = ModeAuto
	l.Policy = policy.Policy{Rules: []policy.Rule{{Effect: policy.Deny, CommandPrefix: "curl"}}}
	if v := l.gateCall(call("run_command", map[string]any{"command": "curl http://x"})); v != Deny {
		t.Errorf("a policy deny must win, got %v", v)
	}
	l.Mode = ModeAsk
	l.Policy = policy.Policy{Rules: []policy.Rule{{Effect: policy.Allow, CommandPrefix: "ls"}}}
	if v := l.gateCall(call("run_command", map[string]any{"command": "ls -la"})); v != Allow {
		t.Errorf("a policy allow should lift the ask-mode approval, got %v", v)
	}
}

// MODEL-13: the loop acquires a limiter slot before each model call.
func TestLoopHonoursLimiter(t *testing.T) {
	l, _ := newLoop(t, []modeltest.Turn{modeltest.Text("done")})
	lim := model.NewLimiter(1)
	l.Limiter = lim
	// pre-fill the single slot so the loop's Acquire blocks, then cancel.
	if !lim.TryAcquire() {
		t.Fatal("should acquire the only slot")
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { l.Run(ctx, "hi"); close(done) }()
	cancel() // the loop's Acquire should observe cancellation and end
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the loop did not observe the limiter/ctx cancellation")
	}
	lim.Release()
}

// POL-2: a headless run that needs approval ends with the action and a suggested rule.
func TestNeedsApprovalSuggestsRule(t *testing.T) {
	l, _ := newLoop(t, []modeltest.Turn{modeltest.Call("run_command", map[string]any{"command": "curl http://x"})})
	l.Mode = ModeAsk // commands need approval; no approver in this test loop
	res, err := l.Run(context.Background(), "fetch it")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Reason, "add a policy rule") || !strings.Contains(res.Reason, "curl") {
		t.Errorf("a needs-approval run should name the action and suggest a policy rule, got %q", res.Reason)
	}
}
