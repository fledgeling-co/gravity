package runtime

// End-to-end scenario suite (ENG-3). These tests drive the REAL loop, executor,
// edit engine, policy gate and headless printer against a scripted fake Gemini
// endpoint reached over the real HTTP + SSE transport — the injectable seam the
// transport documents. No live model access is needed: the fake speaks the
// documented generateContent SSE wire shape, so everything between "a request
// goes out" and "a tool runs and the result comes back" is exercised as it is in
// a live run. The one thing not covered here is the network round-trip to Google
// itself, which is owner-gated on a live account.
//
// What each test proves is in its name; the families: the loop (text reply, tool
// loop, the verification gate, loop detection, budgets, auto-continue), the
// permission gate and policy (ask/auto/plan, destructive approval, a deny rule),
// the edit engine (mutation, the syntax-revert gate), context assembly
// (instruction files, the environment snapshot), delegation, the deferred-MCP
// tools, lifecycle hooks, and the three headless output formats. The sandbox is
// set to none here so these tests measure the gate rather than the OS sandbox,
// which has its own tests.

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fledgeling-co/gravity/internal/diag"
	"github.com/fledgeling-co/gravity/internal/ext"
	"github.com/fledgeling-co/gravity/internal/loop"
	"github.com/fledgeling-co/gravity/internal/model"
	"github.com/fledgeling-co/gravity/internal/outcome"
	"github.com/fledgeling-co/gravity/internal/policy"
	"github.com/fledgeling-co/gravity/internal/sandbox"
	"github.com/fledgeling-co/gravity/internal/session"
)

// --- the scriptable fake Gemini endpoint ------------------------------------

// fakeReply is one scripted model turn. The server returns these in order, one
// per request; past the end it returns a plain "done" text so a run that calls
// one more time than scripted still terminates.
type fakeReply struct {
	text   string               // a text part (the model's reply)
	calls  []model.FunctionCall // zero or more tool calls
	status int                  // non-zero overrides the 200 (an error turn)
	body   string               // the error body for a non-200 status (AIP JSON)
	inTok  int                  // promptTokenCount for usageMetadata
	outTok int                  // candidatesTokenCount for usageMetadata
	finish string               // finishReason; "" is STOP
	delay  time.Duration        // wait before answering
}

// wire shapes the fake emits (the public genContentResponse SSE shape).
type wirePart struct {
	Text             string    `json:"text,omitempty"`
	FunctionCall     *wireCall `json:"functionCall,omitempty"`
	ThoughtSignature string    `json:"thoughtSignature,omitempty"`
}
type wireCall struct {
	ID   string         `json:"id,omitempty"`
	Name string         `json:"name"`
	Args map[string]any `json:"args,omitempty"`
}
type wireResp struct {
	Candidates []struct {
		Content struct {
			Role  string     `json:"role"`
			Parts []wirePart `json:"parts"`
		} `json:"content"`
		FinishReason string `json:"finishReason"`
	} `json:"candidates"`
	UsageMetadata *struct {
		PromptTokenCount     int `json:"promptTokenCount"`
		CandidatesTokenCount int `json:"candidatesTokenCount"`
	} `json:"usageMetadata,omitempty"`
}

type fakeModel struct {
	srv  *httptest.Server
	wrap bool // subscription path wraps each event in {"response": …}
	mu   sync.Mutex
	rep  []fakeReply
	idx  int
	reqs [][]byte
}

func startFake(wrap bool, replies ...fakeReply) *fakeModel {
	f := &fakeModel{wrap: wrap, rep: replies}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	return f
}

func (f *fakeModel) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	f.reqs = append(f.reqs, body)
	var reply fakeReply
	if f.idx < len(f.rep) {
		reply = f.rep[f.idx]
		f.idx++
	} else {
		reply = fakeReply{text: "done"}
	}
	f.mu.Unlock()

	if reply.delay > 0 {
		select {
		case <-time.After(reply.delay):
		case <-r.Context().Done():
			return
		}
	}
	if reply.status != 0 {
		w.WriteHeader(reply.status)
		_, _ = io.WriteString(w, reply.body)
		return
	}
	var resp wireResp
	resp.Candidates = make([]struct {
		Content struct {
			Role  string     `json:"role"`
			Parts []wirePart `json:"parts"`
		} `json:"content"`
		FinishReason string `json:"finishReason"`
	}, 1)
	resp.Candidates[0].Content.Role = "model"
	if reply.text != "" {
		resp.Candidates[0].Content.Parts = append(resp.Candidates[0].Content.Parts, wirePart{Text: reply.text})
	}
	for i, c := range reply.calls {
		cc := c
		part := wirePart{FunctionCall: &wireCall{ID: cc.ID, Name: cc.Name, Args: cc.Args}}
		if i == 0 {
			// Real Gemini attaches a thought signature to the first function call of a
			// model step; the loop enforces its presence (MODEL-3), so the fake sends one.
			part.ThoughtSignature = "sig-" + cc.Name
		}
		resp.Candidates[0].Content.Parts = append(resp.Candidates[0].Content.Parts, part)
	}
	resp.Candidates[0].FinishReason = "STOP"
	if reply.finish != "" {
		resp.Candidates[0].FinishReason = reply.finish
	}
	if reply.inTok != 0 || reply.outTok != 0 {
		resp.UsageMetadata = &struct {
			PromptTokenCount     int `json:"promptTokenCount"`
			CandidatesTokenCount int `json:"candidatesTokenCount"`
		}{reply.inTok, reply.outTok}
	}
	raw, _ := json.Marshal(resp)
	if f.wrap {
		raw, _ = json.Marshal(map[string]json.RawMessage{"response": raw})
	}
	w.Header().Set("Content-Type", "text/event-stream")
	_, _ = io.WriteString(w, "data: "+string(raw)+"\n\n")
}

