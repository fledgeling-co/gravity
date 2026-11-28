package main

import (
	"bytes"
	"os/exec"
	"strings"
	"testing"

	"github.com/fledgeling-co/gravity/internal/cli"
	"github.com/fledgeling-co/gravity/internal/outcome"
)

func TestGenerateCompletionContentsAndDynamicHooks(t *testing.T) {
	for _, shell := range []string{"bash", "zsh", "fish"} {
		t.Run(shell, func(t *testing.T) {
			script, err := GenerateCompletion(shell)
			if err != nil {
				t.Fatalf("GenerateCompletion(%s): %v", shell, err)
			}
			// Must contain registered command groups from cli.Registry plus Wave 2 groups.
			for _, group := range []string{"auth", "config", "sessions", "mcp", "completions", "update", "worktree"} {
				if !strings.Contains(script, group) {
					t.Errorf("%s completion missing command group %q", shell, group)
				}
			}
			// Must contain Wave 2 top-level flags derived from TopFlagSpecs.
			for _, flag := range []string{"json-schema", "input-format", "max-turns", "max-budget-usd", "add-dir", "worktree-ref"} {
				if !strings.Contains(script, flag) {
					t.Errorf("%s completion missing flag %q", shell, flag)
				}
			}
			// Must wire dynamic runtime hooks for models, profiles, and sessions.
			for _, hook := range []string{"gty models list", "gty config configurations list", "gty sessions list"} {
				if !strings.Contains(script, hook) {
					t.Errorf("%s completion missing dynamic hook %q", shell, hook)
				}
			}
		})
	}
}

func TestCmdCompletionsDispatchAndUsageErrors(t *testing.T) {
	t.Run("missing shell returns ExitUsage", func(t *testing.T) {
		var buf bytes.Buffer
		code := cmdCompletions(cli.Invocation{Group: "completions"}, &buf)
		if code != outcome.ExitUsage {
			t.Errorf("code=%d, want %d", code, outcome.ExitUsage)
		}
	})

	t.Run("unknown shell returns ExitUsage", func(t *testing.T) {
		var buf bytes.Buffer
		code := cmdCompletions(cli.Invocation{Group: "completions", Command: "powershell"}, &buf)
		if code != outcome.ExitUsage {
			t.Errorf("code=%d, want %d", code, outcome.ExitUsage)
		}
	})

	t.Run("valid shell writes script and exits 0", func(t *testing.T) {
		var buf bytes.Buffer
		code := cmdCompletions(cli.Invocation{Group: "completions", Command: "bash"}, &buf)
		if code != outcome.ExitDone {
			t.Fatalf("code=%d, want %d", code, outcome.ExitDone)
		}
		if !strings.Contains(buf.String(), "complete -F _gty_complete gty") {
			t.Errorf("unexpected bash completion output: %q", buf.String())
		}
	})
}

func TestCompletionScriptsPassShellSyntaxChecks(t *testing.T) {
	checks := []struct {
		shell    string
		bin      string
		args     []string
		required bool
	}{
		{"bash", "bash", []string{"-n"}, true},
		{"zsh", "zsh", []string{"-n"}, true},
		{"fish", "fish", []string{"-n"}, false},
	}

	for _, tc := range checks {
		t.Run(tc.shell, func(t *testing.T) {
			binPath, err := exec.LookPath(tc.bin)
			if err != nil {
				if tc.required {
					t.Fatalf("%s binary not found in PATH: %v", tc.bin, err)
				}
				t.Skipf("%s not installed; skipping syntax check", tc.bin)
			}
			script, err := GenerateCompletion(tc.shell)
			if err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(binPath, tc.args...)
			cmd.Stdin = strings.NewReader(script)
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("%s %v failed: %v\noutput:\n%s\nscript:\n%s", tc.bin, tc.args, err, out, script)
			}
		})
	}
}
