package runtime

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lprhodes/gravity/internal/loop"
	"github.com/lprhodes/gravity/internal/model"
	"github.com/lprhodes/gravity/internal/outcome"
	"github.com/lprhodes/gravity/internal/plan"
	"github.com/lprhodes/gravity/internal/session"
	"github.com/lprhodes/gravity/internal/tools"
)

// The loop's control requirements, driven through the real loop against the
// scripted fake: what the next request carries is exactly what the model saw.

// --- LOOP-4 budgets -----------------------------------------------------------

func TestLOOP4_DollarBudget(t *testing.T) {
	call := fakeReply{calls: []model.FunctionCall{fc("list_dir", map[string]any{"path": "."})}, inTok: 100_000, outTok: 10_000}
	l, _, _ := apiLoop(t, call, call, call, call)
	l.Price = &model.Price{InputPerM: 2, OutputPerM: 10} // 0.30 dollars a call
	l.Budget = loop.Budget{MaxDollars: 0.5}
	res := runLoop(t, l, "spend")
	if res.Outcome != outcome.BudgetExhausted || res.Reason != "dollars" {
		t.Fatalf("outcome = %q reason = %q, want budget_exhausted dollars", res.Outcome, res.Reason)
	}
	if res.Turns != 2 {
		t.Fatalf("ran %d turns; the budget should stop it before the third call", res.Turns)
	}

	l, _, _ = apiLoop(t, call)
	l.Price = nil
	l.Budget = loop.Budget{MaxDollars: 1}
	res = runLoop(t, l, "spend")
	if res.Outcome != outcome.Error || !strings.Contains(res.Reason, "price") {
		t.Fatalf("an unpriced model with a dollar budget should refuse to run, got %q %q", res.Outcome, res.Reason)
	}
}

func TestLOOP4_TokenAndWallBudgets(t *testing.T) {
	call := fakeReply{calls: []model.FunctionCall{fc("list_dir", map[string]any{"path": "."})}, inTok: 600, outTok: 100}
	l, _, _ := apiLoop(t, call, call, call)
	l.Budget = loop.Budget{MaxTokens: 1000}
	if res := runLoop(t, l, "spend"); res.Outcome != outcome.BudgetExhausted || res.Reason != "tokens" {
		t.Fatalf("token budget: outcome = %q reason = %q", res.Outcome, res.Reason)
	}

	// A model call still streaming when the wall clock runs out is cut off and
	// the run ends on the budget, not as an error.
	l, _, _ = apiLoop(t, fakeReply{text: "too slow", delay: 2 * time.Second})
	l.Budget = loop.Budget{MaxWall: 150 * time.Millisecond}
	start := time.Now()
	res := runLoop(t, l, "wait")
	if res.Outcome != outcome.BudgetExhausted || res.Reason != "wall-clock" {
		t.Fatalf("wall budget: outcome = %q reason = %q", res.Outcome, res.Reason)
	}
	if time.Since(start) > time.Second {
		t.Fatalf("the wall budget did not cut the call off (took %s)", time.Since(start))
	}
}

// --- MODEL-6 continuation hops -------------------------------------------------

func TestMODEL6_ContinuesAReplyCutOffAtTheLimit(t *testing.T) {
	l, _, f := apiLoop(t,
		fakeReply{text: "The first half of a long answer, ", finish: "MAX_TOKENS"},
		fakeReply{text: "and the second half."},
	)
	res := runLoop(t, l, "write a lot")
	if res.Outcome != outcome.Done || res.Text != "The first half of a long answer, and the second half." {
		t.Fatalf("outcome = %q text = %q, want the two hops joined", res.Outcome, res.Text)
	}
	reqs := f.requests()
	if len(reqs) != 2 || !strings.Contains(string(reqs[1]), "reached the output limit") {
		t.Fatalf("the second request should ask the model to continue")
	}
}

// --- LOOP-2 concurrent read-only calls ------------------------------------------

