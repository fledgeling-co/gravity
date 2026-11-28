package main

import (
	"reflect"
	"strings"
	"testing"
)

func TestParseTopFlagsWave2AndExisting(t *testing.T) {
	args := []string{
		"-p", "summarize repo",
		"--output-format", "stream-json",
		"--input-format=stream-json",
		"--json-schema", `{"type":"object"}`,
		"--append-system-prompt", "be terse",
		"--system-prompt-file=/tmp/sys.md",
		"--allowed-tools", "view_file,grep_search",
		"--allowed-tools=run_command",
		"--disallowed-tools", "write_to_file",
		"--max-turns", "12",
		"--max-budget-usd=2.75",
		"--add-dir", "../shared",
		"--add-dir=../docs",
		"-w", "feat-auth",
		"--worktree-ref", "origin/main",
		"--permission=auto",
		"--backend", "gateway",
		"--model", "gemini-4-hydrogen",
		"--theme", "dark",
		"--fast",
		"--zdr",
		"--config=prod",
		"--verbosity", "debug",
		"--log-file", "diag.jsonl",
		"--review",
		"--attempts=3",
		"--attempts-models", "gemini-4-hydrogen,gemini-4-helium",
		"--screen-reader",
		"--no-splash",
	}

	got, err := ParseTopFlags(args)
	if err != nil {
		t.Fatalf("ParseTopFlags: %v", err)
	}
	if got.Prompt != "summarize repo" || !got.HasPrompt {
		t.Errorf("Prompt=%q HasPrompt=%v", got.Prompt, got.HasPrompt)
	}
	if got.OutputFormat != "stream-json" || got.InputFormat != "stream-json" {
		t.Errorf("formats=%q/%q", got.OutputFormat, got.InputFormat)
	}
	if got.JSONSchema != `{"type":"object"}` {
		t.Errorf("JSONSchema=%q", got.JSONSchema)
	}
	if got.AppendSystemPrompt != "be terse" || got.SystemPromptFile != "/tmp/sys.md" {
		t.Errorf("system overrides=%q / %q", got.AppendSystemPrompt, got.SystemPromptFile)
	}
	wantAllowed := []string{"view_file", "grep_search", "run_command"}
	if !reflect.DeepEqual(got.AllowedTools, wantAllowed) {
		t.Errorf("AllowedTools=%v, want %v", got.AllowedTools, wantAllowed)
	}
	wantDisallowed := []string{"write_to_file"}
	if !reflect.DeepEqual(got.DisallowedTools, wantDisallowed) {
		t.Errorf("DisallowedTools=%v, want %v", got.DisallowedTools, wantDisallowed)
	}
	if !got.HasMaxTurns || got.MaxTurns != 12 || got.FlagLayer["budget.turns"] != "12" {
		t.Errorf("MaxTurns=%d Has=%v FlagLayer=%q", got.MaxTurns, got.HasMaxTurns, got.FlagLayer["budget.turns"])
	}
	if !got.HasMaxBudgetUSD || got.MaxBudgetUSD != 2.75 || got.FlagLayer["budget.dollars"] != "2.75" {
		t.Errorf("MaxBudgetUSD=%v Has=%v FlagLayer=%q", got.MaxBudgetUSD, got.HasMaxBudgetUSD, got.FlagLayer["budget.dollars"])
	}
	wantDirs := []string{"../shared", "../docs"}
	if !reflect.DeepEqual(got.AddDirs, wantDirs) {
		t.Errorf("AddDirs=%v, want %v", got.AddDirs, wantDirs)
	}
	if !got.Worktree || got.WorktreeName != "feat-auth" || got.WorktreeRef != "origin/main" {
		t.Errorf("worktree=%v name=%q ref=%q", got.Worktree, got.WorktreeName, got.WorktreeRef)
	}
	if got.Theme != "dark" || got.FlagLayer["theme"] != "dark" {
		t.Errorf("theme=%q", got.Theme)
	}
	if got.Fast == nil || !*got.Fast || got.FlagLayer["routing.fast"] != "true" {
		t.Errorf("Fast=%v layer=%q", got.Fast, got.FlagLayer["routing.fast"])
	}
	if got.ZDR == nil || !*got.ZDR || got.FlagLayer["routing.zdr_only"] != "true" {
		t.Errorf("ZDR=%v layer=%q", got.ZDR, got.FlagLayer["routing.zdr_only"])
	}
	if got.Attempts != 3 || len(got.AttemptModels) != 2 || !got.Review || !got.ScreenReader || !got.NoSplash {
		t.Errorf("misc flags mismatch: %+v", got)
	}
}

