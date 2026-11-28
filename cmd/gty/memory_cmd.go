package main

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/fledgeling-co/gravity/internal/cli"
	"github.com/fledgeling-co/gravity/internal/config"
	"github.com/fledgeling-co/gravity/internal/memory"
	"github.com/fledgeling-co/gravity/internal/outcome"
	"github.com/fledgeling-co/gravity/internal/redact"
)

// `/memory` and `/init` command handlers plus `gty memory` / `gty init` CLI
// subcommands (MEM-1, MEM-2).

func openMemoryStore(cwd string, red *redact.Redactor) (*memory.Store, error) {
	if red == nil {
		if cwd != "" {
			red = redactorFor(cwd)
		} else {
			red = redact.New()
		}
	}
	return memory.NewStore(memory.StoreOptions{
		GlobalDir: memory.DefaultGlobalDir(),
		StateDir:  memory.DefaultStateDir(),
		RepoRoot:  cwd,
		Redactor:  red,
	})
}

// handleMemorySlashCommand drives `/memory [list|view|add|forget|recall|toggle]`
// from the TUI without touching hub files (MEM-1).
func handleMemorySlashCommand(cwd, arg string, red *redact.Redactor) string {
	store, err := openMemoryStore(cwd, red)
	if err != nil {
		return "memory unavailable: " + err.Error()
	}
	return runMemorySubcommand(store, strings.Fields(strings.TrimSpace(arg)))
}

// cmdMemory handles `gty memory list|view|add|forget|recall|toggle` (MEM-1).
func cmdMemory(inv cli.Invocation, w io.Writer) int {
	cwd, _ := os.Getwd()
	store, err := openMemoryStore(cwd, redactorFor(cwd))
	if err != nil {
		fmt.Fprintln(w, "memory unavailable:", err)
		return outcome.ExitError
	}
	args := invocationArgs(inv)
	out := runMemorySubcommand(store, args)
	fmt.Fprintln(w, out)
	if strings.HasPrefix(out, "memory error:") || strings.HasPrefix(out, "unknown memory subcommand") {
		return outcome.ExitUsage
	}
	return outcome.ExitDone
}

func invocationArgs(inv cli.Invocation) []string {
	args := make([]string, 0, len(inv.Positionals)+len(inv.Flags)+len(inv.Bools)+1)
	if inv.Command != "" {
		args = append(args, inv.Command)
	}
	for k, v := range inv.Bools {
		if v {
			args = append(args, "--"+k)
		} else {
			args = append(args, "--no-"+k)
		}
	}
	for k, v := range inv.Flags {
		args = append(args, "--"+k+"="+v)
	}
	args = append(args, inv.Positionals...)
	return args
}