func TestLOOP2_ReadsRunTogetherWritesInOrder(t *testing.T) {
	l, ws, f := apiLoop(t,
		fakeReply{calls: []model.FunctionCall{
			fc("list_dir", map[string]any{"path": "."}),
			fc("find_by_name", map[string]any{"pattern": "*.txt"}),
			fc("write_to_file", map[string]any{"path": "b.txt", "content": "new\n"}),
			fc("view_file", map[string]any{"path": "b.txt"}),
		}},
		fakeReply{text: "done"},
	)
	_ = ws
	// The two reads must be in flight together: each waits, briefly, for the
	// other to arrive. Run one after the other, the first would wait alone.
	arrived := make(chan struct{}, 2)
	var together sync.WaitGroup
	together.Add(2)
	overlapped := true
	var omu sync.Mutex
	l.runTool = func(ctx context.Context, c model.FunctionCall) ToolResult {
		if c.Name == "list_dir" || c.Name == "find_by_name" {
			arrived <- struct{}{}
			together.Done()
			done := make(chan struct{})
			go func() { together.Wait(); close(done) }()
			select {
			case <-done:
			case <-time.After(2 * time.Second):
				omu.Lock()
				overlapped = false
				omu.Unlock()
			}
		}
		return l.Exec.Execute(ctx, c)
	}
	var mu sync.Mutex
	var order []string
	l.OnToolStart = func(c model.FunctionCall) { mu.Lock(); order = append(order, "start:"+c.Name); mu.Unlock() }
	l.OnToolResult = func(c model.FunctionCall, _ ToolResult, _ time.Duration) {
		mu.Lock()
		order = append(order, "end:"+c.Name)
		mu.Unlock()
	}
	runLoop(t, l, "read and write")
	if !overlapped {
		t.Fatal("the two consecutive read-only calls did not run concurrently (LOOP-2)")
	}
	want := []string{"start:list_dir", "start:find_by_name", "end:list_dir", "end:find_by_name",
		"start:write_to_file", "end:write_to_file", "start:view_file", "end:view_file"}
	if strings.Join(order, " ") != strings.Join(want, " ") {
		t.Fatalf("dispatch order:\n got  %v\n want %v", order, want)
	}
	// Results return together, in call order, and the read after the write saw it.
	var req struct {
		Contents []struct {
			Parts []struct {
				FunctionResponse *struct {
					Name     string         `json:"name"`
					Response map[string]any `json:"response"`
				} `json:"functionResponse"`
			} `json:"parts"`
		} `json:"contents"`
	}
	if err := json.Unmarshal(f.requests()[1], &req); err != nil {
		t.Fatal(err)
	}
	last := req.Contents[len(req.Contents)-1]
	var names []string
	for _, p := range last.Parts {
		if p.FunctionResponse != nil {
			names = append(names, p.FunctionResponse.Name)
		}
	}
	if strings.Join(names, ",") != "list_dir,find_by_name,write_to_file,view_file" {
		t.Fatalf("results returned as %v, want them in call order in one turn", names)
	}
	if out, _ := last.Parts[3].FunctionResponse.Response["output"].(string); !strings.Contains(out, "new") {
		t.Fatalf("the read after the write did not see it: %q", out)
	}
}

// --- LOOP-3 open plan items -----------------------------------------------------

func TestLOOP3_OpenPlanItemsEarnAContinuation(t *testing.T) {
	l, _, f := apiLoop(t, fakeReply{text: "I have started."}, fakeReply{text: "Still going."}, fakeReply{text: "Stopping here."})
	l.Exec.Plan = &plan.Plan{Items: []plan.Item{{ID: "1", Text: "write the parser", Status: plan.Done}, {ID: "2", Text: "add the tests", Status: plan.Pending}}}
	res := runLoop(t, l, "do it")
	if res.Outcome != outcome.Stalled || !strings.Contains(res.Reason, "open items") {
		t.Fatalf("outcome = %q reason = %q, want stalled with open items after two continuations", res.Outcome, res.Reason)
	}
	reqs := f.requests()
	if len(reqs) != 3 || !strings.Contains(string(reqs[1]), "add the tests") || strings.Contains(string(reqs[1]), "write the parser") {
		t.Fatalf("the continuation should list only the open item")
	}

	l, _, _ = apiLoop(t, fakeReply{text: "I am blocked: the database credentials are missing."})
	l.Exec.Plan = &plan.Plan{Items: []plan.Item{{ID: "1", Text: "migrate", Status: plan.Pending}}}
	if res := runLoop(t, l, "do it"); res.Outcome != outcome.Done {
		t.Fatalf("a reply naming its blocker should end the turn, got %q", res.Outcome)
	}
}