func (f *fakeModel) requests() [][]byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([][]byte, len(f.reqs))
	copy(out, f.reqs)
	return out
}

// fc is a terse tool-call constructor for scripts.
func fc(name string, args map[string]any) model.FunctionCall {
	return model.FunctionCall{Name: name, Args: args}
}

// --- harness ----------------------------------------------------------------

// apiLoop assembles a real loop over a fresh temp workspace, wired to an api-key
// transport pointed at a scripted fake. Mode is auto and the OS sandbox is off,
// so a test measures the permission gate and the loop rather than the sandbox.
func apiLoop(t *testing.T, replies ...fakeReply) (*Loop, string, *fakeModel) {
	t.Helper()
	ws := t.TempDir()
	// A git repo is the ordinary workspace shape; init one best-effort so any
	// git-aware path behaves as it would in a real checkout.
	_ = exec.Command("git", "-C", ws, "init", "-q").Run()
	f := startFake(false, replies...)
	t.Cleanup(f.srv.Close)
	tr, err := BuildAPIKeyTransport(nil, f.srv.URL, "gemini-test", "test-key", false, ToolSurface{})
	if err != nil {
		t.Fatalf("BuildAPIKeyTransport: %v", err)
	}
	tr.Retry = &fastRetry // the real policy, with millisecond waits
	l, err := AssembleLoop(ws, tr, "SYSTEM PROMPT", "gemini-test", loop.Budget{MaxTurns: 20})
	if err != nil {
		t.Fatalf("AssembleLoop: %v", err)
	}
	l.Mode = ModeAuto
	l.Exec.SetSandbox(sandbox.StateNone, nil) // tests waive the boundary explicitly
	return l, ws, f
}

func runLoop(t *testing.T, l *Loop, prompt string) Result {
	t.Helper()
	res, err := l.Run(context.Background(), prompt)
	if err != nil {
		t.Fatalf("loop run error: %v", err)
	}
	return res
}

// capture wires OnTool and returns a function reading the recorded (name, ok)
// pairs, so a test can assert what ran and whether it succeeded.
func capture(l *Loop) func() []struct {
	Name string
	OK   bool
} {
	var mu sync.Mutex
	var recs []struct {
		Name string
		OK   bool
	}
	l.OnTool = func(name string, ok bool) {
		mu.Lock()
		recs = append(recs, struct {
			Name string
			OK   bool
		}{name, ok})
		mu.Unlock()
	}
	return func() []struct {
		Name string
		OK   bool
	} {
		mu.Lock()
		defer mu.Unlock()
		out := make([]struct {
			Name string
			OK   bool
		}, len(recs))
		copy(out, recs)
		return out
	}
}

// --- the loop ---------------------------------------------------------------

func TestE2E_TextReplyIsDone(t *testing.T) {
	l, _, f := apiLoop(t, fakeReply{text: "hello from the model"})
	res := runLoop(t, l, "say hello")
	if res.Outcome != outcome.Done {
		t.Fatalf("outcome = %q, want done", res.Outcome)
	}
	if !strings.Contains(res.Text, "hello from the model") {
		t.Fatalf("text = %q", res.Text)
	}
	if n := len(f.requests()); n != 1 {
		t.Fatalf("requests = %d, want 1", n)
	}
}

func TestE2E_ToolCallThenText(t *testing.T) {
	l, _, f := apiLoop(t,
		fakeReply{calls: []model.FunctionCall{fc("list_dir", map[string]any{"path": "."})}},
		fakeReply{text: "there is one directory"},
	)
	rec := capture(l)
	res := runLoop(t, l, "what is here")
	if res.Outcome != outcome.Done {
		t.Fatalf("outcome = %q, want done", res.Outcome)
	}
	if n := len(f.requests()); n != 2 {
		t.Fatalf("requests = %d, want 2 (one tool loop)", n)
	}
	got := rec()
	if len(got) != 1 || got[0].Name != "list_dir" || !got[0].OK {
		t.Fatalf("tool records = %+v, want one successful list_dir", got)
	}
}

