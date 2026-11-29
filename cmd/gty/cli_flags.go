package main

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/fledgeling-co/gravity/internal/cli"
	"github.com/fledgeling-co/gravity/internal/runtime"
	"github.com/fledgeling-co/gravity/internal/verify"
)

// Top-level CLI flag parser and flag catalogue (CLI-9).
//
// ParseTopFlags parses every existing top-level flag plus all Wave 2 scripting
// and ergonomics flags (`[prompt]`, `-i`/`--prompt-interactive`,
// `--append-system-prompt`, `--system-prompt-file`, `--json-schema`,
// `--input-format`, `--allowed-tools`, `--disallowed-tools`, `--max-turns`,
// `--max-budget-usd`, `--add-dir`, `-c`/`--continue`, `-r`/`--resume`,
// `-w`/`--worktree`, `--worktree-ref`, `--theme`, `--fast`, `--zdr`) with
// strict validation and single-source-of-truth metadata shared with
// `gty completions`.

// TopFlagSpec describes one top-level CLI flag for help and shell completions.
type TopFlagSpec struct {
	Long       string   // long name without "--" (e.g. "output-format")
	Short      string   // optional single-letter short flag without "-" (e.g. "p")
	TakesArg   bool     // whether the flag expects a value (or optional value)
	Optional   bool     // true when value is optional (e.g. -r, -w)
	Repeatable bool     // true when flag may be passed multiple times (e.g. --add-dir)
	Values     []string // static enum choices for completions, if fixed
	Help       string   // concise description
}

// TopFlagSpecs returns the canonical list of top-level flags accepted by `gty`.
func TopFlagSpecs() []TopFlagSpec {
	return []TopFlagSpec{
		{Long: "prompt", Short: "p", TakesArg: true, Help: "Run one task headless without the TUI"},
		{Long: "prompt-interactive", Short: "i", TakesArg: true, Help: "Start the interactive TUI pre-seeded with a prompt"},
		{Long: "bg", Help: "Launch a detached background session supervisor for -p/<prompt>"},
		{Long: "background", Help: "Alias for --bg (launch a detached background session supervisor)"},
		{Long: "output-format", TakesArg: true, Values: []string{"text", "json", "stream-json"}, Help: "Headless output format"},
		{Long: "format", TakesArg: true, Values: []string{"json", "yaml", "table", "value", "csv", "none"}, Help: "Subcommand output format (NAME[ATTRIBUTES](PROJECTION))"},
		{Long: "input-format", TakesArg: true, Values: []string{"text", "stream-json"}, Help: "Headless stdin format"},
		{Long: "json-schema", TakesArg: true, Help: "Inline JSON Schema or path constraining headless output"},
		{Long: "append-system-prompt", TakesArg: true, Help: "Append instructions to the system prompt"},
		{Long: "system-prompt-file", TakesArg: true, Help: "Load system prompt text from a file"},
		{Long: "allowed-tools", TakesArg: true, Repeatable: true, Help: "Comma-separated allowlist of tools to expose"},
		{Long: "disallowed-tools", TakesArg: true, Repeatable: true, Help: "Comma-separated denylist of tools to hide"},
		{Long: "max-turns", TakesArg: true, Help: "Maximum integer turns for this run"},
		{Long: "max-budget-usd", TakesArg: true, Help: "Maximum USD dollar budget for this run"},
		{Long: "add-dir", TakesArg: true, Repeatable: true, Help: "Grant explicit workspace access to an extra directory"},
		{Long: "continue", Short: "c", Help: "Resume the most recent session in this directory"},
		{Long: "resume", Short: "r", TakesArg: true, Optional: true, Help: "Resume a session by ID/title (or open picker)"},
		{Long: "worktree", Short: "w", TakesArg: true, Optional: true, Help: "Launch inside a dedicated git worktree"},
		{Long: "worktree-ref", TakesArg: true, Help: "Base git ref for a new session worktree"},
		{Long: "permission", TakesArg: true, Values: []string{"ask", "accept-edits", "auto", "plan"}, Help: "Permission mode"},
		{Long: "backend", TakesArg: true, Values: []string{"subscription", "api-key", "gateway"}, Help: "Model backend override"},
		{Long: "model", TakesArg: true, Help: "Default model override"},
		{Long: "theme", TakesArg: true, Values: []string{"auto", "light", "dark"}, Help: "TUI colour theme"},
		{Long: "fast", Help: "Prefer fast/low-latency model routing"},
		{Long: "zdr", Help: "Enforce Zero Data Retention routing (fail closed)"},
		{Long: "config", TakesArg: true, Help: "Named configuration profile for this command"},
		{Long: "verbosity", TakesArg: true, Values: verbosityValues, Help: "Diagnostic log level"},
		{Long: "log-file", TakesArg: true, Help: "Write redacted JSONL diagnostics to path"},
		{Long: "review", Help: "Run a read-only diff review pass after a passing run"},
		{Long: "attempts", TakesArg: true, Help: "Run N independent attempts (1..5)"},
		{Long: "attempts-models", TakesArg: true, Help: "Comma-separated models for multi-attempt runs"},
		{Long: "screen-reader", Help: "Linear append-only accessible transcript mode"},
		{Long: "no-sandbox", Help: "Run commands without an OS sandbox (recorded)"},
		{Long: "host-is-sandboxed", Help: "Declare an external container/VM sandbox"},
		{Long: "no-splash", Help: "Skip the TUI launch animation"},
		{Long: "version", Help: "Print version and exit"},
		{Long: "help", Short: "h", Help: "Print help and exit"},
	}
}