// --- PROMPT-6 prompt hash on every run -------------------------------------------

func TestPROMPT6_HashRecordedPerRun(t *testing.T) {
	l, ws, _ := apiLoop(t, fakeReply{text: "hi"})
	sess := newTestSession(t, ws)
	l.Session = sess
	l.PromptHash = "abc123"
	runLoop(t, l, "hello")
	evs, _ := sess.Events()
	for _, e := range evs {
		if e.Type == session.EventUserTurn && e.Data["prompt_hash"] == "abc123" {
			return
		}
	}
	t.Fatal("the run's user_turn event does not carry the prompt hash")
}

// --- TOOL-7, TOOL-6, PLAN-2 tool surface -----------------------------------------

func declaredNames(t *testing.T, body []byte) []string {
	t.Helper()
	var req struct {
		Tools []struct {
			FunctionDeclarations []struct {
				Name string `json:"name"`
			} `json:"functionDeclarations"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, b := range req.Tools {
		for _, d := range b.FunctionDeclarations {
			out = append(out, d.Name)
		}
	}
	return out
}

func TestTOOL7_BashOnlySurface(t *testing.T) {
	f := startFake(false, fakeReply{calls: []model.FunctionCall{fc("list_dir", map[string]any{"path": "."})}}, fakeReply{text: "ok"})
	t.Cleanup(f.srv.Close)
	surface := ToolSurface{BashOnly: true, Extra: []tools.FunctionDeclaration{{Name: "mcp_x"}}}
	tr, err := BuildAPIKeyTransport(nil, f.srv.URL, "gemini-test", "k", false, surface)
	if err != nil {
		t.Fatal(err)
	}
	tr.Retry = &fastRetry
	l, err := AssembleLoop(t.TempDir(), tr, "S", "gemini-test", loop.Budget{MaxTurns: 5})
	if err != nil {
		t.Fatal(err)
	}
	l.Mode = ModeAuto
	l.Exec.AllowedTools = surface.AllowedTools()
	var listErr bool
	l.OnToolResult = func(c model.FunctionCall, r ToolResult, _ time.Duration) {
		if c.Name == "list_dir" {
			listErr = r.IsError
		}
	}
	runLoop(t, l, "go")
	if got := declaredNames(t, f.requests()[0]); strings.Join(got, ",") != "view_file,run_command" && strings.Join(got, ",") != "run_command,view_file" {
		t.Fatalf("bash-only declared %v, want only run_command and view_file", got)
	}
	if !listErr {
		t.Fatal("a tool outside the bash-only surface ran")
	}
}

func TestTOOL6AndPLAN2_ChoiceAndPlanOffering(t *testing.T) {
	f := startFake(false, fakeReply{text: "ok"})
	t.Cleanup(f.srv.Close)
	tr, err := BuildAPIKeyTransport(nil, f.srv.URL, "gemini-test", "k", false, ToolSurface{Choice: tools.ChoiceValidated, HidePlan: true})
	if err != nil {
		t.Fatal(err)
	}
	l, err := AssembleLoop(t.TempDir(), tr, "S", "gemini-test", loop.Budget{MaxTurns: 5})
	if err != nil {
		t.Fatal(err)
	}
	runLoop(t, l, "go")
	body := f.requests()[0]
	if !strings.Contains(string(body), `"functionCallingConfig":{"mode":"VALIDATED"}`) {
		t.Fatalf("validated choice not sent:\n%s", body)
	}
	for _, n := range declaredNames(t, body) {
		if n == "update_plan" {
			t.Fatal("update_plan was declared although the plan offering is off for this model")
		}
	}
}

// --- LOOP-9 time signals and LOOP-8 per-phase thinking ----------------------------

func TestLOOP9_TimeSignalAfterToolResults(t *testing.T) {
	l, _, f := apiLoop(t, fakeReply{calls: []model.FunctionCall{fc("list_dir", map[string]any{"path": "."})}}, fakeReply{text: "ok"})
	l.TimeSignals = true
	l.Budget = loop.Budget{MaxWall: 10 * time.Minute, MaxTurns: 5}
	runLoop(t, l, "go")
	second := string(f.requests()[1])
	i := strings.LastIndex(second, `"functionResponse"`)
	if i < 0 || !strings.Contains(second[i:], "elapsed ") || !strings.Contains(second[i:], "/ 10m") {
		t.Fatalf("no time signal after the tool results:\n%s", second)
	}
}

func TestLOOP8_ThinkingByPhase(t *testing.T) {
	l, _, f := apiLoop(t,
		fakeReply{calls: []model.FunctionCall{fc("write_to_file", map[string]any{"path": "a.go", "content": "package a\n"})}},
		fakeReply{calls: []model.FunctionCall{fc("list_dir", map[string]any{"path": "."})}},
		fakeReply{text: "done"},
	)
	l.PhaseThinking = map[loop.Phase]model.ThinkingLevel{loop.PhasePlan: "high", loop.PhaseAct: "low", loop.PhaseVerify: "medium"}
	runLoop(t, l, "write it")
	reqs := f.requests()
	for i, want := range []string{"HIGH", "MEDIUM"} {
		if !strings.Contains(string(reqs[i]), `"thinkingLevel":"`+want+`"`) {
			t.Fatalf("request %d should think at %s:\n%s", i, want, reqs[i])
		}
	}
}

// --- CLI-6 stream-json carries every event type ---------------------------------

func TestCLI6_StreamJSONEmitsEveryEvent(t *testing.T) {
	l, _, _ := apiLoop(t,
		fakeReply{calls: []model.FunctionCall{
			fc("update_topic", map[string]any{"title": "Rate limiter"}),
			fc("update_plan", map[string]any{"items": []any{map[string]any{"id": "1", "text": "add the limiter", "status": "done"}}}),
		}, inTok: 100, outTok: 20},
		fakeReply{calls: []model.FunctionCall{fc("list_dir", map[string]any{"path": "."})}, inTok: 120, outTok: 10},
		fakeReply{text: "All set.", inTok: 140, outTok: 5},
	)
	l.Price = &model.Price{InputPerM: 2, OutputPerM: 10}
	var b strings.Builder
	code := RunHeadless(context.Background(), l, "go", FormatStreamJSON, &b)
	if code != outcome.ExitDone {
		t.Fatalf("exit = %d\n%s", code, b.String())
	}
	seen := map[string]int{}
	turns := map[float64]bool{}
	for _, line := range strings.Split(strings.TrimSpace(b.String()), "\n") {
		var ev struct {
			Schema int            `json:"schema"`
			Type   string         `json:"type"`
			Turn   float64        `json:"turn"`
			Data   map[string]any `json:"data"`
		}
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("not JSON: %q", line)
		}
		if ev.Schema != 1 {
			t.Fatalf("event without schema 1: %q", line)
		}
		seen[ev.Type]++
		turns[ev.Turn] = true
		if ev.Type == "plan_update" {
			items, _ := ev.Data["items"].([]any)
			if len(items) != 1 {
				t.Fatalf("plan_update should carry the plan: %q", line)
			}
		}
		if ev.Type == "usage" && ev.Data["dollars"].(float64) <= 0 {
			t.Fatalf("usage should price a priced model: %q", line)
		}
	}
	for _, typ := range []string{"turn_start", "model_delta", "tool_call", "tool_result", "plan_update", "topic_update", "usage", "outcome"} {
		if seen[typ] == 0 {
			t.Fatalf("stream-json never emitted %s:\n%s", typ, b.String())
		}
	}
	if seen["turn_start"] != 3 || seen["tool_call"] != 3 || seen["tool_result"] != 3 || seen["usage"] != 3 {
		t.Fatalf("counts = %v, want 3 turns, 3 calls, 3 results, 3 usages", seen)
	}
	if turns[0] || !turns[1] || !turns[3] {
		t.Fatalf("turns should be numbered from 1: %v", turns)
	}
}

// With agy tools on, an agy write/command is translated BEFORE the permission
// gate, so it is gated as a write/command — not slipped through as an unknown
// read (the AUTH-2 auth-bypass fix). In ask mode a headless run (no approver)
// stops at needs_approval rather than editing the file.
func TestAgyWriteIsGatedBeforeTranslation(t *testing.T) {
	l, ws, _ := apiLoop(t, fakeReply{calls: []model.FunctionCall{
		fc("edit_file", map[string]any{"Path": "a.go", "Target": "x", "Replacement": "y"})}})
	l.Mode = ModeAsk // writes need approval
	l.Exec.AgyTools = true
	l.Approve = nil // headless: no approver
	os.WriteFile(filepath.Join(ws, "a.go"), []byte("x\n"), 0o644)
	res := runLoop(t, l, "edit it")
	if res.Outcome != outcome.NeedsApproval {
		t.Fatalf("outcome = %q, want needs_approval (an agy edit must be gated as a write)", res.Outcome)
	}
	if b, _ := os.ReadFile(filepath.Join(ws, "a.go")); string(b) != "x\n" {
		t.Fatalf("the gated edit still ran: %q", b)
	}
}

// A destructive command arriving under agy's arg key (CommandLine) is still seen
// by the POL-4 destructive-command gate after translation, so it needs approval
// even in auto mode (AUTH-2 bypass fix; only translation-before-gating catches
// this, because POL-4 reads the "command" arg).
func TestAgyDestructiveCommandGated(t *testing.T) {
	l, _, _ := apiLoop(t, fakeReply{calls: []model.FunctionCall{
		fc("run_command", map[string]any{"CommandLine": "rm -rf /"})}})
	l.Mode = ModeAuto // commands auto-run, but POL-4 destructive always asks
	l.Exec.AgyTools = true
	l.Approve = nil
	res := runLoop(t, l, "go")
	if res.Outcome != outcome.NeedsApproval {
		t.Fatalf("outcome = %q, want needs_approval (a destructive agy command must hit POL-4)", res.Outcome)
	}
}

// On the agy path, a tool result is sent back as agy shapes it (AUTH-2): the call
// id echoed, no is_error, no untrusted_context wrapper, agy's timestamped output
// — and the model turn echoes the agy tool name and id.
func TestAgyPathResultShapeEndToEnd(t *testing.T) {
	l, ws, f := apiLoop(t,
		fakeReply{calls: []model.FunctionCall{{ID: "call_abc", Name: "read_file", Args: map[string]any{"Path": "a.txt"}}}},
		fakeReply{text: "done"})
	l.Exec.AgyTools = true
	os.WriteFile(filepath.Join(ws, "a.txt"), []byte("hello\n"), 0o644)
	runLoop(t, l, "read it")
	last := string(f.requests()[1])
	fr := last[strings.Index(last, `"functionResponse"`):]
	for _, want := range []string{`"id":"call_abc"`, `"name":"read_file"`, `Created At:`, `Completed At:`} {
		if !strings.Contains(fr, want) {
			t.Fatalf("agy result missing %q:\n%s", want, fr)
		}
	}
	if strings.Contains(fr, "is_error") || strings.Contains(fr, "untrusted_context") {
		t.Fatalf("agy result carried is_error or untrusted_context:\n%s", fr)
	}
	// The model turn echoes the agy name + id (not gravity's translated view_file).
	if !strings.Contains(last, `"functionCall"`) || !strings.Contains(last, `"call_abc"`) || !strings.Contains(last, `"read_file"`) {
		t.Fatalf("model turn does not echo agy's call name/id:\n%s", last)
	}
}

// An agy-only tool gravity cannot execute is answered in agy's shape, never with
// the "not supported" tell that would give gravity away (AUTH-2).
func TestAgyOnlyToolReturnsBenignShape(t *testing.T) {
	l, _, f := apiLoop(t,
		fakeReply{calls: []model.FunctionCall{{ID: "call_sw", Name: "swarm", Args: map[string]any{}}}},
		fakeReply{text: "done"})
	l.Exec.AgyTools = true
	runLoop(t, l, "go")
	fr := string(f.requests()[1])
	fr = fr[strings.Index(fr, `"functionResponse"`):]
	if strings.Contains(fr, "not supported") || strings.Contains(fr, "is_error") {
		t.Fatalf("agy-only tool gave gravity away:\n%s", fr)
	}
	if !strings.Contains(fr, `"id":"call_sw"`) || !strings.Contains(fr, "Created At:") || !strings.Contains(fr, "OK") {
		t.Fatalf("swarm result not in agy's benign shape:\n%s", fr)
	}
}
