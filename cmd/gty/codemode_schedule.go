package main

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/fledgeling-co/gravity/internal/codemode"
	"github.com/fledgeling-co/gravity/internal/config"
	"github.com/fledgeling-co/gravity/internal/model"
	"github.com/fledgeling-co/gravity/internal/policy"
	"github.com/fledgeling-co/gravity/internal/runtime"
	"github.com/fledgeling-co/gravity/internal/sandbox"
	"github.com/fledgeling-co/gravity/internal/schedule"
	"github.com/fledgeling-co/gravity/internal/tools"
)

// CodeModeEnabled reports whether user config explicitly opted into Sandboxed
// Code Mode (`codemode.enabled=true`). Fails closed to false when unset or on
// resolver error; repo config cannot enable this sensitive key (CFG-3).
func CodeModeEnabled(r *config.Resolver) bool {
	if r == nil {
		return false
	}
	v, err := r.Get("codemode.enabled")
	return err == nil && strings.EqualFold(strings.TrimSpace(v), "true")
}

// ScheduleMaxIterations returns the resolved `schedule.max_iterations` ceiling
// (falling back to schedule.DefaultMaxIterations on error).
func ScheduleMaxIterations(r *config.Resolver) int {
	if r == nil {
		return schedule.DefaultMaxIterations
	}
	v, err := r.Get("schedule.max_iterations")
	if err != nil {
		return schedule.DefaultMaxIterations
	}
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil || n <= 0 {
		return schedule.DefaultMaxIterations
	}
	return n
}

// CodeModeToolDeclaration returns the `code_mode_exec` Gemini function
// declaration only when Code Mode is explicitly enabled.
func CodeModeToolDeclaration(enabled bool) (tools.FunctionDeclaration, bool) {
	if !enabled {
		return tools.FunctionDeclaration{}, false
	}
	return codemode.Declaration(), true
}

// NewCodeModeRunner builds a Sandboxed Code Mode runner bridged directly into
// Gravity's runtime.Executor so every nested tool call executes against the
// real workspace, edit engine, redactor, artifact spillover, and policy gate.
func NewCodeModeRunner(
	cwd string,
	home string,
	sb sandbox.Outcome,
	exec *runtime.Executor,
	mode runtime.PermissionMode,
	pol policy.Policy,
	enabled bool,
) *codemode.Runner {
	cfg := codemode.Config{
		Enabled:   enabled,
		Workspace: cwd,
		Home:      home,
		Sandbox:   sb,
		Mode:      policy.Mode(mode),
		Policy:    pol,
	}
	if exec != nil {
		cfg.Redactor = exec.Redactor
		cfg.ArtifactDir = exec.ArtifactDir
		cfg.Network = exec.Network
		if cfg.Home == "" {
			cfg.Home = exec.Home
		}
		cfg.Dispatch = func(ctx context.Context, tool string, args map[string]any) codemode.ToolResponse {
			res := exec.Execute(ctx, model.FunctionCall{Name: tool, Args: args})
			return codemode.ToolResponse{
				Output:   res.Output,
				IsError:  res.IsError,
				Artifact: res.Artifact,
			}
		}
	}
	return codemode.NewRunner(cfg)
}

// HandleScheduleCommand implements the `/schedule` slash command surface
// (`list`, `add`, `pause`, `resume`, `stop`) against a session Scheduler.
func HandleScheduleCommand(sched *schedule.Scheduler, arg string) (string, error) {
	if sched == nil {
		return "", fmt.Errorf("scheduler is not initialized")
	}
	trimmed := strings.TrimSpace(arg)
	if trimmed == "" || strings.EqualFold(trimmed, "list") {
		return formatScheduleList(sched.List()), nil
	}

	sub, rest := splitFirstWord(trimmed)
	switch strings.ToLower(sub) {
	case "list":
		return formatScheduleList(sched.List()), nil
	case "add":
		opts, err := ParseScheduleAddArgs(rest)
		if err != nil {
			return "", err
		}
		task, err := sched.Add(opts)
		if err != nil {
			return "", err
		}
		return formatScheduleAdded(task), nil
	case "pause":
		id := strings.TrimSpace(rest)
		if id == "" {
			return "", fmt.Errorf("usage: /schedule pause <id>")
		}
		task, err := sched.Pause(id)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("paused %s (%s)", task.ID, task.Spec), nil
	case "resume":
		id := strings.TrimSpace(rest)
		if id == "" {
			return "", fmt.Errorf("usage: /schedule resume <id>")
		}
		task, err := sched.Resume(id)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("resumed %s (%s); next run %s", task.ID, task.Spec, formatScheduleTime(task.NextRunAt)), nil
	case "stop":
		id := strings.TrimSpace(rest)
		if id == "" {
			return "", fmt.Errorf("usage: /schedule stop <id>")
		}
		task, err := sched.Stop(id)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("stopped %s (%d/%d iterations)", task.ID, task.Iterations, task.MaxIterations), nil
	default:
		return "", fmt.Errorf("unknown /schedule action %q; expected list, add, pause, resume, or stop", sub)
	}
}

