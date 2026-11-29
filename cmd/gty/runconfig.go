package main

import (
	"fmt"
	"io"
	"math"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/fledgeling-co/gravity/internal/account"
	gctx "github.com/fledgeling-co/gravity/internal/ctx"
	"github.com/fledgeling-co/gravity/internal/edit"
	"github.com/fledgeling-co/gravity/internal/gemapi"
	gloop "github.com/fledgeling-co/gravity/internal/loop"
	"github.com/fledgeling-co/gravity/internal/memory"
	"github.com/fledgeling-co/gravity/internal/model"
	"github.com/fledgeling-co/gravity/internal/plan"
	"github.com/fledgeling-co/gravity/internal/prompt"
	"github.com/fledgeling-co/gravity/internal/runtime"
	"github.com/fledgeling-co/gravity/internal/sandbox"
	"github.com/fledgeling-co/gravity/internal/tools"
	"github.com/fledgeling-co/gravity/internal/workspace"
)

// The run's settings read from config: the tool surface (TOOL-6, TOOL-7,
// PLAN-2), the budgets (LOOP-4), per-phase thinking (LOOP-8) and time signals
// (LOOP-9). Every run path — headless, the TUI, subagents — reads them here, so
// a setting cannot apply to one path and silently not another.

func geminiAPIToolsEnabled() bool       { return setting("tools.gemini_api") == "true" }
func lspEnabled() bool                  { return setting("lsp.enabled") != "false" }
func memoryEnabled() bool               { return setting("memory.enabled") != "false" }
func collapsePassingTestsEnabled() bool { return setting("test_output.collapse_passing") != "false" }
func fastRoutingEnabled() bool          { return setting("routing.fast") == "true" }
func zdrOnlyEnabled() bool              { return setting("routing.zdr_only") == "true" }
func fastRoutingEnabledIn(dir string) bool {
	return settingIn(dir, "routing.fast") == "true"
}
func zdrOnlyEnabledIn(dir string) bool { return settingIn(dir, "routing.zdr_only") == "true" }
func autoResumeEnabled() bool          { return setting("auth.auto_resume_on_reset") == "true" }
func codemodeEnabled() bool            { return CodeModeEnabled(configResolver()) }

// autoReviewerModeIn resolves policy.auto_reviewer (POL-3) against workspace dir.
func autoReviewerModeIn(dir string) string {
	switch settingIn(dir, "policy.auto_reviewer") {
	case "false":
		return "false"
	case "all":
		return "all"
	default:
		return "crossing"
	}
}

// compactOptions resolves CTX-11 compaction config keys.
func compactOptions() gctx.CompactOptions {
	opts := gctx.DefaultCompactOptions()
	r := configResolver()
	if r == nil {
		return opts
	}
	if v, err := r.Get("context.auto_compact"); err == nil && strings.TrimSpace(v) == "false" {
		opts.AutoCompact = false
	}
	if v, err := r.Get("context.compact_threshold_pct"); err == nil {
		if n, perr := strconv.Atoi(strings.TrimSpace(v)); perr == nil && n >= 1 && n <= 100 {
			opts.ThresholdPct = n
		}
	}
	if v, err := r.Get("context.working_view_tokens"); err == nil {
		if n, perr := strconv.Atoi(strings.TrimSpace(v)); perr == nil && n > 0 {
			opts.WorkingViewTokens = n
		}
	}
	return opts
}