func TestParseTopFlagsPositionalInteractiveAndOptionalArgs(t *testing.T) {
	t.Run("positional prompt seeds interactive TUI", func(t *testing.T) {
		got, err := ParseTopFlags([]string{"explain", "the", "router"})
		if err != nil {
			t.Fatal(err)
		}
		if got.IsSubcommand || got.InteractivePrompt != "explain the router" {
			t.Errorf("got IsSubcommand=%v InteractivePrompt=%q", got.IsSubcommand, got.InteractivePrompt)
		}
	})

	t.Run("double dash forces positional even for subcommand name", func(t *testing.T) {
		got, err := ParseTopFlags([]string{"--", "sessions", "--weird"})
		if err != nil {
			t.Fatal(err)
		}
		if got.IsSubcommand || got.InteractivePrompt != "sessions --weird" {
			t.Errorf("got IsSubcommand=%v InteractivePrompt=%q", got.IsSubcommand, got.InteractivePrompt)
		}
	})

	t.Run("explicit -i interactive prompt", func(t *testing.T) {
		got, err := ParseTopFlags([]string{"-i", "fix lint", "--no-fast", "--no-zdr"})
		if err != nil {
			t.Fatal(err)
		}
		if got.InteractivePrompt != "fix lint" {
			t.Errorf("InteractivePrompt=%q", got.InteractivePrompt)
		}
		if got.Fast == nil || *got.Fast || got.FlagLayer["routing.fast"] != "false" {
			t.Errorf("expected --no-fast false")
		}
		if got.ZDR == nil || *got.ZDR || got.FlagLayer["routing.zdr_only"] != "false" {
			t.Errorf("expected --no-zdr false")
		}
	})

	t.Run("bare -r and -w followed by flag", func(t *testing.T) {
		got, err := ParseTopFlags([]string{"-r", "-w", "--no-splash"})
		if err != nil {
			t.Fatal(err)
		}
		if !got.Resume || got.ResumeTarget != "" {
			t.Errorf("Resume=%v Target=%q", got.Resume, got.ResumeTarget)
		}
		if !got.Worktree || got.WorktreeName != "" {
			t.Errorf("Worktree=%v Name=%q", got.Worktree, got.WorktreeName)
		}
	})

	t.Run("resume target and continue", func(t *testing.T) {
		r, err := ParseTopFlags([]string{"--resume=sess-123"})
		if err != nil || !r.Resume || r.ResumeTarget != "sess-123" {
			t.Fatalf("resume=: %+v err=%v", r, err)
		}
		c, err := ParseTopFlags([]string{"-c"})
		if err != nil || !c.Continue {
			t.Fatalf("-c: %+v err=%v", c, err)
		}
	})
}

func TestParseTopFlagsSubcommandPassthrough(t *testing.T) {
	cases := []struct {
		name     string
		args     []string
		wantRest []string
	}{
		{"sessions with subcommand flags", []string{"sessions", "list", "--archived", "--limit=5"}, []string{"sessions", "list", "--archived", "--limit=5"}},
		{"global flag before subcommand", []string{"--model=gemini-4-hydrogen", "mcp", "add", "srv", "--http", "https://example.com"}, []string{"--model=gemini-4-hydrogen", "mcp", "add", "srv", "--http", "https://example.com"}},
		{"wave2 completions group", []string{"completions", "zsh"}, []string{"completions", "zsh"}},
		{"wave2 update group", []string{"update", "--check"}, []string{"update", "--check"}},
		{"wave2 worktree group", []string{"worktree", "list"}, []string{"worktree", "list"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseTopFlags(tc.args)
			if err != nil {
				t.Fatalf("ParseTopFlags(%v): %v", tc.args, err)
			}
			if !got.IsSubcommand {
				t.Errorf("expected IsSubcommand=true for %v", tc.args)
			}
			if !reflect.DeepEqual(got.Rest, tc.wantRest) {
				t.Errorf("Rest=%v, want %v", got.Rest, tc.wantRest)
			}
		})
	}
}

func TestParseTopFlagsSubcommandHelpPreserved(t *testing.T) {
	cases := []struct {
		name      string
		args      []string
		wantHelp  bool
		wantGroup string
		wantRest  []string
	}{
		{
			name:      "group followed by --help",
			args:      []string{"sessions", "--help"},
			wantHelp:  true,
			wantGroup: "sessions",
		},
		{
			name:      "group followed by -h",
			args:      []string{"mcp", "-h"},
			wantHelp:  true,
			wantGroup: "mcp",
		},
		{
			name:      "global flag before --help and group",
			args:      []string{"--model", "gemini-4-hydrogen", "--help", "sessions"},
			wantHelp:  true,
			wantGroup: "sessions",
		},
		{
			name:      "global flag before group and --help",
			args:      []string{"--model=gemini-4-hydrogen", "sessions", "--help"},
			wantHelp:  true,
			wantGroup: "sessions",
		},
		{
			name:     "--help after -- stays in subcommand Rest",
			args:     []string{"sessions", "list", "--", "--help"},
			wantHelp: false,
			wantRest: []string{"sessions", "list", "--", "--help"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseTopFlags(tc.args)
			if err != nil {
				t.Fatalf("ParseTopFlags(%v): %v", tc.args, err)
			}
			if got.Help != tc.wantHelp {
				t.Errorf("Help=%v, want %v", got.Help, tc.wantHelp)
			}
			if tc.wantHelp && got.HelpGroup != tc.wantGroup {
				t.Errorf("HelpGroup=%q, want %q", got.HelpGroup, tc.wantGroup)
			}
			if tc.wantRest != nil && !reflect.DeepEqual(got.Rest, tc.wantRest) {
				t.Errorf("Rest=%v, want %v", got.Rest, tc.wantRest)
			}
		})
	}
}

