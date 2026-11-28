package runtime

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/fledgeling-co/gravity/internal/edit"
	"github.com/fledgeling-co/gravity/internal/loop"
	"github.com/fledgeling-co/gravity/internal/model"
	"github.com/fledgeling-co/gravity/internal/plan"
	"github.com/fledgeling-co/gravity/internal/policy"
	"github.com/fledgeling-co/gravity/internal/redact"
)

// Isolated non-blocking /btw read-only side-turn executor (PRD v2 TUI-26).
//
// A /btw query runs against a deep-copied snapshot of the active conversation
// history with strictly read-only workspace tools (view_file, grep_search,
// find_by_name, list_dir). It never modifies files, never executes shell
// commands, never mutates the main conversation history or plan, and keeps the
// immutable system prompt prefix intact (CTX-1).

const (
	defaultBtwMaxTurns = 8
	defaultBtwMaxWall  = 60 * time.Second
)

// BtwAllowedTools returns a fresh map of the exact read-only tools permitted in
// a /btw side turn (TUI-26). Write, edit, shell, plan, delegation, and MCP tools
// are strictly excluded.
func BtwAllowedTools() map[string]bool {
	return map[string]bool{
		"view_file":    true,
		"grep_search":  true,
		"find_by_name": true,
		"list_dir":     true,
	}
}

// BtwConfig configures an isolated read-only /btw side query.
type BtwConfig struct {
	WorkDir      string
	Transport    model.Transport
	System       string // same immutable system instruction as main loop (CTX-1)
	Model        string
	Thinking     model.ThinkingLevel
	History      []model.Content // deep-copied internally; caller's slice is never mutated
	Redactor     *redact.Redactor
	Policy       policy.Policy
	Limiter      *model.Limiter
	Budget       loop.Budget // zero defaults to MaxTurns=8, MaxWall=60s
	OnText       func(string)
	OnToolStart  func(model.FunctionCall)
	OnToolResult func(model.FunctionCall, ToolResult, time.Duration)
	OnUsage      func(model.Usage)
	OnRetry      func(model.RetryEvent)
}

// RunSideQuery executes a read-only /btw question against a deep-copied snapshot
// of cfg.History without mutating the workspace or the caller's history slice
// (TUI-26). Any attempt by the model to call a non-read-only tool (edit,
// write_to_file, run_command, update_plan, delegate, etc.) is refused.
func RunSideQuery(ctx context.Context, cfg BtwConfig, question string) (Result, error) {
	q := strings.TrimSpace(question)
	if q == "" {
		return Result{}, errors.New("/btw requires a question")
	}
	if cfg.Transport == nil {
		return Result{}, errors.New("/btw has no model transport")
	}
	if strings.TrimSpace(cfg.WorkDir) == "" {
		return Result{}, errors.New("/btw requires a workspace directory")
	}

	budget := cfg.Budget
	if budget.MaxTurns <= 0 {
		budget.MaxTurns = defaultBtwMaxTurns
	}
	if budget.MaxWall <= 0 {
		budget.MaxWall = defaultBtwMaxWall
	}

	side, err := AssembleLoop(cfg.WorkDir, cfg.Transport, cfg.System, cfg.Model, budget)
	if err != nil {
		return Result{}, err
	}
	// Strict read-only isolation: ModePlan + AllowedTools allowlist + nil
	// Delegate/Approve/Session + fresh Edit tracker/Plan.
	side.Mode = ModePlan
	side.Exec.AllowedTools = BtwAllowedTools()
	side.Exec.Edit = edit.NewEngine(side.Exec.WS, edit.NewTracker())
	side.Exec.Plan = &plan.Plan{}
	side.Exec.Redactor = cfg.Redactor
	side.Exec.MCP = nil
	side.Exec.MCPDeferred = nil
	side.Delegate = nil
	side.Approve = nil
	side.Session = nil
	side.Policy = cfg.Policy
	side.Limiter = cfg.Limiter
	side.Thinking = cfg.Thinking
	side.History = sanitizeSnapshotForSideQuery(CloneHistory(cfg.History))
	side.OnText = cfg.OnText
	side.OnToolStart = cfg.OnToolStart
	side.OnToolResult = cfg.OnToolResult
	side.OnUsage = cfg.OnUsage
	side.OnRetry = cfg.OnRetry

	sidePrompt := "<side_question read_only=\"true\">\n" +
		"Answer this side question concisely using read-only inspection only. " +
		"Do not edit files, run commands, or alter the main task plan.\n\n" +
		q + "\n</side_question>"
	return side.Run(ctx, sidePrompt)
}

// sanitizeSnapshotForSideQuery prepares a deep-copied history snapshot for a
// side turn: if the snapshot was taken mid-turn and ends with an unanswered
// model turn or tool-call batch, trailing incomplete turns are trimmed so the
// side request stays valid under MODEL-2 and MODEL-4.
func sanitizeSnapshotForSideQuery(hist []model.Content) []model.Content {
	for len(hist) > 0 {
		last := hist[len(hist)-1]
		if last.Role == model.RoleModel {
			// If the model turn carries tool calls without responses, drop it.
			hasCall := false
			for _, p := range last.Parts {
				if p.IsCall() {
					hasCall = true
					break
				}
			}
			if hasCall {
				hist = hist[:len(hist)-1]
				continue
			}
			// A completed model reply is a valid predecessor for our new user question.
			break
		}
		// If the snapshot ends on a RoleUser turn (e.g. mid-turn before model
		// replied), drop the dangling user turn so roles stay strictly alternating
		// when Run appends the side question as RoleUser.
		hist = hist[:len(hist)-1]
	}
	return hist
}

// CloneHistory returns a deep copy of src so mutations to turns, parts, tool
// call arguments, or tool response maps never alias the caller's history.
func CloneHistory(src []model.Content) []model.Content {
	if len(src) == 0 {
		return nil
	}
	out := make([]model.Content, len(src))
	for i, c := range src {
		out[i] = model.Content{
			Role:  c.Role,
			Parts: cloneParts(c.Parts),
		}
	}
	return out
}

func cloneParts(src []model.Part) []model.Part {
	if len(src) == 0 {
		return nil
	}
	out := make([]model.Part, len(src))
	for i, p := range src {
		cp := model.Part{
			Text:             p.Text,
			Thought:          p.Thought,
			ThoughtSignature: p.ThoughtSignature,
		}
		if p.InlineData != nil {
			cp.InlineData = &model.InlineData{
				MIMEType: p.InlineData.MIMEType,
				Data:     p.InlineData.Data,
			}
		}
		if p.FunctionCall != nil {
			cp.FunctionCall = &model.FunctionCall{
				ID:   p.FunctionCall.ID,
				Name: p.FunctionCall.Name,
				Args: cloneAnyMap(p.FunctionCall.Args),
			}
		}
		if p.FunctionResponse != nil {
			cp.FunctionResponse = &model.FunctionResponse{
				ID:       p.FunctionResponse.ID,
				Name:     p.FunctionResponse.Name,
				Response: cloneAnyMap(p.FunctionResponse.Response),
			}
		}
		out[i] = cp
	}
	return out
}

func cloneAnyMap(m map[string]any) map[string]any {
	if m == nil {
		return nil
	}
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = cloneAny(v)
	}
	return out
}

func cloneAny(v any) any {
	switch x := v.(type) {
	case map[string]any:
		return cloneAnyMap(x)
	case []any:
		cp := make([]any, len(x))
		for i := range x {
			cp[i] = cloneAny(x[i])
		}
		return cp
	case []string:
		cp := make([]string, len(x))
		copy(cp, x)
		return cp
	default:
		return v
	}
}