// TopFlags holds the structured result of parsing top-level `gty` arguments.
type TopFlags struct {
	// Headless & interactive prompt entry
	Prompt               string // -p / --prompt
	HasPrompt            bool
	InteractivePrompt    string // -i / --prompt-interactive or positional [prompt]
	HasInteractivePrompt bool
	Background           bool   // --bg / --background (opt-in detached supervisor, TUI-31)
	OutputFormat         string // --output-format (default "text")
	Format               string // --format (subcommand output format, CLI-3)
	InputFormat          string // --input-format (default "text")

	// System prompt & structured output overrides
	AppendSystemPrompt string
	SystemPromptFile   string
	JSONSchema         string

	// Tool & budget overrides
	AllowedTools    []string
	DisallowedTools []string
	MaxTurns        int // 0 means unset
	HasMaxTurns     bool
	MaxBudgetUSD    float64 // 0 means unset
	HasMaxBudgetUSD bool

	// Multi-directory & git worktrees
	AddDirs      []string
	Worktree     bool
	WorktreeName string
	WorktreeRef  string

	// Session resume
	Continue     bool
	Resume       bool
	ResumeTarget string

	// Core runtime & UI flags
	Permission      string
	Backend         string
	Model           string
	Theme           string
	Fast            *bool
	ZDR             *bool
	Config          string
	Verbosity       string
	LogFile         string
	NoSplash        bool
	NoSandbox       bool
	HostIsSandboxed bool
	ScreenReader    bool
	Review          bool
	Attempts        int
	AttemptModels   []string

	// Early-exit & subcommand routing
	Version      bool
	Help         bool
	HelpGroup    string
	IsSubcommand bool
	Rest         []string
	FlagLayer    map[string]string
}