func TestE2E_WriteWithoutVerifyIsUnverified(t *testing.T) {
	l, ws, _ := apiLoop(t,
		fakeReply{calls: []model.FunctionCall{fc("write_to_file", map[string]any{"path": "note.txt", "content": "hi"})}},
		fakeReply{text: "wrote the file"},
	)
	l.Mode = ModeAcceptEdits
	res := runLoop(t, l, "write note.txt")
	if res.Outcome != outcome.DoneUnverified {
		t.Fatalf("outcome = %q, want done_unverified (an edit with no verification)", res.Outcome)
	}
	if b, err := os.ReadFile(filepath.Join(ws, "note.txt")); err != nil || string(b) != "hi" {
		t.Fatalf("note.txt = %q err=%v, want \"hi\"", b, err)
	}
}

func TestE2E_WriteThenVerifyIsDone(t *testing.T) {
	l, ws, _ := apiLoop(t,
		fakeReply{calls: []model.FunctionCall{fc("write_to_file", map[string]any{"path": "note.txt", "content": "hi"})}},
		fakeReply{calls: []model.FunctionCall{fc("run_command", map[string]any{"command": "make test"})}},
		fakeReply{text: "done, tests pass"},
	)
	if err := os.WriteFile(filepath.Join(ws, "Makefile"), []byte("test:\n\t@true\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res := runLoop(t, l, "write and verify")
	if res.Outcome != outcome.Done {
		t.Fatalf("outcome = %q, want done (edit then a passing verification command)", res.Outcome)
	}
	if _, err := os.Stat(filepath.Join(ws, "note.txt")); err != nil {
		t.Fatalf("note.txt missing: %v", err)
	}
}

func TestE2E_FailedOrFakeVerificationStaysUnverified(t *testing.T) {
	// A failing verification command must not satisfy the completion gate (LOOP-6).
	l1, ws1, _ := apiLoop(t,
		fakeReply{calls: []model.FunctionCall{fc("write_to_file", map[string]any{"path": "note.txt", "content": "hi"})}},
		fakeReply{calls: []model.FunctionCall{fc("run_command", map[string]any{"command": "make test"})}},
		fakeReply{text: "done"},
	)
	if err := os.WriteFile(filepath.Join(ws1, "Makefile"), []byte("test:\n\t@exit 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if res := runLoop(t, l1, "write and run failing test"); res.Outcome != outcome.DoneUnverified {
		t.Fatalf("failed verification outcome = %q, want done_unverified", res.Outcome)
	}

	// A benign command containing the word "test" (`echo running tests`) must not verify.
	l2, _, _ := apiLoop(t,
		fakeReply{calls: []model.FunctionCall{fc("write_to_file", map[string]any{"path": "note.txt", "content": "hi"})}},
		fakeReply{calls: []model.FunctionCall{fc("run_command", map[string]any{"command": "echo running tests"})}},
		fakeReply{text: "done"},
	)
	if res := runLoop(t, l2, "write and echo"); res.Outcome != outcome.DoneUnverified {
		t.Fatalf("echo running tests outcome = %q, want done_unverified", res.Outcome)
	}
}

func TestE2E_DeclinedApprovalLeavesBalancedHistory(t *testing.T) {
	l, _, _ := apiLoop(t,
		fakeReply{calls: []model.FunctionCall{fc("write_to_file", map[string]any{"path": "x.txt", "content": "hi"})}},
	)
	l.Mode = ModeAsk
	l.Approve = func(model.FunctionCall) bool { return false }
	res := runLoop(t, l, "write x.txt")
	if res.Outcome != outcome.NeedsApproval {
		t.Fatalf("outcome = %q, want needs_approval", res.Outcome)
	}
	// History must not end with an unanswered FunctionCall that breaks the next turn or /resume.
	for i, c := range l.History {
		for _, p := range c.Parts {
			if p.IsCall() {
				if i+1 >= len(l.History) || !hasFunctionResponse(l.History[i+1]) {
					t.Fatalf("unanswered FunctionCall left in l.History[%d] after declined approval", i)
				}
			}
		}
	}
}

func TestE2E_EditMutatesTheFile(t *testing.T) {
	l, ws, _ := apiLoop(t,
		fakeReply{calls: []model.FunctionCall{fc("view_file", map[string]any{"path": "hello.txt"})}},
		fakeReply{calls: []model.FunctionCall{fc("edit", map[string]any{
			"path":  "hello.txt",
			"edits": []any{map[string]any{"target": "world", "replacement": "gravity"}},
		})}},
		fakeReply{text: "edited"},
	)
	l.Mode = ModeAcceptEdits
	if err := os.WriteFile(filepath.Join(ws, "hello.txt"), []byte("hello world"), 0o644); err != nil {
		t.Fatal(err)
	}
	runLoop(t, l, "change world to gravity")
	b, err := os.ReadFile(filepath.Join(ws, "hello.txt"))
	if err != nil || string(b) != "hello gravity" {
		t.Fatalf("hello.txt = %q err=%v, want \"hello gravity\"", b, err)
	}
}

func TestE2E_SyntaxBreakingEditIsReverted(t *testing.T) {
	const orig = "package main\n\nfunc main() {}\n"
	l, ws, _ := apiLoop(t,
		fakeReply{calls: []model.FunctionCall{fc("view_file", map[string]any{"path": "m.go"})}},
		fakeReply{calls: []model.FunctionCall{fc("edit", map[string]any{
			"path":  "m.go",
			"edits": []any{map[string]any{"target": "package main", "replacement": "package"}},
		})}},
		fakeReply{text: "tried"},
	)
	l.Mode = ModeAcceptEdits
	l.Exec.Edit.AutoRevertOnSyntaxError = true // EDIT-9: roll back an edit that breaks syntax
	rec := capture(l)
	if err := os.WriteFile(filepath.Join(ws, "m.go"), []byte(orig), 0o644); err != nil {
		t.Fatal(err)
	}
	runLoop(t, l, "break the syntax")
	b, err := os.ReadFile(filepath.Join(ws, "m.go"))
	if err != nil || string(b) != orig {
		t.Fatalf("m.go = %q, want it reverted to the original (EDIT-7/EDIT-9)", b)
	}
	// The reverted edit is reported as an error to the model.
	var sawEditError bool
	for _, r := range rec() {
		if r.Name == "edit" && !r.OK {
			sawEditError = true
		}
	}
	if !sawEditError {
		t.Fatalf("a reverted edit should be an error result, records = %+v", rec())
	}
}

// Five identical calls draw one correction, appended after that turn's tool
// results; five more after it end the run as stalled (LOOP-5, CTX-8).
func TestE2E_IdenticalCallsStall(t *testing.T) {
	same := fakeReply{calls: []model.FunctionCall{fc("list_dir", map[string]any{"path": "."})}}
	var replies []fakeReply
	for i := 0; i < 11; i++ {
		replies = append(replies, same)
	}
	l, _, f := apiLoop(t, replies...)
	res := runLoop(t, l, "loop forever")
	if res.Outcome != outcome.Stalled {
		t.Fatalf("outcome = %q, want stalled after a correction was ignored", res.Outcome)
	}
	reqs := f.requests()
	if len(reqs) != 10 {
		t.Fatalf("model saw %d requests, want 10 (five calls, a correction, five more)", len(reqs))
	}
	corrected := string(reqs[5])
	i := strings.LastIndex(corrected, `"functionResponse"`)
	if i < 0 || !strings.Contains(corrected[i:], "You are in a loop") || !strings.Contains(corrected[i:], "system_note") {
		t.Fatalf("the sixth request should carry the loop correction after the tool results:\n%s", corrected)
	}
	if strings.Contains(string(reqs[4]), "You are in a loop") {
		t.Fatal("the correction arrived before the fifth identical call")
	}
}

func TestE2E_TurnBudgetExhausts(t *testing.T) {
	call := fakeReply{calls: []model.FunctionCall{fc("list_dir", map[string]any{"path": "."})}}
	l, _, _ := apiLoop(t, call, call, call, call)
	l.Budget = loop.Budget{MaxTurns: 2}
	res := runLoop(t, l, "keep going")
	if res.Outcome != outcome.BudgetExhausted || res.Reason != "turns" {
		t.Fatalf("outcome = %q reason = %q, want budget_exhausted/turns", res.Outcome, res.Reason)
	}
}

func TestE2E_QuestionReturnsToUser(t *testing.T) {
	l, _, f := apiLoop(t, fakeReply{text: "Which file should I change?"})
	res := runLoop(t, l, "help")
	if res.Outcome != outcome.Done {
		t.Fatalf("outcome = %q, want done", res.Outcome)
	}
	if n := len(f.requests()); n != 1 {
		t.Fatalf("requests = %d, want 1 (a question stops, it does not auto-continue)", n)
	}
}

// --- the permission gate and policy -----------------------------------------

func TestE2E_AskModeStopsForApproval(t *testing.T) {
	l, _, _ := apiLoop(t, fakeReply{calls: []model.FunctionCall{fc("run_command", map[string]any{"command": "echo hi"})}})
	l.Mode = ModeAsk
	res := runLoop(t, l, "run something")
	if res.Outcome != outcome.NeedsApproval {
		t.Fatalf("outcome = %q, want needs_approval", res.Outcome)
	}
	if !strings.Contains(res.Reason, "approval required") || !strings.Contains(res.Reason, "policy rule") {
		t.Fatalf("reason = %q, want the exact action and a suggested rule", res.Reason)
	}
}

func TestE2E_AutoModeRunsCommand(t *testing.T) {
	l, ws, _ := apiLoop(t,
		fakeReply{calls: []model.FunctionCall{fc("run_command", map[string]any{"command": "touch sentinel.txt"})}},
		fakeReply{text: "ran it"},
	)
	runLoop(t, l, "touch a file")
	if _, err := os.Stat(filepath.Join(ws, "sentinel.txt")); err != nil {
		t.Fatalf("sentinel.txt missing: the command should have run in auto mode: %v", err)
	}
}

func TestE2E_DestructiveCommandNeedsApprovalEvenInAuto(t *testing.T) {
	l, _, _ := apiLoop(t, fakeReply{calls: []model.FunctionCall{fc("run_command", map[string]any{"command": "rm -rf build"})}})
	l.Mode = ModeAuto
	res := runLoop(t, l, "clean up")
	if res.Outcome != outcome.NeedsApproval {
		t.Fatalf("outcome = %q, want needs_approval (a destructive command needs approval in every mode)", res.Outcome)
	}
}

func TestE2E_PlanModeDeniesWrite(t *testing.T) {
	l, ws, _ := apiLoop(t,
		fakeReply{calls: []model.FunctionCall{fc("write_to_file", map[string]any{"path": "x.txt", "content": "y"})}},
		fakeReply{text: "could not write"},
	)
	l.Mode = ModePlan
	runLoop(t, l, "write x")
	if _, err := os.Stat(filepath.Join(ws, "x.txt")); !os.IsNotExist(err) {
		t.Fatalf("x.txt exists: plan mode must deny the write (err=%v)", err)
	}
}

func TestE2E_PolicyDenyRuleBlocksCommand(t *testing.T) {
	l, ws, _ := apiLoop(t,
		fakeReply{calls: []model.FunctionCall{fc("run_command", map[string]any{"command": "touch sentinel.txt"})}},
		fakeReply{text: "blocked"},
	)
	l.Mode = ModeAuto
	l.Policy = policy.Policy{Rules: []policy.Rule{{Effect: policy.Deny, Tool: "run_command"}}}
	runLoop(t, l, "touch a file")
	if _, err := os.Stat(filepath.Join(ws, "sentinel.txt")); !os.IsNotExist(err) {
		t.Fatalf("sentinel.txt exists: a deny rule must block the command (err=%v)", err)
	}
}

// --- context assembly -------------------------------------------------------

func TestE2E_InstructionFileReachesFirstRequest(t *testing.T) {
	l, ws, f := apiLoop(t, fakeReply{text: "ok"})
	const sentinel = "SENTINEL_PROJECT_INSTRUCTION_9F3"
	if err := os.WriteFile(filepath.Join(ws, "GEMINI.md"), []byte(sentinel), 0o644); err != nil {
		t.Fatal(err)
	}
	// Re-assemble so instruction discovery sees the file written above.
	l2, err := AssembleLoop(ws, l.Transport, "SYSTEM", "gemini-test", loop.Budget{MaxTurns: 5})
	if err != nil {
		t.Fatal(err)
	}
	l2.Mode = ModeAuto
	runLoop(t, l2, "hello")
	reqs := f.requests()
	if len(reqs) == 0 || !strings.Contains(string(reqs[0]), sentinel) {
		t.Fatalf("first request does not carry the instruction file content (CTX-7/CTX-1)")
	}
}

func TestE2E_EnvironmentSnapshotReachesFirstRequest(t *testing.T) {
	l, _, f := apiLoop(t, fakeReply{text: "ok"})
	l.EnvSnapshot = "ENV_SENTINEL_BRANCH_main"
	runLoop(t, l, "hello")
	reqs := f.requests()
	// JSON HTML-escapes the angle brackets of <environment>, so assert on the
	// snapshot's own sentinel, which carries no special characters.
	if len(reqs) == 0 || !strings.Contains(string(reqs[0]), "ENV_SENTINEL_BRANCH_main") {
		t.Fatalf("first request does not carry the environment snapshot (LOOP-7)")
	}
}

// --- delegation -------------------------------------------------------------

func TestE2E_DelegateRunsWhenWired(t *testing.T) {
	l, _, _ := apiLoop(t,
		fakeReply{calls: []model.FunctionCall{fc("delegate", map[string]any{"kind": "explore", "prompt": "look around"})}},
		fakeReply{text: "the subagent reported back"},
	)
	var delegated bool
	l.Delegate = func(ctx context.Context, kind, prompt string) (string, error) {
		delegated = true
		return "explored: " + kind, nil
	}
	rec := capture(l)
	runLoop(t, l, "delegate exploration")
	if !delegated {
		t.Fatalf("the delegate was not invoked")
	}
	var ok bool
	for _, r := range rec() {
		if r.Name == "delegate" && r.OK {
			ok = true
		}
	}
	if !ok {
		t.Fatalf("delegate did not report success, records = %+v", rec())
	}
}

func TestE2E_DelegateRefusedWhenNotEnabled(t *testing.T) {
	l, _, _ := apiLoop(t,
		fakeReply{calls: []model.FunctionCall{fc("delegate", map[string]any{"kind": "explore", "prompt": "x"})}},
		fakeReply{text: "ok"},
	)
	l.Delegate = nil // delegation off
	rec := capture(l)
	runLoop(t, l, "try to delegate")
	for _, r := range rec() {
		if r.Name == "delegate" && r.OK {
			t.Fatalf("delegate reported success while disabled")
		}
	}
}

// --- deferred MCP tools -----------------------------------------------------

func TestE2E_ToolSearchFindsDeferredTool(t *testing.T) {
	l, _, _ := apiLoop(t,
		fakeReply{calls: []model.FunctionCall{fc("tool_search", map[string]any{"query": "search the web"})}},
		fakeReply{text: "found it"},
	)
	l.Exec.MCPDeferred = []MCPToolDoc{{Name: "web__search", Description: "search the web for a query"}}
	rec := capture(l)
	runLoop(t, l, "find a web tool")
	var ok bool
	for _, r := range rec() {
		if r.Name == "tool_search" && r.OK {
			ok = true
		}
	}
	if !ok {
		t.Fatalf("tool_search did not succeed against a deferred index, records = %+v", rec())
	}
}

func TestE2E_McpInvokeUnknownToolErrors(t *testing.T) {
	l, _, _ := apiLoop(t,
		fakeReply{calls: []model.FunctionCall{fc("mcp_invoke", map[string]any{"name": "nope__missing"})}},
		fakeReply{text: "ok"},
	)
	rec := capture(l)
	runLoop(t, l, "invoke a missing tool")
	var sawError bool
	for _, r := range rec() {
		if r.Name == "mcp_invoke" && !r.OK {
			sawError = true
		}
	}
	if !sawError {
		t.Fatalf("mcp_invoke of an unknown tool should error, records = %+v", rec())
	}
}

// --- lifecycle hooks --------------------------------------------------------

func TestE2E_PreToolHookBlocksTheCall(t *testing.T) {
	l, ws, _ := apiLoop(t,
		fakeReply{calls: []model.FunctionCall{fc("run_command", map[string]any{"command": "touch sentinel.txt"})}},
		fakeReply{text: "blocked"},
	)
	l.Mode = ModeAuto
	h := ext.NewHooks()
	h.Register(ext.PreTool, "sh -c 'exit 1'") // a blocking pre_tool hook
	l.Hooks = h
	runLoop(t, l, "touch a file")
	if _, err := os.Stat(filepath.Join(ws, "sentinel.txt")); !os.IsNotExist(err) {
		t.Fatalf("sentinel.txt exists: a blocking pre_tool hook must skip the call (err=%v)", err)
	}
}

// --- headless output formats ------------------------------------------------

func TestE2E_HeadlessText(t *testing.T) {
	l, _, _ := apiLoop(t, fakeReply{text: "the final answer"})
	var b strings.Builder
	code := RunHeadless(context.Background(), l, "ask", FormatText, &b)
	if code != outcome.ExitDone {
		t.Fatalf("exit = %d, want %d", code, outcome.ExitDone)
	}
	if !strings.Contains(b.String(), "the final answer") {
		t.Fatalf("output = %q", b.String())
	}
}

func TestE2E_HeadlessJSON(t *testing.T) {
	l, _, _ := apiLoop(t, fakeReply{text: "answer"})
	var b strings.Builder
	code := RunHeadless(context.Background(), l, "ask", FormatJSON, &b)
	var got struct {
		Outcome  string `json:"outcome"`
		ExitCode int    `json:"exit_code"`
		Text     string `json:"text"`
		Turns    int    `json:"turns"`
	}
	if err := json.Unmarshal([]byte(b.String()), &got); err != nil {
		t.Fatalf("output is not valid JSON: %v\n%s", err, b.String())
	}
	if got.Outcome != string(outcome.Done) || got.ExitCode != code || got.Text != "answer" || got.Turns < 1 {
		t.Fatalf("json result = %+v (exit %d)", got, code)
	}
}

func TestE2E_HeadlessStreamJSON(t *testing.T) {
	l, _, _ := apiLoop(t,
		fakeReply{calls: []model.FunctionCall{fc("list_dir", map[string]any{"path": "."})}},
		fakeReply{text: "done"},
	)
	var b strings.Builder
	code := RunHeadless(context.Background(), l, "ask", FormatStreamJSON, &b)
	lines := strings.Split(strings.TrimSpace(b.String()), "\n")
	if len(lines) < 2 {
		t.Fatalf("stream-json emitted %d lines, want several events:\n%s", len(lines), b.String())
	}
	for i, ln := range lines {
		var m map[string]any
		if err := json.Unmarshal([]byte(ln), &m); err != nil {
			t.Fatalf("line %d is not JSON: %v\n%q", i, err, ln)
		}
	}
	if !strings.Contains(b.String(), "outcome") {
		t.Fatalf("stream-json never emitted an outcome event:\n%s", b.String())
	}
	if code != outcome.ExitDone {
		t.Fatalf("exit = %d, want %d", code, outcome.ExitDone)
	}
}

// --- transport error handling and failover ----------------------------------

var fastRetry = model.RetryPolicy{MaxRetries: 4, Base: time.Millisecond, Max: 2 * time.Millisecond}

// overloaded is a 503 reply, n times over.
func overloaded(n int) []fakeReply {
	var r []fakeReply
	for i := 0; i < n; i++ {
		r = append(r, fakeReply{status: http.StatusServiceUnavailable, body: `{"error":{"code":503,"status":"UNAVAILABLE","message":"the model is overloaded"}}`})
	}
	return r
}

// A transient 503 is retried and the turn completes; each retry is reported
// and recorded as its own event (MODEL-8).
func TestE2E_TransientOverloadIsRetried(t *testing.T) {
	l, ws, f := apiLoop(t, append(overloaded(2), fakeReply{text: "answered after the overload"})...)
	sess := newTestSession(t, ws)
	l.Session = sess
	var seen []model.RetryEvent
	l.OnRetry = func(ev model.RetryEvent) { seen = append(seen, ev) }
	res := runLoop(t, l, "ask")
	if res.Outcome != outcome.Done || !strings.Contains(res.Text, "answered after") {
		t.Fatalf("outcome = %q text = %q, want the turn to finish after two retries", res.Outcome, res.Text)
	}
	if len(seen) != 2 || seen[0].Status != 503 || seen[0].Attempt != 1 || seen[1].Attempt != 2 || seen[0].Max != 4 {
		t.Fatalf("retries reported = %+v, want attempts 1 and 2 of 4 on a 503", seen)
	}
	if n := len(f.requests()); n != 3 {
		t.Fatalf("model saw %d requests, want 3 (two retried, one answered)", n)
	}
	if got := countEvents(t, sess, session.EventModelRetry); got != 2 {
		t.Fatalf("session recorded %d model_retry events, want 2", got)
	}
}

// Retries are capped: an overload that outlasts them ends the run as an error
// carrying the backend's message, and a non-retryable status is not retried.
func TestE2E_BackendErrorEndsRun(t *testing.T) {
	l, _, f := apiLoop(t, overloaded(5)...)
	res := runLoop(t, l, "ask")
	if res.Outcome != outcome.Error {
		t.Fatalf("outcome = %q, want error once retries are spent", res.Outcome)
	}
	if !strings.Contains(strings.ToLower(res.Reason), "overloaded") && !strings.Contains(res.Reason, "503") {
		t.Fatalf("reason = %q, want it to carry the backend error", res.Reason)
	}
	if n := len(f.requests()); n != 5 {
		t.Fatalf("model saw %d requests, want 5 (the call and its four retries)", n)
	}

	l, _, f = apiLoop(t, fakeReply{status: http.StatusBadRequest, body: `{"error":{"code":400,"status":"INVALID_ARGUMENT","message":"bad request"}}`})
	if res := runLoop(t, l, "ask"); res.Outcome != outcome.Error {
		t.Fatalf("a 400 should end the run, got %q", res.Outcome)
	}
	if n := len(f.requests()); n != 1 {
		t.Fatalf("a 400 was sent %d times; only 429/500/503/504 are retried", n)
	}
}

func TestE2E_FailoverSwapsTransportAndRetries(t *testing.T) {
	// The primary keeps returning a server error past its retries; failover hands
	// the loop a second, healthy transport and the same turn completes.
	var failing []fakeReply
	for i := 0; i < 5; i++ {
		failing = append(failing, fakeReply{status: http.StatusInternalServerError, body: `{"error":{"code":500,"message":"boom"}}`})
	}
	l, _, _ := apiLoop(t, failing...)
	healthy := startFake(false, fakeReply{text: "recovered on the second account"})
	t.Cleanup(healthy.srv.Close)
	next, err := BuildAPIKeyTransport(nil, healthy.srv.URL, "gemini-test", "test-key-2", false, ToolSurface{})
	if err != nil {
		t.Fatal(err)
	}
	var swapped bool
	l.Failover = func(error) (model.Transport, string) {
		if swapped {
			return nil, "already failed over"
		}
		swapped = true
		return next, ""
	}
	res := runLoop(t, l, "ask")
	if res.Outcome != outcome.Done || !strings.Contains(res.Text, "recovered") {
		t.Fatalf("outcome = %q text = %q, want a recovered done", res.Outcome, res.Text)
	}
}

// --- the subscription (present-as-agy) path, end to end ---------------------

func TestE2E_SubscriptionEnvelopeAndUnwrap(t *testing.T) {
	// A wrapping fake (the Cloud Code {"response": …} envelope) driven by the
	// real subscription transport: the request goes out as the agy envelope and
	// the wrapped reply is unwrapped and decoded through the same loop.
	f := startFake(true, fakeReply{text: "ok from the subscription path"})
	t.Cleanup(f.srv.Close)
	tr := BuildSubscriptionTransport(nil, SubscriptionConfig{
		Host:         f.srv.URL,
		UserAgent:    "antigravity/cli/1.5.14 (aidev_client; os_type=; arch=; cl=; auth_method=consumer)",
		Token:        func() (string, error) { return "test-bearer", nil },
		SessionID:    "1234567890",
		CascadeID:    "cascade-1",
		TrajectoryID: "traj-1",
		Project:      "projects/test",
	})
	ws := t.TempDir()
	_ = exec.Command("git", "-C", ws, "init", "-q").Run()
	l, err := AssembleLoop(ws, tr, "SYSTEM", "gemini-test", loop.Budget{MaxTurns: 5})
	if err != nil {
		t.Fatal(err)
	}
	l.Mode = ModeAuto
	res := runLoop(t, l, "hello over subscription")
	if res.Outcome != outcome.Done || !strings.Contains(res.Text, "subscription path") {
		t.Fatalf("outcome = %q text = %q", res.Outcome, res.Text)
	}
	reqs := f.requests()
	if len(reqs) == 0 {
		t.Fatal("no request captured")
	}
	body := string(reqs[0])
	for _, want := range []string{`"userAgent":"antigravity"`, `"requestType":"agent"`, `"project":"projects/test"`} {
		if !strings.Contains(body, want) {
			t.Fatalf("subscription request body is missing %s\n%s", want, body)
		}
	}
}

func TestE2E_MultiTurnHistoryContinues(t *testing.T) {
	// One loop, two prompts: the second request must carry the first exchange, so
	// the model has the conversation (SESS-1).
	l, _, f := apiLoop(t,
		fakeReply{text: "first answer"},
		fakeReply{text: "second answer"},
	)
	if r := runLoop(t, l, "first question"); r.Text != "first answer" {
		t.Fatalf("turn 1 text = %q", r.Text)
	}
	if r := runLoop(t, l, "second question"); r.Text != "second answer" {
		t.Fatalf("turn 2 text = %q", r.Text)
	}
	reqs := f.requests()
	last := string(reqs[len(reqs)-1])
	for _, want := range []string{"first question", "first answer", "second question"} {
		if !strings.Contains(last, want) {
			t.Fatalf("the second request does not carry the history (missing %q)", want)
		}
	}
}

func TestE2E_UsageIsReported(t *testing.T) {
	l, _, _ := apiLoop(t, fakeReply{text: "hi", inTok: 10, outTok: 5})
	res := runLoop(t, l, "q")
	if res.Usage.InputTokens != 10 || res.Usage.OutputTokens != 5 {
		t.Fatalf("usage = %+v, want input 10 output 5 (end() used to zero it)", res.Usage)
	}
}

func TestE2E_DiagnosticLogWritten(t *testing.T) {
	l, _, _ := apiLoop(t, fakeReply{text: "ok"})
	var buf bytes.Buffer
	l.Logger = diag.New(&buf, diag.LevelInfo, nil)
	runLoop(t, l, "hello")
	s := buf.String()
	if !strings.Contains(s, "run start") || !strings.Contains(s, "run outcome") {
		t.Fatalf("diagnostic log missing the run lifecycle (LOG-1):\n%s", s)
	}
}

func TestE2E_ThinkingConfigOnlyWhenSet(t *testing.T) {
	l, _, f := apiLoop(t, fakeReply{text: "a"}, fakeReply{text: "b"}, fakeReply{text: "c"})
	runLoop(t, l, "default")
	l.Thinking = model.ThinkingHigh
	runLoop(t, l, "high")
	l.Thinking = model.ThinkingXHigh // subscription-only: the public API must not get it
	runLoop(t, l, "xhigh")
	reqs := f.requests()
	if strings.Contains(string(reqs[0]), "thinkingConfig") {
		t.Fatalf("thinkingConfig sent with no level set:\n%s", reqs[0])
	}
	if !strings.Contains(string(reqs[1]), `"thinkingConfig":{"thinkingLevel":"HIGH"}`) {
		t.Fatalf("thinkingConfig HIGH missing:\n%s", reqs[1])
	}
	if strings.Contains(string(reqs[2]), "thinkingConfig") {
		t.Fatalf("xhigh reached the public API:\n%s", reqs[2])
	}
}

func newTestSession(t *testing.T, ws string) *session.Session {
	t.Helper()
	s, err := session.Create(filepath.Join(t.TempDir(), "sessions"), "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func countEvents(t *testing.T, s *session.Session, typ session.EventType) int {
	t.Helper()
	evs, err := s.Events()
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, e := range evs {
		if e.Type == typ {
			n++
		}
	}
	return n
}