func TestParseTopFlagsStrictValidationRejections(t *testing.T) {
	cases := []struct {
		name    string
		args    []string
		wantSub string
	}{
		{"unknown flag", []string{"--nonexistent-flag"}, "unknown flag"},
		{"unknown short flag", []string{"-z"}, "unknown flag"},
		{"fractional max-turns", []string{"--max-turns", "1.5"}, "positive integer"},
		{"scientific max-turns", []string{"--max-turns=1e2"}, "positive integer"},
		{"zero max-turns", []string{"--max-turns", "0"}, "positive integer"},
		{"negative max-turns", []string{"--max-turns", "-3"}, "positive integer"},
		{"non-numeric max-turns", []string{"--max-turns", "many"}, "positive integer"},
		{"negative budget", []string{"--max-budget-usd", "-1.5"}, "positive finite dollar"},
		{"zero budget", []string{"--max-budget-usd", "0"}, "positive finite dollar"},
		{"NaN budget", []string{"--max-budget-usd=NaN"}, "positive finite dollar"},
		{"Inf budget", []string{"--max-budget-usd=+Inf"}, "positive finite dollar"},
		{"non-numeric budget", []string{"--max-budget-usd", "free"}, "positive finite dollar"},
		{"missing value", []string{"--max-turns"}, "requires a value"},
		{"prompt + interactive conflict", []string{"-p", "a", "-i", "b"}, "cannot combine"},
		{"prompt + positional conflict", []string{"-p", "a", "extra"}, "cannot combine"},
		{"empty prompt + positional conflict", []string{"-p", "", "extra"}, "cannot combine"},
		{"interactive + positional conflict", []string{"-i", "a", "extra"}, "cannot combine"},
		{"continue + resume conflict", []string{"-c", "-r"}, "cannot combine"},
		{"worktree-ref without worktree", []string{"--worktree-ref", "main"}, "requires -w/--worktree"},
		{"empty worktree=", []string{"--worktree="}, "non-empty"},
		{"empty add-dir", []string{"--add-dir", "  "}, "non-empty"},
		{"empty json-schema", []string{"--json-schema", " "}, "cannot be empty"},
		{"empty system-prompt-file", []string{"--system-prompt-file="}, "cannot be empty"},
		{"overlapping tools", []string{"--allowed-tools", "view_file,edit", "--disallowed-tools", "edit"}, "both --allowed-tools and --disallowed-tools"},
		{"empty allowed-tools", []string{"--allowed-tools", " , "}, "at least one tool"},
		{"invalid permission", []string{"--permission", "yolo"}, "unknown --permission"},
		{"invalid backend", []string{"--backend", "local"}, "unknown --backend"},
		{"invalid output-format", []string{"--output-format", "xml"}, "unknown --output-format"},
		{"invalid input-format", []string{"--input-format", "yaml"}, "unknown --input-format"},
		{"invalid theme", []string{"--theme", "neon"}, "unknown --theme"},
		{"invalid verbosity", []string{"--verbosity", "trace"}, "unknown --verbosity"},
		{"invalid attempts", []string{"--attempts", "9"}, "--attempts must be"},
		{"sandbox conflict", []string{"--no-sandbox", "--host-is-sandboxed"}, "cannot combine"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseTopFlags(tc.args)
			if err == nil {
				t.Fatalf("ParseTopFlags(%v) succeeded, want error containing %q", tc.args, tc.wantSub)
			}
			if !strings.Contains(err.Error(), tc.wantSub) {
				t.Errorf("error = %q, want substring %q", err.Error(), tc.wantSub)
			}
		})
	}
}

func TestTopFlagSpecsUniqueAndComplete(t *testing.T) {
	specs := TopFlagSpecs()
	seenLong := map[string]bool{}
	seenShort := map[string]bool{}
	for _, sp := range specs {
		if sp.Long == "" || sp.Help == "" {
			t.Errorf("incomplete TopFlagSpec: %+v", sp)
		}
		if seenLong[sp.Long] {
			t.Errorf("duplicate long flag --%s", sp.Long)
		}
		seenLong[sp.Long] = true
		if sp.Short != "" {
			if len(sp.Short) != 1 {
				t.Errorf("short flag %q must be 1 char", sp.Short)
			}
			if seenShort[sp.Short] {
				t.Errorf("duplicate short flag -%s", sp.Short)
			}
			seenShort[sp.Short] = true
		}
	}
	for _, want := range []string{
		"prompt", "prompt-interactive", "json-schema", "input-format",
		"allowed-tools", "disallowed-tools", "max-turns", "max-budget-usd",
		"add-dir", "continue", "resume", "worktree", "worktree-ref",
		"theme", "fast", "zdr",
	} {
		if !seenLong[want] {
			t.Errorf("TopFlagSpecs missing expected Wave 2 flag --%s", want)
		}
	}
}