// ParseTopFlags parses raw os.Args[1:] into a validated TopFlags struct (CLI-9).
// When the invocation targets a known subcommand group (e.g. `gty sessions ...`),
// subcommand-local flags are preserved verbatim in Rest for cli.Parse.
func ParseTopFlags(args []string) (TopFlags, error) {
	f := TopFlags{
		OutputFormat: "text",
		InputFormat:  "text",
		Verbosity:    "info",
		Attempts:     1,
		FlagLayer:    map[string]string{},
	}

	nextVal := func(flagName string, i *int) (string, error) {
		if *i+1 >= len(args) {
			return "", fmt.Errorf("%s requires a value", flagName)
		}
		*i++
		return args[*i], nil
	}

	var positionals []string
	endOfFlags := false
	subEndOfFlags := false

	for i := 0; i < len(args); i++ {
		a := args[i]

		// Once a known subcommand group has been recognised, forward all remaining
		// tokens directly to Rest, while still honoring -h/--help before `--` so
		// `gty <group> --help` and `gty <group> -h` show group help.
		if f.IsSubcommand {
			if !subEndOfFlags && a == "--" {
				subEndOfFlags = true
				f.Rest = append(f.Rest, a)
				continue
			}
			if !subEndOfFlags && (a == "-h" || a == "--help") {
				f.Help = true
				continue
			}
			if !subEndOfFlags && a == "--format" {
				v, err := nextVal("--format", &i)
				if err != nil {
					return f, err
				}
				if strings.TrimSpace(v) == "" {
					return f, fmt.Errorf("--format cannot be empty")
				}
				f.Format = v
				f.Rest = append(f.Rest, "--format="+v)
				continue
			}
			if !subEndOfFlags {
				forwarded, ok, err := f.applyTrailingGlobal(a, &i, nextVal)
				if err != nil {
					return f, err
				}
				if ok {
					f.Rest = append(f.Rest, forwarded)
					continue
				}
			}
			f.Rest = append(f.Rest, a)
			continue
		}

		if endOfFlags {
			positionals = append(positionals, a)
			continue
		}
		if a == "--" {
			endOfFlags = true
			continue
		}

		switch {
		case a == "--no-splash":
			f.NoSplash = true
		case a == "--bg" || a == "--background":
			f.Background = true
		case a == "--version" || (a == "version" && len(positionals) == 0 && len(f.Rest) == 0):
			f.Version = true
			return f, nil
		case a == "-h" || a == "--help":
			f.Help = true
		case a == "help" && len(positionals) == 0 && len(f.Rest) == 0:
			f.Help = true
			if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
				f.HelpGroup = args[i+1]
			}
			return f, nil

		// Headless & interactive prompts
		case a == "-p" || a == "--prompt" || strings.HasPrefix(a, "-p=") || strings.HasPrefix(a, "--prompt="):
			v, err := flagValue(a, &i, nextVal)
			if err != nil {
				return f, err
			}
			f.Prompt = v
			f.HasPrompt = true
		case a == "-i" || a == "--prompt-interactive" || strings.HasPrefix(a, "-i=") || strings.HasPrefix(a, "--prompt-interactive="):
			v, err := flagValue(a, &i, nextVal)
			if err != nil {
				return f, err
			}
			f.InteractivePrompt = v
			f.HasInteractivePrompt = true

		// Formats & schema
		case a == "--output-format" || strings.HasPrefix(a, "--output-format="):
			v, err := flagValue(a, &i, nextVal)
			if err != nil {
				return f, err
			}
			f.OutputFormat = v
		case a == "--format" || strings.HasPrefix(a, "--format="):
			v, err := flagValue(a, &i, nextVal)
			if err != nil {
				return f, err
			}
			if strings.TrimSpace(v) == "" {
				return f, fmt.Errorf("--format cannot be empty")
			}
			f.Format = v
			f.Rest = append(f.Rest, "--format="+v)
		case a == "--input-format" || strings.HasPrefix(a, "--input-format="):
			v, err := flagValue(a, &i, nextVal)
			if err != nil {
				return f, err
			}
			f.InputFormat = v
		case a == "--json-schema" || strings.HasPrefix(a, "--json-schema="):
			v, err := flagValue(a, &i, nextVal)
			if err != nil {
				return f, err
			}
			if strings.TrimSpace(v) == "" {
				return f, fmt.Errorf("--json-schema cannot be empty")
			}
			f.JSONSchema = v

		// System prompt customization
		case a == "--append-system-prompt" || strings.HasPrefix(a, "--append-system-prompt="):
			v, err := flagValue(a, &i, nextVal)
			if err != nil {
				return f, err
			}
			f.AppendSystemPrompt = v
		case a == "--system-prompt-file" || strings.HasPrefix(a, "--system-prompt-file="):
			v, err := flagValue(a, &i, nextVal)
			if err != nil {
				return f, err
			}
			if strings.TrimSpace(v) == "" {
				return f, fmt.Errorf("--system-prompt-file cannot be empty")
			}
			f.SystemPromptFile = v

		// Tool filters
		case a == "--allowed-tools" || strings.HasPrefix(a, "--allowed-tools="):
			v, err := flagValue(a, &i, nextVal)
			if err != nil {
				return f, err
			}
			parsed, err := splitCSVTokens("--allowed-tools", v)
			if err != nil {
				return f, err
			}
			f.AllowedTools = append(f.AllowedTools, parsed...)
		case a == "--disallowed-tools" || strings.HasPrefix(a, "--disallowed-tools="):
			v, err := flagValue(a, &i, nextVal)
			if err != nil {
				return f, err
			}
			parsed, err := splitCSVTokens("--disallowed-tools", v)
			if err != nil {
				return f, err
			}
			f.DisallowedTools = append(f.DisallowedTools, parsed...)

		// Budget bounds (strict: reject fractional/negative/zero turns, negative/zero/NaN/Inf USD)
		case a == "--max-turns" || strings.HasPrefix(a, "--max-turns="):
			raw, err := flagValue(a, &i, nextVal)
			if err != nil {
				return f, err
			}
			n, err := parseStrictPositiveInt("--max-turns", raw)
			if err != nil {
				return f, err
			}
			f.MaxTurns = n
			f.HasMaxTurns = true
			f.FlagLayer["budget.turns"] = strconv.Itoa(n)
		case a == "--max-budget-usd" || strings.HasPrefix(a, "--max-budget-usd="):
			raw, err := flagValue(a, &i, nextVal)
			if err != nil {
				return f, err
			}
			usd, err := parseStrictPositiveUSD("--max-budget-usd", raw)
			if err != nil {
				return f, err
			}
			f.MaxBudgetUSD = usd
			f.HasMaxBudgetUSD = true
			f.FlagLayer["budget.dollars"] = strconv.FormatFloat(usd, 'f', -1, 64)

		// Extra directories & git worktrees
		case a == "--add-dir" || strings.HasPrefix(a, "--add-dir="):
			v, err := flagValue(a, &i, nextVal)
			if err != nil {
				return f, err
			}
			if strings.TrimSpace(v) == "" {
				return f, fmt.Errorf("--add-dir requires a non-empty directory path")
			}
			f.AddDirs = append(f.AddDirs, v)
		case a == "-w" || a == "--worktree":
			f.Worktree = true
			if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") && !isSubcommandToken(args[i+1]) {
				i++
				f.WorktreeName = args[i]
			}
		case strings.HasPrefix(a, "-w=") || strings.HasPrefix(a, "--worktree="):
			v, _ := flagValue(a, &i, nextVal)
			if strings.TrimSpace(v) == "" {
				return f, fmt.Errorf("--worktree= requires a non-empty name")
			}
			f.Worktree = true
			f.WorktreeName = v
		case a == "--worktree-ref" || strings.HasPrefix(a, "--worktree-ref="):
			v, err := flagValue(a, &i, nextVal)
			if err != nil {
				return f, err
			}
			if strings.TrimSpace(v) == "" {
				return f, fmt.Errorf("--worktree-ref cannot be empty")
			}
			f.WorktreeRef = v

		// Session resume
		case a == "-c" || a == "--continue":
			f.Continue = true
		case a == "-r" || a == "--resume":
			f.Resume = true
			if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") && !isSubcommandToken(args[i+1]) {
				i++
				f.ResumeTarget = args[i]
			}
		case strings.HasPrefix(a, "-r=") || strings.HasPrefix(a, "--resume="):
			v, _ := flagValue(a, &i, nextVal)
			f.Resume = true
			f.ResumeTarget = v

		// Core flags
		case a == "--permission" || strings.HasPrefix(a, "--permission="):
			v, err := flagValue(a, &i, nextVal)
			if err != nil {
				return f, err
			}
			f.Permission = v
			f.FlagLayer["permission.mode"] = v
		case a == "--backend" || strings.HasPrefix(a, "--backend="):
			v, err := flagValue(a, &i, nextVal)
			if err != nil {
				return f, err
			}
			f.Backend = v
		case a == "--model" || strings.HasPrefix(a, "--model="):
			v, err := flagValue(a, &i, nextVal)
			if err != nil {
				return f, err
			}
			f.Model = v
			f.FlagLayer["model.default"] = v
			f.Rest = append(f.Rest, "--model="+v)
		case a == "--theme" || strings.HasPrefix(a, "--theme="):
			v, err := flagValue(a, &i, nextVal)
			if err != nil {
				return f, err
			}
			f.Theme = v
			f.FlagLayer["theme"] = v
		case a == "--fast":
			b := true
			f.Fast = &b
			f.FlagLayer["routing.fast"] = "true"
		case a == "--no-fast":
			b := false
			f.Fast = &b
			f.FlagLayer["routing.fast"] = "false"
		case a == "--zdr":
			b := true
			f.ZDR = &b
			f.FlagLayer["routing.zdr_only"] = "true"
		case a == "--no-zdr":
			b := false
			f.ZDR = &b
			f.FlagLayer["routing.zdr_only"] = "false"
		case a == "--config" || strings.HasPrefix(a, "--config="):
			v, err := flagValue(a, &i, nextVal)
			if err != nil {
				return f, err
			}
			f.Config = v
		case a == "--verbosity" || strings.HasPrefix(a, "--verbosity="):
			v, err := flagValue(a, &i, nextVal)
			if err != nil {
				return f, err
			}
			f.Verbosity = normalizeVerbosity(v)
		case a == "--log-file" || strings.HasPrefix(a, "--log-file="):
			v, err := flagValue(a, &i, nextVal)
			if err != nil {
				return f, err
			}
			f.LogFile = v
		case a == "--no-sandbox":
			f.NoSandbox = true
			f.FlagLayer["sandbox.mode"] = "none"
		case a == "--host-is-sandboxed":
			f.HostIsSandboxed = true
			f.FlagLayer["sandbox.mode"] = "host"
		case a == "--screen-reader":
			f.ScreenReader = true
		case a == "--review":
			f.Review = true
		case a == "--attempts" || strings.HasPrefix(a, "--attempts="):
			raw, err := flagValue(a, &i, nextVal)
			if err != nil {
				return f, err
			}
			n, err := strconv.Atoi(strings.TrimSpace(raw))
			if err != nil || !(verify.Attempts{N: n}).Valid() {
				return f, fmt.Errorf("--attempts must be an integer between 1 and %d", verify.MaxAttempts)
			}
			f.Attempts = n
		case a == "--attempts-models" || strings.HasPrefix(a, "--attempts-models="):
			raw, err := flagValue(a, &i, nextVal)
			if err != nil {
				return f, err
			}
			for _, m := range strings.Split(raw, ",") {
				if m = strings.TrimSpace(m); m != "" {
					f.AttemptModels = append(f.AttemptModels, m)
				}
			}

		case strings.HasPrefix(a, "-"):
			return f, fmt.Errorf("unknown flag %q", a)

		default:
			// First non-flag token matching a registered subcommand group (or
			// internal/demo command) enters subcommand mode unless -p/-i already set.
			if len(positionals) == 0 && !f.HasPrompt && !f.HasInteractivePrompt && isSubcommandToken(a) {
				f.IsSubcommand = true
				f.Rest = append(f.Rest, a)
				continue
			}
			positionals = append(positionals, a)
		}
	}

	if f.Help {
		for _, tok := range f.Rest {
			if !strings.HasPrefix(tok, "-") {
				f.HelpGroup = tok
				break
			}
		}
		if f.HelpGroup == "" && len(positionals) > 0 {
			f.HelpGroup = positionals[0]
		}
		return f, nil
	}

	if len(positionals) > 0 {
		joined := strings.Join(positionals, " ")
		if f.HasPrompt {
			return f, fmt.Errorf("cannot combine positional prompt with -p/--prompt")
		}
		if f.HasInteractivePrompt {
			return f, fmt.Errorf("cannot combine positional prompt with -i/--prompt-interactive")
		}
		f.InteractivePrompt = joined
		f.HasInteractivePrompt = true
	}

	if err := f.Validate(); err != nil {
		return f, err
	}
	return f, nil
}