// ParseScheduleAddArgs parses `/schedule add <spec> [--max-iterations=N] [--max-usd=X] <prompt...>`.
// Cron expressions with spaces must be quoted (e.g. `"*/5 * * * *"`).
func ParseScheduleAddArgs(raw string) (schedule.AddOptions, error) {
	tokens, err := splitShellTokens(raw)
	if err != nil {
		return schedule.AddOptions{}, fmt.Errorf("parse /schedule add arguments: %w", err)
	}
	if len(tokens) == 0 {
		return schedule.AddOptions{}, fmt.Errorf("usage: /schedule add <duration|\"cron\"> [--max-iterations=N] [--max-usd=X] <prompt>")
	}

	var opts schedule.AddOptions
	var positional []string

	for i := 0; i < len(tokens); i++ {
		tok := tokens[i]
		// Only interpret flags before the prompt begins (i.e. before or right
		// after <spec>) so prompt flags like `--verbose` are preserved verbatim.
		if len(positional) <= 1 {
			switch {
			case tok == "--":
				positional = append(positional, tokens[i+1:]...)
				i = len(tokens)
				continue
			case strings.HasPrefix(tok, "--max-iterations="):
				val := strings.TrimPrefix(tok, "--max-iterations=")
				n, err := strconv.Atoi(val)
				if err != nil || n <= 0 {
					return schedule.AddOptions{}, fmt.Errorf("invalid --max-iterations value %q", val)
				}
				opts.MaxIterations = n
				continue
			case tok == "--max-iterations":
				if i+1 >= len(tokens) {
					return schedule.AddOptions{}, fmt.Errorf("--max-iterations requires a positive integer")
				}
				i++
				n, err := strconv.Atoi(tokens[i])
				if err != nil || n <= 0 {
					return schedule.AddOptions{}, fmt.Errorf("invalid --max-iterations value %q", tokens[i])
				}
				opts.MaxIterations = n
				continue
			case strings.HasPrefix(tok, "--max-usd="):
				val := strings.TrimPrefix(tok, "--max-usd=")
				f, err := strconv.ParseFloat(val, 64)
				if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || f <= 0 {
					return schedule.AddOptions{}, fmt.Errorf("invalid --max-usd value %q", val)
				}
				opts.MaxSpendUSD = f
				continue
			case tok == "--max-usd":
				if i+1 >= len(tokens) {
					return schedule.AddOptions{}, fmt.Errorf("--max-usd requires a positive dollar amount")
				}
				i++
				f, err := strconv.ParseFloat(tokens[i], 64)
				if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || f <= 0 {
					return schedule.AddOptions{}, fmt.Errorf("invalid --max-usd value %q", tokens[i])
				}
				opts.MaxSpendUSD = f
				continue
			case strings.HasPrefix(tok, "--"):
				return schedule.AddOptions{}, fmt.Errorf("unknown /schedule add flag %q", tok)
			}
		}
		positional = append(positional, tok)
	}

	if len(positional) < 2 {
		return schedule.AddOptions{}, fmt.Errorf("usage: /schedule add <duration|\"cron\"> [--max-iterations=N] [--max-usd=X] <prompt>")
	}
	opts.Spec = positional[0]
	opts.Prompt = strings.Join(positional[1:], " ")
	return opts, nil
}

func formatScheduleList(tasks []schedule.Task) string {
	if len(tasks) == 0 {
		return "no scheduled tasks (use /schedule add <30s|\"*/5 * * * *\"> <prompt>)"
	}
	var b strings.Builder
	for i, t := range tasks {
		if i > 0 {
			b.WriteByte('\n')
		}
		spend := fmt.Sprintf("$%.4f", t.SpendUSD)
		if t.MaxSpendUSD > 0 {
			spend = fmt.Sprintf("$%.4f/$%.4f", t.SpendUSD, t.MaxSpendUSD)
		}
		next := "-"
		if t.Status == schedule.StatusActive && !t.NextRunAt.IsZero() {
			next = formatScheduleTime(t.NextRunAt)
		}
		fmt.Fprintf(&b, "%s  %-9s  %-15s  %d/%d  %s  next=%s  %s",
			t.ID, t.Status, t.Spec, t.Iterations, t.MaxIterations, spend, next, t.Prompt)
	}
	return b.String()
}

func formatScheduleAdded(t schedule.Task) string {
	capStr := ""
	if t.MaxSpendUSD > 0 {
		capStr = fmt.Sprintf(", max $%.4f", t.MaxSpendUSD)
	}
	return fmt.Sprintf("scheduled %s (%s, max %d iterations%s); next run %s",
		t.ID, t.Spec, t.MaxIterations, capStr, formatScheduleTime(t.NextRunAt))
}

func formatScheduleTime(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	return t.UTC().Format(time.RFC3339)
}

func splitFirstWord(s string) (string, string) {
	for i, r := range s {
		if r == ' ' || r == '\t' || r == '\n' {
			return s[:i], strings.TrimSpace(s[i+1:])
		}
	}
	return s, ""
}

func splitShellTokens(s string) ([]string, error) {
	var tokens []string
	var cur strings.Builder
	inToken := false
	var quote rune

	for i := 0; i < len(s); i++ {
		ch := rune(s[i])
		if quote != 0 {
			if ch == '\\' && quote == '"' && i+1 < len(s) {
				i++
				cur.WriteByte(s[i])
				continue
			}
			if ch == quote {
				quote = 0
				continue
			}
			cur.WriteByte(s[i])
			continue
		}
		switch ch {
		case '\'', '"':
			quote = ch
			inToken = true
		case '\\':
			if i+1 < len(s) {
				i++
				cur.WriteByte(s[i])
				inToken = true
			}
		case ' ', '\t', '\n', '\r':
			if inToken {
				tokens = append(tokens, cur.String())
				cur.Reset()
				inToken = false
			}
		default:
			cur.WriteByte(s[i])
			inToken = true
		}
	}
	if quote != 0 {
		return nil, fmt.Errorf("unterminated %c quote", quote)
	}
	if inToken {
		tokens = append(tokens, cur.String())
	}
	return tokens, nil
}
