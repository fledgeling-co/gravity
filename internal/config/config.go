// Package config resolves Gravity's settings with one precedence order (CFG-1):
// a command-line flag, then an environment variable, then the repo file, then
// the active user configuration, then the built-in default. Every resolved value
// carries the layer that set it (CFG-4), an unknown key is an error rather than
// silently ignored (CFG-4), and a value that looks like a secret is refused with
// the auth command to use instead (CFG-5, SEC-1).
//
// Security-sensitive keys (permission mode, sandbox mode, budgets) follow the
// PRD's repo-narrows-user rule (CFG-3): the repo file — which ships with a cloned
// workspace and is therefore untrusted — may only make them STRICTER than the
// trusted layers decide, never looser. A workspace cannot disable the sandbox or
// switch the agent to auto-approve.
//
// The registry is the source of truth for which keys exist and their defaults;
// subsystems register their keys here as they land.
package config

import (
	"fmt"
	"math"
	"os"
	"sort"
	"strconv"
	"strings"

	"github.com/fledgeling-co/gravity/internal/errs"
	"github.com/fledgeling-co/gravity/internal/redact"
)

// Layer is a precedence layer, lowest number = highest precedence (CFG-1).
type Layer int

const (
	LayerFlag Layer = iota
	LayerEnv
	LayerRepo
	LayerUser
	LayerDefault
)

func (l Layer) String() string {
	switch l {
	case LayerFlag:
		return "flag"
	case LayerEnv:
		return "env"
	case LayerRepo:
		return "repo"
	case LayerUser:
		return "user"
	default:
		return "default"
	}
}

// Spec describes a known setting (CFG-4): its default, a one-line doc, and
// optional constraints. Enum (ordered loosest→strictest) restricts the allowed
// values; Sensitive marks a security boundary the repo layer may only tighten.
type Spec struct {
	Default   string
	Doc       string
	Enum      []string // allowed values, ordered loosest→strictest; empty = any
	Sensitive bool     // repo layer may only make it stricter (CFG-3, SEC)
}