// Validate checks cross-flag invariants and value domains.
func (f TopFlags) Validate() error {
	if (f.HasPrompt || f.Prompt != "") && (f.HasInteractivePrompt || f.InteractivePrompt != "") {
		return fmt.Errorf("cannot combine -p/--prompt with -i/--prompt-interactive")
	}
	if f.Continue && f.Resume {
		return fmt.Errorf("cannot combine -c/--continue with -r/--resume")
	}
	if f.WorktreeRef != "" && !f.Worktree {
		return fmt.Errorf("--worktree-ref requires -w/--worktree")
	}
	if f.Permission != "" && !runtime.ValidMode(runtime.PermissionMode(f.Permission)) {
		return fmt.Errorf("unknown --permission %q (use ask, accept-edits, auto or plan)", f.Permission)
	}
	if f.Backend != "" && f.Backend != "subscription" && f.Backend != "api-key" && f.Backend != "gateway" {
		return fmt.Errorf("unknown --backend %q (use subscription, api-key or gateway)", f.Backend)
	}
	if !runtime.ValidFormat(runtime.OutputFormat(f.OutputFormat)) {
		return fmt.Errorf("unknown --output-format %q (use text, json or stream-json)", f.OutputFormat)
	}
	if f.Format != "" && !f.IsSubcommand {
		if _, err := cli.ParseFormat(f.Format); err != nil {
			return err
		}
	}
	if f.InputFormat != "" && f.InputFormat != "text" && f.InputFormat != "stream-json" {
		return fmt.Errorf("unknown --input-format %q (use text or stream-json)", f.InputFormat)
	}
	if f.Theme != "" && f.Theme != "auto" && f.Theme != "light" && f.Theme != "dark" {
		return fmt.Errorf("unknown --theme %q (use auto, light or dark)", f.Theme)
	}
	if f.Verbosity != "" && !validVerbosity(f.Verbosity) {
		return fmt.Errorf("unknown --verbosity %q (use debug, info, warn, warning, error or none)", f.Verbosity)
	}
	if f.NoSandbox && f.HostIsSandboxed {
		return fmt.Errorf("cannot combine --no-sandbox with --host-is-sandboxed")
	}
	if len(f.AllowedTools) > 0 && len(f.DisallowedTools) > 0 {
		allowed := make(map[string]bool, len(f.AllowedTools))
		for _, t := range f.AllowedTools {
			allowed[t] = true
		}
		for _, t := range f.DisallowedTools {
			if allowed[t] {
				return fmt.Errorf("tool %q cannot appear in both --allowed-tools and --disallowed-tools", t)
			}
		}
	}
	return nil
}

