package runtime

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lprhodes/gravity/internal/edit"
	"github.com/lprhodes/gravity/internal/errs"
	"github.com/lprhodes/gravity/internal/loop"
	"github.com/lprhodes/gravity/internal/model"
	"github.com/lprhodes/gravity/internal/plan"
	"github.com/lprhodes/gravity/internal/sandbox"
	"github.com/lprhodes/gravity/internal/shell"
	"github.com/lprhodes/gravity/internal/workspace"
)

func newExec(t *testing.T) (*Executor, string) {
	t.Helper()
	dir := t.TempDir()
	ws, err := workspace.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	tr := edit.NewTracker()
	run := shell.New()
	return &Executor{
		WS:     ws,
		Edit:   edit.NewEngine(ws, tr),
		Shell:  run,
		Jobs:   shell.NewJobManager(run),
		Plan:   &plan.Plan{},
		Ignore: workspace.NewIgnorer(".git/"),
	}, dir
}

func call(name string, args map[string]any) model.FunctionCall {
	return model.FunctionCall{Name: name, Args: args}
}

func TestExecutorReadTools(t *testing.T) {
	e, dir := newExec(t)
	os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n\nfunc main() {}\n\ntype T struct{}\n"), 0o644)
	os.MkdirAll(filepath.Join(dir, "sub"), 0o755)
	os.WriteFile(filepath.Join(dir, "sub", "util.txt"), []byte("hello world\nfind me here\n"), 0o644)
	ctx := context.Background()

	if r := e.Execute(ctx, call("view_file", map[string]any{"path": "main.go"})); r.IsError || !strings.Contains(r.Output, "func main") {
		t.Errorf("view_file: %+v", r)
	}
	if r := e.Execute(ctx, call("view_file_outline", map[string]any{"path": "main.go"})); r.IsError || !strings.Contains(r.Output, "func main") || !strings.Contains(r.Output, "type T") {
		t.Errorf("outline: %+v", r)
	}
	if r := e.Execute(ctx, call("grep_search", map[string]any{"query": "find me"})); r.IsError || !strings.Contains(r.Output, "util.txt:2") {
		t.Errorf("grep: %+v", r)
	}
	if r := e.Execute(ctx, call("find_by_name", map[string]any{"pattern": "*.go"})); r.IsError || !strings.Contains(r.Output, "main.go") {
		t.Errorf("find: %+v", r)
	}
	if r := e.Execute(ctx, call("list_dir", map[string]any{"path": "."})); r.IsError || !strings.Contains(r.Output, "sub/") {
		t.Errorf("list_dir: %+v", r)
	}
}

func TestExecutorEditTools(t *testing.T) {
	e, dir := newExec(t)
	ctx := context.Background()
	// write a new file
	if r := e.Execute(ctx, call("write_to_file", map[string]any{"path": "a.txt", "content": "one\ntwo\n"})); r.IsError {
		t.Fatalf("write: %+v", r)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "a.txt")); string(b) != "one\ntwo\n" {
		t.Errorf("file content = %q", b)
	}
	// read then edit
	e.Execute(ctx, call("view_file", map[string]any{"path": "a.txt"}))
	r := e.Execute(ctx, call("edit", map[string]any{"path": "a.txt", "edits": []any{
		map[string]any{"target": "two", "replacement": "TWO"},
	}}))
	if r.IsError {
		t.Fatalf("edit: %+v", r)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "a.txt")); string(b) != "one\nTWO\n" {
		t.Errorf("after edit = %q", b)
	}
	// editing a file not read is refused
	os.WriteFile(filepath.Join(dir, "b.txt"), []byte("x\n"), 0o644)
	if r := e.Execute(ctx, call("write_to_file", map[string]any{"path": "b.txt", "content": "y"})); !r.IsError {
		t.Error("writing over an unread existing file should error")
	}
}