// registry is every known key. An unknown key is an error (CFG-4).
var registry = map[string]Spec{
	"model.default":  {Default: "", Doc: "default model id; empty means the backend's default (MODEL-11)"},
	"thinking.level": {Default: "", Doc: "the session's thinking level; empty uses the model's own default (MODEL-5)", Enum: []string{"", "xhigh", "high", "medium", "low"}, Sensitive: true},
	"permission.mode": {Default: "ask", Doc: "permission mode (§12.2)", Sensitive: true,
		Enum: []string{"auto", "accept-edits", "ask", "plan"}}, // loosest→strictest
	"sandbox.mode": {Default: "auto", Doc: "sandbox (SBX)", Sensitive: true,
		Enum: []string{"none", "host", "partial", "auto", "bwrap"}}, // loosest→strictest
	"concurrency.max":          {Default: "4", Doc: "max concurrent in-flight model calls (MODEL-13)"},
	"mcp.idle_timeout_minutes": {Default: "10", Doc: "stop idle stdio MCP servers after N minutes (EXT-2)", Sensitive: true},
	"budget.tokens":            {Default: "0", Doc: "per-run token budget; 0 is unlimited (MODEL-7)", Sensitive: true},
	"budget.dollars":           {Default: "0", Doc: "per-run dollar budget; 0 is unlimited (MODEL-7)", Sensitive: true},
	"tui.splash":               {Default: "true", Doc: "play the launch sequence on an interactive start (TUI-19)", Enum: []string{"true", "false"}},
	"theme":                    {Default: "auto", Doc: "colour theme (TUI-3)", Enum: []string{"auto", "light", "dark"}},
	"telemetry":                {Default: "false", Doc: "export OpenTelemetry traces to a user endpoint (SEC-4); off by default", Enum: []string{"true", "false"}, Sensitive: true},
	"tools.web_search":         {Default: "true", Doc: "declare the Gemini built-in google_search and url_context tools so the model can search the web (TOOL-3)", Enum: []string{"true", "false"}, Sensitive: true},
	"agents.enabled":           {Default: "false", Doc: "declare the delegate tool so the model can spawn subagents (AGENT-1/5); off by default", Enum: []string{"true", "false"}, Sensitive: true},
	"redact.env":               {Default: "", Doc: "comma-separated environment variables whose values are redacted from tool output, the session log and traces (SEC-2)", Sensitive: true},
	"budget.turns":             {Default: "50", Doc: "per-run turn budget (LOOP-4)", Sensitive: true},
	"budget.wall_minutes":      {Default: "0", Doc: "per-run wall-clock budget in minutes; 0 is unlimited (LOOP-4)", Sensitive: true},
	"failover":                 {Default: "", Doc: "ordered account ids to fail over to when the active one hits a limit (AUTH-13)", Sensitive: true},
	"loop.time_signals":        {Default: "false", Doc: "append elapsed time to tool results when a wall-clock budget is set (LOOP-9)", Enum: []string{"true", "false"}},
	"tools.surface":            {Default: "full", Doc: "the tools declared to the model: full, or bash-only (run_command and view_file) (TOOL-7)", Enum: []string{"full", "bash-only"}, Sensitive: true},
	"tools.choice":             {Default: "auto", Doc: "function-calling mode: auto, or validated so arguments match the schema (TOOL-6)", Enum: []string{"auto", "validated"}, Sensitive: true},
	"model.retries":            {Default: "4", Doc: "retries of a model call after a 429, 500, 503 or 504, with exponential backoff; 0 disables them (MODEL-8)", Sensitive: true},
	"plan.offer":               {Default: "true", Doc: "offer the update_plan tool by default (PLAN-2)", Enum: []string{"true", "false"}},
	"subscription.drive_agy":   {Default: "true", Doc: "on the subscription path, drive the real agy binary over ACP so the request to Google is genuinely agy's rather than reconstructed (MODEL-9); false uses the direct subscription transport with Gravity's own prompt and tools", Enum: []string{"false", "true"}, Sensitive: true},
	"tools.gemini_api":         {Default: "false", Doc: "declare the Gemini API tools (gemini_research, gemini_analyze, gemini_generate, gemini_image, gemini_files, and CLI media tools) to the model; off by default because they spend credit (GAPI-1/2)", Enum: []string{"true", "false"}, Sensitive: true},
	"policy.auto_reviewer":     {Default: "crossing", Doc: "POL-3 auto-mode reviewer scope: crossing (PRD §12.2: sandboxed local commands run; anything crossing or outside the sandbox is reviewed), all (every command), or false (off)", Enum: []string{"false", "crossing", "all"}, Sensitive: true},
	"plan.offer_models":        {Default: "", Doc: "per-model update_plan offering, e.g. gemini-4-neon=false,gemini-4-argon=true (PLAN-2)"},
	"thinking.plan":            {Default: "", Doc: "thinking level while planning (the run's first call, or plan mode); empty uses the session level (LOOP-8)", Enum: []string{"", "xhigh", "high", "medium", "low"}, Sensitive: true},
	"thinking.act":             {Default: "", Doc: "thinking level while acting; empty uses the session level (LOOP-8)", Enum: []string{"", "xhigh", "high", "medium", "low"}, Sensitive: true},
	"thinking.verify":          {Default: "", Doc: "thinking level after an edit, while the change is unverified; empty uses the session level (LOOP-8)", Enum: []string{"", "xhigh", "high", "medium", "low"}, Sensitive: true},

	// Wave 1–2 pre-registered settings (PRD v2 §3, §8.2).
	"ui.set_window_title":             {Default: "true", Doc: "update the terminal window title via OSC 0/2 with the active repo or session title (SESS-8)", Enum: []string{"true", "false"}},
	"ui.statusline_command":           {Default: "", Doc: "optional user-only command run with a 200ms timeout to render custom statusline text (TUI-28)", Sensitive: true},
	"ui.key_mode":                     {Default: "default", Doc: "composer input editing keybindings: default or vim (TUI-32)", Enum: []string{"default", "vim"}},
	"ui.prompt_suggestions":           {Default: "false", Doc: "opt-in predictive next-prompt ghost text suggestions; off by default to avoid extra token spend (TUI-32)", Enum: []string{"true", "false"}, Sensitive: true},
	"notifications.mode":              {Default: "auto", Doc: "completion and approval alert transport: desktop, auto, bell, or off (TUI-27)", Enum: []string{"desktop", "auto", "bell", "off"}, Sensitive: true},
	"notifications.sound":             {Default: "false", Doc: "play an audible sound with completion and approval alerts (TUI-27)", Enum: []string{"true", "false"}, Sensitive: true},
	"notifications.min_seconds":       {Default: "15", Doc: "minimum turn duration in seconds before emitting a completion notification (TUI-27)"},
	"skills.discover_other_harnesses": {Default: "false", Doc: "opt-in discovery of skills from ~/.claude/skills and ~/.gemini/skills (EXT-13)", Enum: []string{"true", "false"}, Sensitive: true},
	"skills.extra_dirs":               {Default: "", Doc: "user-only comma-separated extra directories scanned for SKILL.md skills (EXT-13)", Sensitive: true},
	"context.auto_compact":            {Default: "true", Doc: "automatically compact conversation history when working view nears budget (CTX-11)", Enum: []string{"false", "true"}, Sensitive: true},
	"context.compact_threshold_pct":   {Default: "80", Doc: "working-view fill percentage (1..100) that triggers auto-compaction (CTX-11)", Sensitive: true},
	"context.working_view_tokens":     {Default: "128000", Doc: "target working-view token budget before compaction (CTX-11)", Sensitive: true},
	"auth.auto_resume_on_reset":       {Default: "false", Doc: "automatically resume a rate-limited turn when single-account quota resets (MODEL-14)", Enum: []string{"true", "false"}, Sensitive: true},
	"memory.enabled":                  {Default: "true", Doc: "load and expose cross-project and per-repo persistent memory (MEM-1)", Enum: []string{"true", "false"}, Sensitive: true},
	"memory.auto_save":                {Default: "false", Doc: "automatically extract and persist durable facts to memory after turns (MEM-1)", Enum: []string{"true", "false"}, Sensitive: true},
	"routing.fast":                    {Default: "false", Doc: "prefer low-latency fast tier or reduced thinking effort (MODEL-14)", Enum: []string{"true", "false"}},
	"routing.zdr_only":                {Default: "false", Doc: "require zero-data-retention model endpoints and fail closed otherwise (MODEL-14)", Enum: []string{"false", "true"}, Sensitive: true},
	"lsp.enabled":                     {Default: "true", Doc: "enable sandboxed multi-language LSP diagnostics and symbol queries (EDIT-11, EDIT-12)", Enum: []string{"true", "false"}, Sensitive: true},
	"test_output.collapse_passing":    {Default: "true", Doc: "collapse verbose passing-test lines on exit 0 while keeping failures and artifact links (CTX-12)", Enum: []string{"true", "false"}},

	// Wave 3 pre-registered settings (PRD v2 §3, §8.2).
	"voice.enabled":           {Default: "false", Doc: "enable voice push-to-talk audio transcription (VOICE-1); off by default", Enum: []string{"true", "false"}, Sensitive: true},
	"codemode.enabled":        {Default: "false", Doc: "enable sandboxed multi-tool code-mode execution (EXT-14); off by default", Enum: []string{"true", "false"}, Sensitive: true},
	"schedule.max_iterations": {Default: "10", Doc: "maximum iterations for a scheduled recurring task (AUTO-1)", Sensitive: true},
	"media.max_attachment_mb": {Default: "20", Doc: "maximum multimodal attachment size in megabytes (MEDIA-1)", Sensitive: true},
}