// verbosityValues are the --verbosity spellings accepted on the command line;
// "warn" is an alias normalised to diag's canonical "warning".
var verbosityValues = []string{"debug", "info", "warn", "warning", "error", "none"}

// normalizeVerbosity maps CLI aliases onto the level names diag.ParseLevel
// accepts, so every value Validate admits also opens the diagnostic log.
func normalizeVerbosity(v string) string {
	if strings.TrimSpace(v) == "warn" {
		return "warning"
	}
	return strings.TrimSpace(v)
}

func validVerbosity(v string) bool {
	for _, ok := range verbosityValues {
		if v == ok {
			return true
		}
	}
	return false
}

// applyTrailingGlobal recognises a global flag written after a subcommand
// (`gty config set k v --config=work`, `gty mcp status --no-sandbox`), records
// it on f exactly as the pre-subcommand parse would, and returns the canonical
// `--name=value` token to forward to the subcommand's cli.Parse (which reads
// a space-separated value as a positional). ok is false for any other token.
func (f *TopFlags) applyTrailingGlobal(a string, i *int, nextVal func(string, *int) (string, error)) (string, bool, error) {
	valueFlag := func(name string) (string, bool, error) {
		if a != "--"+name && !strings.HasPrefix(a, "--"+name+"=") {
			return "", false, nil
		}
		v, err := flagValue(a, i, nextVal)
		if err != nil {
			return "", true, err
		}
		if strings.TrimSpace(v) == "" {
			return "", true, fmt.Errorf("--%s cannot be empty", name)
		}
		return v, true, nil
	}
	for _, name := range []string{"config", "verbosity", "log-file", "backend"} {
		v, ok, err := valueFlag(name)
		if err != nil {
			return "", true, err
		}
		if !ok {
			continue
		}
		switch name {
		case "config":
			f.Config = v
		case "verbosity":
			v = normalizeVerbosity(v)
			f.Verbosity = v
		case "log-file":
			f.LogFile = v
		case "backend":
			f.Backend = v
		}
		return "--" + name + "=" + v, true, nil
	}
	switch a {
	case "--no-sandbox":
		f.NoSandbox = true
		f.FlagLayer["sandbox.mode"] = "none"
		return a, true, nil
	case "--host-is-sandboxed":
		f.HostIsSandboxed = true
		f.FlagLayer["sandbox.mode"] = "host"
		return a, true, nil
	case "--zdr":
		b := true
		f.ZDR = &b
		f.FlagLayer["routing.zdr_only"] = "true"
		return a, true, nil
	case "--no-zdr":
		b := false
		f.ZDR = &b
		f.FlagLayer["routing.zdr_only"] = "false"
		return a, true, nil
	}
	return "", false, nil
}

