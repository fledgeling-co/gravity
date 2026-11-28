package main

import (
	"math"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/fledgeling-co/gravity/internal/gemapi"
	gloop "github.com/fledgeling-co/gravity/internal/loop"
	"github.com/fledgeling-co/gravity/internal/model"
	"github.com/fledgeling-co/gravity/internal/plan"
	"github.com/fledgeling-co/gravity/internal/prompt"
	"github.com/fledgeling-co/gravity/internal/runtime"
	"github.com/fledgeling-co/gravity/internal/tools"
)

// The run's settings read from config: the tool surface (TOOL-6, TOOL-7,
// PLAN-2), the budgets (LOOP-4), per-phase thinking (LOOP-8) and time signals
// (LOOP-9). Every run path — headless, the TUI, subagents — reads them here, so
// a setting cannot apply to one path and silently not another.

func geminiAPIToolsEnabled() bool { return setting("tools.gemini_api") == "true" }
func autoReviewerMode() string {
	switch setting("policy.auto_reviewer") {
	case "false":
		return "false"
	case "all":
		return "all"
	default:
		return "crossing"
	}
}

// runSurface is the tool surface for a run on modelID.
func runSurface(env *runtime.Environment, modelID string) runtime.ToolSurface {
	r := configResolver()
	s := runtime.ToolSurface{Extra: allModelDecls(env)}
	if delegationEnabled() {
		s.Extra = append(s.Extra, delegateDeclaration())
	}
	if geminiAPIToolsEnabled() {
		_, cliAvail := gemapi.CLIAvailable(os.Getenv("GEMINI_API_BIN"))
		s.Extra = append(s.Extra, tools.GemAPIDeclarations(cliAvail)...)
	}
	if v, err := r.Get("tools.surface"); err == nil && v == "bash-only" {
		s.BashOnly = true
	}
	if v, err := r.Get("tools.choice"); err == nil && v == string(tools.ChoiceValidated) {
		s.Choice = tools.ChoiceValidated
	}
	s.HidePlan = !planOffering().Offer(modelID)
	return s
}

// planOffering is the per-model update_plan policy (PLAN-2): plan.offer is the
// default and plan.offer_models overrides it per model id.
func planOffering() *plan.Offering {
	r := configResolver()
	def := true
	if v, err := r.Get("plan.offer"); err == nil && v == "false" {
		def = false
	}
	o := plan.NewOffering(def)
	if v, err := r.Get("plan.offer_models"); err == nil {
		for _, pair := range strings.Split(v, ",") {
			id, on, ok := strings.Cut(strings.TrimSpace(pair), "=")
			if !ok || strings.TrimSpace(id) == "" {
				continue
			}
			if b, err := strconv.ParseBool(strings.TrimSpace(on)); err == nil {
				o.Set(strings.TrimSpace(id), b)
			}
		}
	}
	return o
}

// runBudget is the run's bounds (LOOP-4): turns, tokens, dollars and
// wall-clock minutes, each 0 for unlimited. Positive values never truncate to 0
// so a fractional cap cannot silently disable enforcement.
func runBudget() gloop.Budget {
	r := configResolver()
	num := func(key string) float64 {
		v, err := r.Get(key)
		if err != nil {
			return 0
		}
		f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || f <= 0 {
			return 0
		}
		return f
	}
	intCap := func(key string) int {
		f := num(key)
		if f <= 0 {
			return 0
		}
		n := int(math.Ceil(f))
		if n < 1 {
			return 1
		}
		return n
	}
	wall := time.Duration(0)
	if wm := num("budget.wall_minutes"); wm > 0 {
		wall = time.Duration(wm * float64(time.Minute))
		if wall <= 0 {
			wall = time.Millisecond
		}
	}
	return gloop.Budget{
		MaxTurns:   intCap("budget.turns"),
		MaxTokens:  intCap("budget.tokens"),
		MaxDollars: num("budget.dollars"),
		MaxWall:    wall,
	}
}

// modelPrice is the registry price for modelID, nil when the model is unknown
// (then a dollar budget cannot be enforced, and the loop says so).
func modelPrice(modelID string) *model.Price {
	if m, ok := model.NewRegistry().Get(modelID); ok {
		p := m.Price
		return &p
	}
	return nil
}

// phaseThinking is the per-phase thinking levels (LOOP-8); a phase left empty
// uses the session's level.
func phaseThinking() map[gloop.Phase]model.ThinkingLevel {
	r := configResolver()
	out := map[gloop.Phase]model.ThinkingLevel{}
	for phase, key := range map[gloop.Phase]string{gloop.PhasePlan: "thinking.plan", gloop.PhaseAct: "thinking.act", gloop.PhaseVerify: "thinking.verify"} {
		if v, err := r.Get(key); err == nil && v != "" {
			out[phase] = model.ThinkingLevel(v)
		}
	}
	return out
}

// timeSignals reports whether loop.time_signals is on (LOOP-9).
func timeSignals() bool {
	v, err := configResolver().Get("loop.time_signals")
	return err == nil && v == "true"
}

// retryPolicy is the per-call retry cap from model.retries (MODEL-8), on the
// default backoff.
func retryPolicy() *model.RetryPolicy {
	p := model.DefaultRetryPolicy
	if v, err := configResolver().Get("model.retries"); err == nil {
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n >= 0 {
			p.MaxRetries = n
		}
	}
	return &p
}

// configureRun applies the config-driven settings to an assembled loop.
// autonomous selects the headless prompt variant whose hash is recorded
// (PROMPT-6).
func configureRun(l *runtime.Loop, surface runtime.ToolSurface, modelID string, autonomous bool) {
	l.Exec.AllowedTools = surface.AllowedTools()
	l.Price = modelPrice(modelID)
	l.PhaseThinking = phaseThinking()
	l.TimeSignals = timeSignals()
	l.PromptHash = prompt.Hash(autonomous)
}