// Register adds a key to the schema. It panics on a duplicate, a programmer
// error caught at init.
func Register(key string, spec Spec) {
	if _, dup := registry[key]; dup {
		panic("config: duplicate key " + key)
	}
	registry[key] = spec
}

// Known reports whether key is in the schema.
func Known(key string) bool { _, ok := registry[key]; return ok }

// Keys returns every known key, sorted.
func Keys() []string {
	out := make([]string, 0, len(registry))
	for k := range registry {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Resolved is a value plus the layer that set it (CFG-4).
type Resolved struct {
	Key    string
	Value  string
	Source Layer
}

// Resolver holds the non-default layers. Env is read from the process unless
// overridden (useful for tests). Build one with New and set the file layers.
type Resolver struct {
	flags map[string]string
	repo  map[string]string
	user  map[string]string
	env   func(string) string
}

// New builds a resolver reading the real environment.
func New() *Resolver {
	return &Resolver{
		flags: map[string]string{},
		repo:  map[string]string{},
		user:  map[string]string{},
		env:   os.Getenv,
	}
}

// WithEnv replaces the environment lookup (for tests).
func (r *Resolver) WithEnv(f func(string) string) *Resolver { r.env = f; return r }

// SetFlag, SetRepo, SetUser populate a layer directly. They do not validate;
// that is Set's job (the user-facing write path). A value an input layer carries
// that fails its enum is ignored during resolution (defence for file layers).
func (r *Resolver) SetFlag(key, val string) { r.flags[key] = val }
func (r *Resolver) SetRepo(key, val string) { r.repo[key] = val }
func (r *Resolver) SetUser(key, val string) { r.user[key] = val }

// EnvKey is the environment variable for a config key: GRAVITY_ + UPPER_SNAKE.
func EnvKey(key string) string {
	return "GRAVITY_" + strings.ToUpper(strings.NewReplacer(".", "_", "-", "_").Replace(key))
}

// isIntBudget reports whether key is an integer-valued budget (0 = unlimited,
// positive integers >= 1 only). Rejecting fractions prevents a repo file from
// passing e.g. 0.5 as "stricter" and truncating to 0 (unlimited) at runtime.
func isIntBudget(key string) bool {
	return key == "budget.turns" || key == "budget.tokens"
}

// validValue reports whether v is allowed for the key's spec (enum, numeric, retry, and budget checks).
func validValue(key string, spec Spec, v string) bool {
	if strings.ContainsAny(v, "\r\n\x00") {
		return false
	}
	s := strings.TrimSpace(v)
	if isIntBudget(key) || key == "model.retries" || key == "notifications.min_seconds" {
		n, err := strconv.ParseInt(s, 10, 64)
		return err == nil && n >= 0
	}
	if key == "concurrency.max" {
		n, err := strconv.ParseInt(s, 10, 64)
		return err == nil && n >= 1 && n <= 64
	}
	if key == "mcp.idle_timeout_minutes" {
		n, err := strconv.ParseInt(s, 10, 64)
		return err == nil && n >= 1 && n <= 1440
	}
	if key == "context.compact_threshold_pct" {
		n, err := strconv.ParseInt(s, 10, 64)
		return err == nil && n >= 1 && n <= 100
	}
	if key == "context.working_view_tokens" || key == "schedule.max_iterations" || key == "media.max_attachment_mb" {
		n, err := strconv.ParseInt(s, 10, 64)
		return err == nil && n > 0
	}
	if strings.HasPrefix(key, "budget.") {
		n, err := strconv.ParseFloat(s, 64)
		if err != nil || math.IsNaN(n) || math.IsInf(n, 0) || n < 0 {
			return false
		}
		// Reject tiny positive wall-minute fractions that would truncate below 1ms.
		if key == "budget.wall_minutes" && n > 0 && n*60_000 < 1 {
			return false
		}
		return true
	}
	if len(spec.Enum) == 0 {
		return true
	}
	for _, allowed := range spec.Enum {
		if v == allowed {
			return true
		}
	}
	return false
}

// Resolve returns the value of key and the layer it came from (CFG-1, CFG-4).
// For a sensitive key the repo layer may only tighten the trusted result (CFG-3).
func (r *Resolver) Resolve(key string) (Resolved, error) {
	spec, ok := registry[key]
	if !ok {
		return Resolved{}, errs.New(errs.ReasonUnknownConfigKey, "unknown config key "+key,
			map[string]string{"key": key})
	}

	// Trusted resolution: flag > env > user > default (the repo layer excluded).
	trusted := Resolved{key, spec.Default, LayerDefault}
	if v, ok := r.flags[key]; ok && validValue(key, spec, v) {
		trusted = Resolved{key, v, LayerFlag}
	} else if v := r.env(EnvKey(key)); v != "" && validValue(key, spec, v) {
		trusted = Resolved{key, v, LayerEnv}
	} else if v, ok := r.user[key]; ok && validValue(key, spec, v) {
		trusted = Resolved{key, v, LayerUser}
	}

	// CFG-1: explicit flag and env layers always outrank repo, user, and default.
	if trusted.Source == LayerFlag || trusted.Source == LayerEnv {
		return trusted, nil
	}
	rv, hasRepo := r.repo[key]
	if !hasRepo || !validValue(key, spec, rv) {
		return trusted, nil
	}
	if spec.Sensitive {
		// CFG-3: the repo layer may only make a security-sensitive key stricter
		// than the user/default layer.
		if repoStricter(key, spec, rv, trusted.Value) {
			return Resolved{key, rv, LayerRepo}, nil
		}
		return trusted, nil
	}
	// Non-sensitive: the repo layer outranks user/default.
	return Resolved{key, rv, LayerRepo}, nil
}

// repoStricter reports whether repo value rv is strictly stricter than the
// trusted value tv for a sensitive key. Enum keys compare by position
// (loosest→strictest); model.retries treats smaller non-negative integers
// (down to 0) as stricter; numeric budgets compare positively with 0 = unlimited
// = loosest (integer budgets reject fractions; non-positive or non-finite values
// are never stricter). Non-enum, non-numeric sensitive keys (such as redact.env
// or failover) cannot be overridden by repo.
func repoStricter(key string, spec Spec, rv, tv string) bool {
	if isThinkingKey(key) {
		if rv == "" {
			return false
		}
		if tv == "" {
			return rv == "low"
		}
		return thinkingRank(rv) > thinkingRank(tv)
	}
	if len(spec.Enum) > 0 {
		ri, ti := enumRank(spec.Enum, rv), enumRank(spec.Enum, tv)
		return ri > ti
	}
	if key == "model.retries" {
		rn, err1 := strconv.ParseInt(strings.TrimSpace(rv), 10, 64)
		tn, err2 := strconv.ParseInt(strings.TrimSpace(tv), 10, 64)
		return err1 == nil && err2 == nil && rn >= 0 && tn >= 0 && rn < tn
	}
	if key == "context.working_view_tokens" || key == "context.compact_threshold_pct" || key == "mcp.idle_timeout_minutes" || key == "schedule.max_iterations" || key == "media.max_attachment_mb" {
		rn, err1 := strconv.ParseInt(strings.TrimSpace(rv), 10, 64)
		tn, err2 := strconv.ParseInt(strings.TrimSpace(tv), 10, 64)
		return err1 == nil && err2 == nil && rn > 0 && tn > 0 && rn < tn
	}
	if isIntBudget(key) {
		rn, err1 := strconv.ParseInt(strings.TrimSpace(rv), 10, 64)
		tn, err2 := strconv.ParseInt(strings.TrimSpace(tv), 10, 64)
		if err1 != nil || err2 != nil || rn <= 0 || tn < 0 {
			return false
		}
		return tn == 0 || rn < tn
	}
	if !strings.HasPrefix(key, "budget.") {
		return false
	}
	// float budget (dollars, wall_minutes): smaller positive number is stricter,
	// 0 (unlimited) is loosest; negative/NaN/Inf are refused.
	rn, err1 := strconv.ParseFloat(strings.TrimSpace(rv), 64)
	tn, err2 := strconv.ParseFloat(strings.TrimSpace(tv), 64)
	if err1 != nil || err2 != nil {
		return false
	}
	if math.IsNaN(rn) || math.IsInf(rn, 0) || rn <= 0 {
		return false
	}
	if math.IsNaN(tn) || math.IsInf(tn, 0) || tn < 0 {
		return false
	}
	return tn == 0 || rn < tn
}

func enumRank(enum []string, v string) int {
	for i, e := range enum {
		if e == v {
			return i
		}
	}
	return 0 // unknown treated as loosest
}

func isThinkingKey(key string) bool {
	return key == "thinking.level" || key == "thinking.plan" || key == "thinking.act" || key == "thinking.verify"
}

func thinkingRank(v string) int {
	switch v {
	case "xhigh":
		return 0
	case "high":
		return 1
	case "medium":
		return 2
	case "low":
		return 3
	default:
		return 0
	}
}

// Get is Resolve returning just the value.
func (r *Resolver) Get(key string) (string, error) {
	res, err := r.Resolve(key)
	return res.Value, err
}

// List resolves every known key (CFG-4: the running config is inspectable).
func (r *Resolver) List() ([]Resolved, error) {
	var out []Resolved
	for _, k := range Keys() {
		res, err := r.Resolve(k)
		if err != nil {
			return nil, err
		}
		out = append(out, res)
	}
	return out, nil
}

// LooksLikeSecret reports whether a value matches a known secret shape (CFG-5).
func LooksLikeSecret(value string) bool { return redact.Matches(value) }

// Set writes a value to the user layer after validating the key, the value
// against its enum, and refusing a secret value (CFG-4, CFG-5). The caller
// persists the user layer separately.
func (r *Resolver) Set(key, value string) error {
	spec, ok := registry[key]
	if !ok {
		return errs.New(errs.ReasonUnknownConfigKey, "unknown config key "+key,
			map[string]string{"key": key})
	}
	if LooksLikeSecret(value) {
		return errs.New(errs.ReasonSecretInConfig,
			fmt.Sprintf("the value for %s looks like a secret and must not be stored in config", key),
			map[string]string{"key": key})
	}
	if !validValue(key, spec, value) {
		return errs.New(errs.ReasonInvalidConfigValue,
			fmt.Sprintf("%q is not a valid value for %s", value, key),
			map[string]string{"key": key, "allowed": strings.Join(spec.Enum, ",")})
	}
	r.user[key] = value
	return nil
}

// SetRepoChecked is SetRepo with the same validation Set applies, for loading a
// repo settings file: an invalid or secret value is refused rather than stored.
func (r *Resolver) SetRepoChecked(key, value string) error {
	spec, ok := registry[key]
	if !ok {
		return errs.New(errs.ReasonUnknownConfigKey, "unknown config key "+key, map[string]string{"key": key})
	}
	if LooksLikeSecret(value) {
		return errs.New(errs.ReasonSecretInConfig, "repo config value for "+key+" looks like a secret", map[string]string{"key": key})
	}
	if !validValue(key, spec, value) {
		return errs.New(errs.ReasonInvalidConfigValue, fmt.Sprintf("%q is not a valid value for %s", value, key),
			map[string]string{"key": key, "allowed": strings.Join(spec.Enum, ",")})
	}
	r.repo[key] = value
	return nil
}