func isSubcommandToken(tok string) bool {
	if tok == "" {
		return false
	}
	if tok == "__acp-tools" || tok == "__bg-supervise" || tok == "splash" || tok == "completions" || tok == "update" || tok == "worktree" {
		return true
	}
	_, ok := cli.LookupCommand(tok)
	return ok
}

func flagValue(arg string, idx *int, nextVal func(string, *int) (string, error)) (string, error) {
	if eq := strings.IndexByte(arg, '='); eq >= 0 {
		return arg[eq+1:], nil
	}
	return nextVal(arg, idx)
}

func splitCSVTokens(flagName, raw string) ([]string, error) {
	var out []string
	for _, part := range strings.Split(raw, ",") {
		p := strings.TrimSpace(part)
		if p != "" {
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%s requires at least one tool name", flagName)
	}
	return out, nil
}

func parseStrictPositiveInt(flagName, raw string) (int, error) {
	s := strings.TrimSpace(raw)
	if s == "" || strings.ContainsAny(s, ".eE") {
		return 0, fmt.Errorf("%s must be a positive integer, got %q", flagName, raw)
	}
	n, err := strconv.Atoi(s)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("%s must be a positive integer, got %q", flagName, raw)
	}
	return n, nil
}

func parseStrictPositiveUSD(flagName, raw string) (float64, error) {
	s := strings.TrimSpace(raw)
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
		return 0, fmt.Errorf("%s must be a positive finite dollar amount, got %q", flagName, raw)
	}
	return v, nil
}