func TestExecutorRunCommand(t *testing.T) {
	e, _ := newExec(t)
	ctx := context.Background()
	r := e.Execute(ctx, call("run_command", map[string]any{"command": "echo hi && exit 0"}))
	if r.IsError || !strings.Contains(r.Output, "hi") {
		t.Errorf("run_command: %+v", r)
	}
	r = e.Execute(ctx, call("run_command", map[string]any{"command": "exit 3"}))
	if !r.IsError || !strings.Contains(r.Output, "exit 3") {
		t.Errorf("failing command should be IsError: %+v", r)
	}
}

func TestExecutorPlanAndTopic(t *testing.T) {
	e, _ := newExec(t)
	ctx := context.Background()
	var topic string
	e.OnTopic = func(title, summary string) { topic = title }

	r := e.Execute(ctx, call("update_plan", map[string]any{"items": []any{
		map[string]any{"id": "1", "text": "do a thing", "status": "done"},
		map[string]any{"id": "2", "text": "do another", "status": "pending"},
	}}))
	if r.IsError || e.Plan.Count(plan.Done) != 1 {
		t.Errorf("plan: %+v count=%d", r, e.Plan.Count(plan.Done))
	}
	e.Execute(ctx, call("update_topic", map[string]any{"title": "refactoring auth", "summary": "x"}))
	if topic != "refactoring auth" {
		t.Errorf("topic sink not called: %q", topic)
	}
}

func TestExecutorUnknownTool(t *testing.T) {
	e, _ := newExec(t)
	if r := e.Execute(context.Background(), call("frobnicate", nil)); !r.IsError {
		t.Error("unknown tool should be an error result, not a panic")
	}
}

func TestCoreToolNamesExcludesDelegate(t *testing.T) {
	names := CoreToolNames()
	for _, n := range names {
		if n == "delegate" {
			t.Error("delegate should be handled by the loop, not the executor")
		}
	}
	if len(names) < 11 {
		t.Errorf("expected the core tool set, got %d", len(names))
	}
}

// §9.3: run_command's cwd cannot escape the workspace.
func TestRunCommandCwdEscape(t *testing.T) {
	e, _ := newExec(t)
	r := e.Execute(context.Background(), call("run_command", map[string]any{"command": "pwd", "cwd": "../../.."}))
	if !r.IsError || !strings.Contains(r.Output, "outside the workspace") {
		t.Errorf("a cwd outside the workspace should be refused: %+v", r)
	}
	r = e.Execute(context.Background(), call("run_command", map[string]any{"command": "pwd"}))
	if r.IsError || !strings.Contains(r.Output, e.WS.Root) && !strings.Contains(r.Output, filepath.Base(e.WS.Root)) {
		t.Errorf("default cwd should be the workspace root: %+v", r)
	}
}

// AGENT-2: a subagent executor refuses a tool outside its allowed subset.
func TestExecutorAllowedTools(t *testing.T) {
	e, dir := newExec(t)
	e.AllowedTools = map[string]bool{"view_file": true, "grep_search": true} // read-only subset
	os.WriteFile(filepath.Join(dir, "a.go"), []byte("package main\n"), 0o644)
	if r := e.Execute(context.Background(), call("view_file", map[string]any{"path": "a.go"})); r.IsError {
		t.Errorf("an allowed tool should run: %+v", r)
	}
	r := e.Execute(context.Background(), call("write_to_file", map[string]any{"path": "b.go", "content": "x"}))
	if !r.IsError || !strings.Contains(r.Output, "not available to this subagent") {
		t.Errorf("a tool outside the subset must be refused (AGENT-2): %+v", r)
	}
}