// runSurface is the tool surface for a run on modelID.
func runSurface(env *runtime.Environment, modelID string) runtime.ToolSurface {
	r := configResolver()
	s := runtime.ToolSurface{
		Extra:            allModelDecls(env),
		AllowedFilter:    append([]string(nil), runAllowedTools...),
		DisallowedFilter: append([]string(nil), runDisallowedTools...),
	}
	if lspEnabled() {
		s.Extra = append(s.Extra, edit.LSPQueryDeclaration())
	}
	if memoryEnabled() {
		s.Extra = append(s.Extra, memory.MemoryToolDeclarations()...)
	}
	if delegationEnabled() {
		s.Extra = append(s.Extra, delegateDeclaration())
	}
	if decl, ok := CodeModeToolDeclaration(codemodeEnabled()); ok {
		s.Extra = append(s.Extra, decl)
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

// configuredTools returns the active tool surface for the current configuration
// and CLI tool filters without spawning background LSP or MCP subprocesses
// (CLI-4, TOOL-1/7, EDIT-12, MEM-1, EXT-14, GAPI-1).
func configuredTools() []tools.Tool {
	r := configResolver()
	bashOnly := false
	if v, err := r.Get("tools.surface"); err == nil && v == "bash-only" {
		bashOnly = true
	}
	hidePlan := !planOffering().Offer(defaultModelID())
	allowSet := make(map[string]bool, len(runAllowedTools))
	for _, n := range runAllowedTools {
		if n = strings.TrimSpace(n); n != "" {
			allowSet[n] = true
		}
	}
	denySet := make(map[string]bool, len(runDisallowedTools))
	for _, n := range runDisallowedTools {
		if n = strings.TrimSpace(n); n != "" {
			denySet[n] = true
		}
	}
	permitted := func(name string) bool {
		if len(allowSet) > 0 && !allowSet[name] {
			return false
		}
		if len(denySet) > 0 && denySet[name] {
			return false
		}
		return true
	}
	isBashOnlyTool := func(name string) bool {
		for _, n := range tools.BashOnlyTools {
			if n == name {
				return true
			}
		}
		return false
	}
	oneLine := func(s string) string {
		return strings.Join(strings.Fields(s), " ")
	}

	var out []tools.Tool
	delOn := delegationEnabled()
	webOn := webSearchEnabled()
	for _, t := range tools.Core().All() {
		if bashOnly && !isBashOnlyTool(t.Name) {
			continue
		}
		if hidePlan && t.Name == "update_plan" {
			continue
		}
		if !webOn && t.Source == tools.SourceGeminiBuiltin {
			continue
		}
		if t.Name == "delegate" && delOn {
			t.Gating = tools.GatingPolicy
		}
		if !permitted(t.Name) {
			continue
		}
		out = append(out, t)
	}
	if bashOnly {
		return out
	}
	appendIfPermitted := func(t tools.Tool) {
		if permitted(t.Name) {
			out = append(out, t)
		}
	}
	if lspEnabled() {
		decl := edit.LSPQueryDeclaration()
		appendIfPermitted(tools.Tool{
			Name:        decl.Name,
			Description: oneLine(decl.Description),
			Gating:      tools.GatingAlways,
			Source:      tools.SourceCore,
		})
	}
	if memoryEnabled() {
		for _, decl := range memory.MemoryToolDeclarations() {
			gating := tools.GatingAlways
			if decl.Name == "save_memory" {
				gating = tools.GatingPolicy
			}
			appendIfPermitted(tools.Tool{
				Name:        decl.Name,
				Description: oneLine(decl.Description),
				Gating:      gating,
				Source:      tools.SourceCore,
			})
		}
	}
	if decl, ok := CodeModeToolDeclaration(codemodeEnabled()); ok {
		appendIfPermitted(tools.Tool{
			Name:        decl.Name,
			Description: oneLine(decl.Description),
			Gating:      tools.GatingPolicy,
			Source:      tools.SourceCore,
		})
	}
	if geminiAPIToolsEnabled() {
		_, cliAvail := gemapi.CLIAvailable(os.Getenv("GEMINI_API_BIN"))
		for _, decl := range tools.GemAPIDeclarations(cliAvail) {
			appendIfPermitted(tools.Tool{
				Name:        decl.Name,
				Description: oneLine(decl.Description),
				Gating:      tools.GatingPolicy,
				Source:      tools.SourceGeminiAPI,
			})
		}
	}
	return out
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
func runBudget() gloop.Budget { return runBudgetIn("") }

// runBudgetIn is runBudget resolved against workspace dir's settings layers.
func runBudgetIn(dir string) gloop.Budget {
	r := configResolverFor(dir)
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
	l.Exec.DisallowedTools = surface.DisallowedTools()
	l.Price = modelPrice(modelID)
	l.PhaseThinking = phaseThinking()
	l.TimeSignals = timeSignals()
	l.PromptHash = prompt.Hash(autonomous)
	opts := compactOptions()
	l.CompactOpts = &opts
	l.ViewBudget = opts.EffectiveBudget()
	l.Exec.CollapsePassingTests = collapsePassingTestsEnabled()
	if autoResumeEnabled() {
		l.AutoResume = &account.AutoResumeOptions{Enabled: true}
	}
}

// newLSPPoolForExecutor constructs a lazy sandboxed multi-language LSPPool
// (zero subprocess spawns at creation, PERF-3) when lsp.enabled is true.
func newLSPPoolForExecutor(exec *runtime.Executor) *edit.LSPPool {
	if exec == nil || exec.WS == nil || !lspEnabled() {
		return nil
	}
	srvs := lspServers()
	if len(srvs) == 0 {
		return nil
	}
	return edit.NewLSPPool(edit.LSPPoolConfig{
		WorkspaceRoot: exec.WS.Root,
		Servers:       srvs,
		Sandbox: edit.LSPSandboxOptions{
			Enforce:   true,
			Outcome:   sandbox.Outcome{State: exec.Sandbox, CommandsAllowed: exec.CommandRefusal == nil},
			Workspace: exec.WS.Root,
			Home:      exec.Home,
		},
		Redactor: exec.Redactor,
	})
}

// applySystemPromptOverrides applies `--system-prompt-file` and
// `--append-system-prompt` (CLI-9) once before turn 0, keeping the system
// prefix byte-stable for the entire session (CTX-1).
func applySystemPromptOverrides(base, filePath, appendText string) (string, error) {
	out := base
	if strings.TrimSpace(filePath) != "" {
		data, err := os.ReadFile(filePath)
		if err != nil {
			return "", fmt.Errorf("read --system-prompt-file %q: %w", filePath, err)
		}
		out = string(data)
	}
	if strings.TrimSpace(appendText) != "" {
		if strings.TrimSpace(out) == "" {
			out = appendText
		} else {
			out = out + "\n\n" + appendText
		}
	}
	return out, nil
}

// wireWave2Loop attaches Wave 2 runtime capabilities onto l: `--add-dir`
// MultiWorkspace (WS-7), persistent memory store + turn-0 `<persistent_memory>`
// block (MEM-1), lazy sandboxed LSPPool (EDIT-11/12, unless sharedPool is
// already supplied), and `--system-prompt-file` / `--append-system-prompt`.
// Returns a cleanup func closing any pool created by this call.
func wireWave2Loop(l *runtime.Loop, cwd string, extraDirs []string, sharedPool *edit.LSPPool) (func(), error) {
	if l == nil || l.Exec == nil {
		return func() {}, nil
	}
	if sys, err := applySystemPromptOverrides(l.System, runSystemPromptFile, runAppendSystemPrompt); err != nil {
		return func() {}, err
	} else {
		l.System = sys
		if sys != "" {
			l.PromptHash = prompt.HashText(sys)
		}
	}
	if len(extraDirs) > 0 {
		mw, err := workspace.NewMultiWithHome(cwd, l.Exec.Home, extraDirs...)
		if err != nil {
			return func() {}, err
		}
		l.Exec.MultiWS = mw
		if l.Exec.Edit != nil {
			l.Exec.Edit.MultiWS = mw
		}
	}
	if memoryEnabled() {
		if store, err := openMemoryStore(cwd, l.Exec.Redactor); err == nil {
			l.Exec.Memory = store
			if block, rerr := store.RenderForUserTurn(memory.DefaultMaxRenderBytes); rerr == nil && block != "" {
				l.MemoryBlock = block
			}
		}
	}
	if codemodeEnabled() {
		l.Exec.CodeMode = NewCodeModeRunner(
			cwd,
			l.Exec.Home,
			sandbox.Outcome{State: l.Exec.Sandbox, CommandsAllowed: l.Exec.CommandRefusal == nil},
			l.Exec,
			l.Mode,
			l.Policy,
			true,
		)
	}
	if sharedPool != nil {
		l.Exec.LSPPool = sharedPool
		return func() {}, nil
	}
	if pool := newLSPPoolForExecutor(l.Exec); pool != nil {
		l.Exec.LSPPool = pool
		return func() { _ = pool.Close() }, nil
	}
	return func() {}, nil
}

// resolveModelIDWithNotice applies near-miss slug auto-correction against the
// model registry (MODEL-14), printing a notice to errW when corrected.
func resolveModelIDWithNotice(rawID string, errW io.Writer) string {
	rawID = strings.TrimSpace(rawID)
	if rawID == "" || strings.Contains(rawID, "/") {
		return rawID
	}
	reg := model.NewRegistry()
	list := reg.List()
	known := make([]string, 0, len(list))
	for _, m := range list {
		known = append(known, m.ID)
	}
	res := model.ResolveModelSlug(rawID, known)
	if res.AutoCorrected {
		if errW != nil && res.Notice != "" {
			fmt.Fprintln(errW, "gty:", res.Notice)
		}
		return res.Resolved
	}
	return rawID
}

// resolveFastRouting adjusts modelID and thinking level when `/fast` or `--fast`
// is active (MODEL-14).
func resolveFastRouting(modelID string, think model.ThinkingLevel, fast bool) (string, model.ThinkingLevel) {
	if !fast {
		return modelID, think
	}
	req, _ := model.ApplyFastRouting(model.Request{
		Model:  modelID,
		Config: model.GenerationConfig{Thinking: think},
	}, model.NewRegistry(), true, true)
	return req.Model, req.Config.Thinking
}

// resolveGatewayEndpoint returns the gateway base URL, API key, and whether it
// should use the OpenAI-compatible / OpenRouter transport (MODEL-14).
func resolveGatewayEndpoint() (baseURL, apiKey string, openAICompat bool) {
	baseURL = strings.TrimSpace(os.Getenv("AI_GATEWAY_URL"))
	apiKey = strings.TrimSpace(os.Getenv("AI_GATEWAY_API_KEY"))
	if baseURL == "" {
		if orKey := strings.TrimSpace(os.Getenv("OPENROUTER_API_KEY")); orKey != "" {
			return "https://openrouter.ai/api/v1", orKey, true
		}
		return "", apiKey, false
	}
	if strings.EqualFold(strings.TrimSpace(os.Getenv("AI_GATEWAY_PROTOCOL")), "openai") {
		return baseURL, apiKey, true
	}
	low := strings.ToLower(baseURL)
	if strings.Contains(low, "openrouter.ai") ||
		strings.Contains(low, "api.openai.com") ||
		strings.HasSuffix(strings.TrimRight(low, "/"), "/v1") ||
		strings.Contains(low, "/chat/completions") {
		return baseURL, apiKey, true
	}
	return baseURL, apiKey, false
}

// checkZDRForBackend enforces Zero Data Retention fail-closed (MODEL-14) before
// sending any model request, returning AIP-193 ZDR_UNAVAILABLE when unsupported.
func checkZDRForBackend(zdr bool, backend string, mode account.Mode, gatewayURL string, openAICompat bool) error {
	if !zdr {
		return nil
	}
	caps := model.ZDRCapabilities{
		Endpoint: gatewayURL,
	}
	switch {
	case backend == "gateway":
		caps.Backend = model.BackendGateway
		caps.GatewayEnforces = openAICompat
	case mode == account.Subscription:
		caps.Backend = model.BackendSubscription
	default:
		caps.Backend = model.BackendAPIKey
		caps.Endpoint = apiHost()
	}
	if err := model.CheckZDR(true, caps); err != nil {
		return err
	}
	return nil
}