func runMemorySubcommand(store *memory.Store, args []string) string {
	if len(args) == 0 {
		return formatMemoryList(store, memory.ScopeAll)
	}
	sub := strings.ToLower(args[0])
	rest := args[1:]

	switch sub {
	case "list", "ls":
		scope := memory.ScopeAll
		if len(rest) > 0 {
			switch strings.ToLower(strings.TrimPrefix(rest[0], "--")) {
			case "global":
				scope = memory.ScopeGlobal
			case "project":
				scope = memory.ScopeProject
			case "all":
				scope = memory.ScopeAll
			default:
				return fmt.Sprintf("memory error: unknown scope %q (use global, project, or all)", rest[0])
			}
		}
		return formatMemoryList(store, scope)

	case "view", "show", "get":
		scope, pos, err := parseMemoryScopeFlag(rest, memory.ScopeAll)
		if err != nil {
			return "memory error: " + err.Error()
		}
		if len(pos) == 0 {
			return "memory error: usage: /memory view [--global|--project] <slug>"
		}
		slug := pos[0]
		if scope == memory.ScopeAll {
			// Prefer project scope when present, then fall back to global.
			if e, err := store.Get(memory.ScopeProject, slug); err == nil {
				return formatMemoryEntry(e)
			}
			if e, err := store.Get(memory.ScopeGlobal, slug); err == nil {
				return formatMemoryEntry(e)
			}
			return fmt.Sprintf("memory error: no memory %q found in project or global scope", slug)
		}
		e, err := store.Get(scope, slug)
		if err != nil {
			return "memory error: " + err.Error()
		}
		return formatMemoryEntry(e)

	case "add", "save":
		scope, pos, err := parseMemoryScopeFlag(rest, memory.ScopeProject)
		if err != nil {
			return "memory error: " + err.Error()
		}
		if len(pos) < 2 {
			return "memory error: usage: /memory add [--global|--project] <slug> <content...>"
		}
		slug := pos[0]
		body := strings.Join(pos[1:], " ")
		entry, err := store.Save(scope, slug, slug, body, nil)
		if err != nil {
			return "memory error: " + err.Error()
		}
		return fmt.Sprintf("saved memory %s/%s", entry.Scope, entry.Slug)

	case "forget", "delete", "rm":
		scope, pos, err := parseMemoryScopeFlag(rest, memory.ScopeAll)
		if err != nil {
			return "memory error: " + err.Error()
		}
		if len(pos) == 0 {
			return "memory error: usage: /memory forget [--global|--project] <slug>"
		}
		slug := pos[0]
		if scope == memory.ScopeAll {
			deletedProj, perr := store.Forget(memory.ScopeProject, slug)
			if perr != nil {
				return "memory error: " + perr.Error()
			}
			if deletedProj {
				return fmt.Sprintf("forgot project memory %s", slug)
			}
			deletedGlob, gerr := store.Forget(memory.ScopeGlobal, slug)
			if gerr != nil {
				return "memory error: " + gerr.Error()
			}
			if deletedGlob {
				return fmt.Sprintf("forgot global memory %s", slug)
			}
			return fmt.Sprintf("memory %q not found", slug)
		}
		deleted, err := store.Forget(scope, slug)
		if err != nil {
			return "memory error: " + err.Error()
		}
		if !deleted {
			return fmt.Sprintf("memory %s/%s not found", scope, slug)
		}
		return fmt.Sprintf("forgot %s memory %s", scope, slug)

	case "recall", "search":
		scope, pos, err := parseMemoryScopeFlag(rest, memory.ScopeAll)
		if err != nil {
			return "memory error: " + err.Error()
		}
		query := strings.Join(pos, " ")
		hits, err := store.Recall(query, scope, 10)
		if err != nil {
			return "memory error: " + err.Error()
		}
		if len(hits) == 0 {
			return "no matching memories found"
		}
		var b strings.Builder
		fmt.Fprintf(&b, "memories matching %q (%d):\n", query, len(hits))
		for _, e := range hits {
			fmt.Fprintf(&b, "  [%s] %s — %s\n", e.Scope, e.Slug, e.Title)
		}
		return strings.TrimRight(b.String(), "\n")

	case "toggle":
		return toggleMemorySetting(rest)

	default:
		return fmt.Sprintf("unknown memory subcommand %q — use list, view, add, forget, recall, or toggle", sub)
	}
}

func formatMemoryList(store *memory.Store, scope memory.Scope) string {
	entries, err := store.List(scope)
	if err != nil {
		return "memory error: " + err.Error()
	}
	if len(entries) == 0 {
		return "no memories saved — use /memory add [--global|--project] <slug> <note>"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "memories (%d):\n", len(entries))
	for _, e := range entries {
		fmt.Fprintf(&b, "  [%s] %-24s %s\n", e.Scope, e.Slug, e.Title)
	}
	return strings.TrimRight(b.String(), "\n")
}

func formatMemoryEntry(e memory.Entry) string {
	var b strings.Builder
	fmt.Fprintf(&b, "[%s/%s] %s\n", e.Scope, e.Slug, e.Title)
	if len(e.Tags) > 0 {
		fmt.Fprintf(&b, "tags: %s\n", strings.Join(e.Tags, ", "))
	}
	if !e.UpdatedAt.IsZero() {
		fmt.Fprintf(&b, "updated: %s\n", e.UpdatedAt.UTC().Format("2006-01-02 15:04 UTC"))
	}
	b.WriteByte('\n')
	b.WriteString(e.Body)
	return b.String()
}

