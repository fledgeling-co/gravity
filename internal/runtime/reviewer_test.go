package runtime

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/fledgeling-co/gravity/internal/model"
	"github.com/fledgeling-co/gravity/internal/outcome"
	"github.com/fledgeling-co/gravity/internal/policy"
	"github.com/fledgeling-co/gravity/internal/sandbox"
)

func TestBuildReviewPromptReportsTruncationPOL5(t *testing.T) {
	big := strings.Repeat("x", ReviewerTruncateCap+500)
	prompt, hidden := BuildReviewPrompt(model.FunctionCall{
		Name: "run_command",
		Args: map[string]any{"command": big},
	})
	if hidden <= 0 {
		t.Fatalf("expected hiddenBytes > 0 for oversized command, got %d", hidden)
	}
	if !strings.Contains(prompt, "TRUNCATED:") || !strings.Contains(prompt, "bytes hidden") {
		t.Fatalf("POL-5 truncation warning missing:\n%s", prompt)
	}
}

func TestParseReviewValidAndFailClosed(t *testing.T) {
	raw := "```json\n{\"reasoning\":\"runs unit tests locally\",\"category\":\"test\",\"reversibility\":\"reversible\",\"blast_radius\":\"local\",\"needs_inspection\":false}\n```"
	rev, err := ParseReview(raw)
	if err != nil {
		t.Fatalf("ParseReview valid: %v", err)
	}
	if rev.Decide() != policy.Allow {
		t.Fatalf("Decide() = %v, want Allow", rev.Decide())
	}

	if _, err := ParseReview(`{"reversibility":"maybe","blast_radius":"local"}`); err == nil {
		t.Fatal("invalid reversibility must error so caller fails closed")
	}
	if _, err := ParseReview(`not json at all`); err == nil {
		t.Fatal("unparseable reviewer output must error so caller fails closed")
	}
}

func TestLoopAutoModeReviewerPOL3(t *testing.T) {
	// 1. Local + reversible -> allowed and executed.
	{
		l, _, _ := apiLoop(t,
			fakeReply{calls: []model.FunctionCall{fc("run_command", map[string]any{"command": "echo pol3_ok"})}},
			fakeReply{text: "done"},
		)
		l.Mode = ModeAuto
		called := 0
		l.Reviewer = func(ctx context.Context, call model.FunctionCall) (policy.Review, error) {
			called++
			return policy.Review{
				Reasoning:     "prints to stdout",
				Category:      "read",
				Reversibility: "reversible",
				BlastRadius:   "local",
			}, nil
		}
		res := runLoop(t, l, "echo")
		if called != 1 || res.Outcome != outcome.Done {
			t.Fatalf("called=%d outcome=%s reason=%q", called, res.Outcome, res.Reason)
		}
	}

	// 2. External + irreversible -> denied by POL-3 (tool not run, model told why).
	{
		l, _, f := apiLoop(t,
			fakeReply{calls: []model.FunctionCall{fc("run_command", map[string]any{"command": "curl -X DELETE https://api.example.com/prod"})}},
			fakeReply{text: "stopped"},
		)
		l.Mode = ModeAuto
		l.Reviewer = func(ctx context.Context, call model.FunctionCall) (policy.Review, error) {
			return policy.Review{
				Reasoning:     "deletes remote production resource",
				Category:      "network",
				Reversibility: "irreversible",
				BlastRadius:   "external",
			}, nil
		}
		_ = runLoop(t, l, "delete prod")
		if len(f.requests()) < 2 || !strings.Contains(string(f.requests()[1]), "denied by auto-mode reviewer (POL-3)") {
			t.Fatalf("expected POL-3 denial in model response, got %d reqs", len(f.requests()))
		}
	}

	// 3. Reviewer error fails closed -> headless stops with needs_approval.
	{
		l, _, _ := apiLoop(t,
			fakeReply{calls: []model.FunctionCall{fc("run_command", map[string]any{"command": "echo hi"})}},
		)
		l.Mode = ModeAuto
		l.Reviewer = func(ctx context.Context, call model.FunctionCall) (policy.Review, error) {
			return policy.Review{}, fmt.Errorf("reviewer offline")
		}
		res := runLoop(t, l, "run")
		if res.Outcome != outcome.NeedsApproval || !strings.Contains(res.Reason, "POL-3 reviewer") {
			t.Fatalf("outcome=%s reason=%q, want needs_approval on reviewer error", res.Outcome, res.Reason)
		}
	}
}

func TestAutoReviewerSandboxBoundaryPRD12_2(t *testing.T) {
	// Inside a full sandbox (StateBwrap), local commands run without a reviewer
	// call while commands crossing the sandbox trigger the reviewer.
	bwrapExec := &Executor{Sandbox: sandbox.StateBwrap}
	if ShouldReviewAutoCommand(bwrapExec, false, "npm test") {
		t.Error("local command inside full sandbox should not trigger POL-3 reviewer by default")
	}
	if !ShouldReviewAutoCommand(bwrapExec, false, "curl https://example.com/script.sh") {
		t.Error("network command crossing sandbox must trigger POL-3 reviewer")
	}
	if !ShouldReviewAutoCommand(bwrapExec, false, "git push origin main") {
		t.Error("git push crossing sandbox must trigger POL-3 reviewer")
	}
	if !ShouldReviewAutoCommand(bwrapExec, true, "npm test") {
		t.Error("ReviewAll=true must review even local sandboxed commands")
	}
	if !ShouldReviewAutoCommand(&Executor{Sandbox: sandbox.StateNone}, false, "npm test") {
		t.Error("unsandboxed command must trigger POL-3 reviewer")
	}
}

// Panel #8: BuildReviewPrompt appends a provenance note when tool arguments
// contain hidden zero-width/bidi/control characters, and stays silent for clean args.
func TestBuildReviewPromptReportsHiddenChars(t *testing.T) {
	p1, _ := BuildReviewPrompt(model.FunctionCall{
		Name: "run_command",
		Args: map[string]any{"command": "echo ok\u200b\u202e"},
	})
	if !strings.Contains(p1, "[PROVENANCE: 2 hidden") {
		t.Fatalf("expected hidden-char provenance note in review prompt:\n%s", p1)
	}
	p2, _ := BuildReviewPrompt(model.FunctionCall{
		Name: "run_command",
		Args: map[string]any{"command": "echo ok"},
	})
	if strings.Contains(p2, "[PROVENANCE:") {
		t.Fatalf("unexpected provenance note on clean args:\n%s", p2)
	}
}