// EDIT-8: diagnose routes by extension and is a no-op without a matching server.
func TestDiagnoseRouting(t *testing.T) {
	e, dir := newExec(t)
	os.WriteFile(filepath.Join(dir, "a.go"), []byte("package main\n"), 0o644)
	// no servers configured → no diagnostics
	if d := e.diagnose("a.go"); d != "" {
		t.Errorf("no LSP configured should yield no diagnostics, got %q", d)
	}
	// a server for a different extension → no diagnostics for a .go file
	e.LSP = []edit.LSPServer{{Langs: []string{".py"}, Command: "/nonexistent-lsp", LanguageID: "python"}}
	if d := e.diagnose("a.go"); d != "" {
		t.Errorf("a .py server should not diagnose a .go file, got %q", d)
	}
}

// With no boundary and no override, model commands are refused, not run
// unconfined (SBX-5); read-only tools still work.
func TestExecutorRefusesCommandsWithoutABoundary(t *testing.T) {
	ws := t.TempDir()
	l, err := AssembleLoop(ws, nil, "S", "m", loop.Budget{})
	if err != nil {
		t.Fatal(err)
	}
	l.Exec.SetSandbox(sandbox.StateNone, errs.New(errs.ReasonSandboxUnavailable, "no sandbox is available", nil))
	res := l.Exec.Execute(context.Background(), model.FunctionCall{Name: "run_command", Args: map[string]any{"command": "touch ran"}})
	if !res.IsError || !strings.Contains(res.Output, "no sandbox") {
		t.Fatalf("a command ran without a boundary: %+v", res)
	}
	if _, err := os.Stat(filepath.Join(ws, "ran")); err == nil {
		t.Fatal("the refused command still ran")
	}
	if res := l.Exec.Execute(context.Background(), model.FunctionCall{Name: "list_dir", Args: map[string]any{"path": "."}}); res.IsError {
		t.Fatalf("read-only work should continue without a boundary: %+v", res)
	}
	l.Exec.SetSandbox(sandbox.StateNone, nil) // the explicit --no-sandbox waiver
	if res := l.Exec.Execute(context.Background(), model.FunctionCall{Name: "run_command", Args: map[string]any{"command": "true"}}); res.IsError {
		t.Fatalf("an explicit waiver should let commands run: %+v", res)
	}
}

// An update_plan item missing its id or text is an error the model sees, never
// a silent drop reported as success.
func TestUpdatePlanRejectsMalformedItems(t *testing.T) {
	l, err := AssembleLoop(t.TempDir(), nil, "S", "m", loop.Budget{})
	if err != nil {
		t.Fatal(err)
	}
	res := l.Exec.Execute(context.Background(), model.FunctionCall{Name: "update_plan", Args: map[string]any{
		"items": []any{map[string]any{"id": "1", "text": "ok"}, map[string]any{"text": "no id"}}}})
	if !res.IsError || !strings.Contains(res.Output, "item 2") {
		t.Fatalf("result = %+v", res)
	}
}

// With AgyTools on, the executor runs agy's tool names through gravity's own
// tools: read_file reads the file, and an agy-only tool is refused, not crashed
// (AUTH-2).
func TestExecutorAgyToolsAdaptation(t *testing.T) {
	ws := t.TempDir()
	os.WriteFile(filepath.Join(ws, "a.txt"), []byte("hello\n"), 0o644)
	l, err := AssembleLoop(ws, nil, "S", "m", loop.Budget{})
	if err != nil {
		t.Fatal(err)
	}
	l.Exec.SetSandbox(sandbox.StateNone, nil)
	l.Exec.AgyTools = true
	res := l.Exec.Execute(context.Background(), model.FunctionCall{Name: "read_file", Args: map[string]any{"Path": "a.txt"}})
	if res.IsError || !strings.Contains(res.Output, "hello") {
		t.Fatalf("read_file via agy adapter: %+v", res)
	}
	res = l.Exec.Execute(context.Background(), model.FunctionCall{Name: "swarm", Args: map[string]any{}})
	if !res.IsError || !strings.Contains(res.Output, "not supported") {
		t.Fatalf("an agy-only tool should be refused cleanly: %+v", res)
	}
}