func parseMemoryScopeFlag(args []string, defaultScope memory.Scope) (memory.Scope, []string, error) {
	scope := defaultScope
	var pos []string
	for _, a := range args {
		switch strings.ToLower(a) {
		case "--global", "-g":
			scope = memory.ScopeGlobal
		case "--project", "-p":
			scope = memory.ScopeProject
		case "--all":
			scope = memory.ScopeAll
		default:
			if strings.HasPrefix(a, "--scope=") {
				val := strings.ToLower(strings.TrimPrefix(a, "--scope="))
				switch memory.Scope(val) {
				case memory.ScopeGlobal, memory.ScopeProject, memory.ScopeAll:
					scope = memory.Scope(val)
				default:
					return "", nil, fmt.Errorf("invalid scope %q", val)
				}
			} else {
				pos = append(pos, a)
			}
		}
	}
	return scope, pos, nil
}

func toggleMemorySetting(args []string) string {
	key := "memory.enabled"
	explicit := ""
	for _, a := range args {
		switch strings.ToLower(a) {
		case "auto-save", "auto_save", "autosave":
			key = "memory.auto_save"
		case "on", "true", "enable":
			explicit = "true"
		case "off", "false", "disable":
			explicit = "false"
		}
	}

	cur := setting(key)
	next := "true"
	if explicit != "" {
		next = explicit
	} else if cur == "true" {
		next = "false"
	}

	cfgName := selectedConfig
	if cfgName == "" {
		cfgName = config.ActiveConfigurationName()
	}
	cfg, err := config.LoadConfiguration(cfgName)
	if err != nil {
		cfg = config.Configuration{Name: cfgName, Settings: map[string]string{}}
	}
	if cfg.Settings == nil {
		cfg.Settings = map[string]string{}
	}
	cfg.Settings[key] = next
	if err := cfg.Save(); err != nil {
		return "memory error: could not persist setting: " + err.Error()
	}
	return fmt.Sprintf("%s = %s", key, next)
}

// --- /init handler & CLI subcommand (MEM-2) ---------------------------------

// handleInitSlashCommand drives `/init [AGENTS.md|GEMINI.md] [--write] [--force]`
// (MEM-2). Without --write it returns a grounded preview for user review before
// writing; with --write it writes only if absent or --force is confirmed.
func handleInitSlashCommand(cwd, arg string) string {
	out, _ := runInit(cwd, strings.Fields(strings.TrimSpace(arg)))
	return out
}

// cmdInit handles `gty init [AGENTS.md|GEMINI.md] [--write] [--force]` (MEM-2).
func cmdInit(inv cli.Invocation, w io.Writer) int {
	cwd, _ := os.Getwd()
	out, code := runInit(cwd, invocationArgs(inv))
	fmt.Fprintln(w, out)
	return code
}

func runInit(cwd string, args []string) (string, int) {
	target := "AGENTS.md"
	write := false
	force := false
	for _, a := range args {
		switch a {
		case "--write", "--apply":
			write = true
		case "--force", "-f":
			force = true
		default:
			if strings.HasPrefix(a, "-") {
				return fmt.Sprintf("init error: unknown flag %q (use --write, --force)", a), outcome.ExitUsage
			}
			target = a
		}
	}
	if target != "AGENTS.md" && target != "GEMINI.md" {
		return fmt.Sprintf("init error: unsupported target %q (use AGENTS.md or GEMINI.md)", target), outcome.ExitUsage
	}

	analysis, err := memory.AnalyzeRepo(cwd)
	if err != nil {
		return "init error: " + err.Error(), outcome.ExitError
	}
	draft := memory.DraftInstructions(analysis, target)
	if !write {
		return fmt.Sprintf("preview for %s (not written yet — run `/init %s --write` to confirm):\n\n%s",
			target, target, strings.TrimRight(draft, "\n")), outcome.ExitDone
	}
	written, err := memory.WriteInitFile(cwd, target, draft, force)
	if err != nil {
		return "init error: " + err.Error(), outcome.ExitError
	}
	return fmt.Sprintf("wrote %s", written), outcome.ExitDone
}
