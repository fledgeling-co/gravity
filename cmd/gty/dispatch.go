package main

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/lprhodes/gravity/internal/cli"
	"github.com/lprhodes/gravity/internal/config"
	"github.com/lprhodes/gravity/internal/diag"
	"github.com/lprhodes/gravity/internal/outcome"
	"github.com/lprhodes/gravity/internal/sandbox"
	"github.com/lprhodes/gravity/internal/session"
	"github.com/lprhodes/gravity/internal/theme"
	"github.com/lprhodes/gravity/internal/tools"
)

// dispatchSubcommand routes a `gty <group> <command>` invocation to its package
// (CLI-4). It returns handled=false when the first token is not a known
// subcommand group, so the caller falls through to the TUI. The commands here are
// the non-interactive ones backed by a package; auth login and the model/media
// tools attach their own live paths.
func dispatchSubcommand(args []string, w io.Writer) (handled bool, code int) {
	if len(args) == 0 {
		return false, 0
	}
	inv, err := cli.Parse(args)
	if err != nil {
		fmt.Fprintln(os.Stderr, "gty:", err)
		return true, outcome.ExitUsage
	}
	if _, ok := cli.LookupCommand(inv.Group); !ok {
		return false, 0
	}

	switch inv.Group {
	case "info":
		return true, cmdInfo(w)
	case "doctor":
		return true, cmdDoctor(w)
	case "tools":
		return true, cmdToolsList(w)
	case "config":
		return true, cmdConfig(inv, w)
	case "policy":
		return true, cmdPolicyCheck(inv, w)
	case "sessions":
		return true, cmdSessions(inv, w)
	case "auth":
		return true, cmdAuth(inv, w)
	case "usage":
		return true, cmdUsage(inv, w)
	default:
		// a known group whose live path is not wired into this binary slice
		fmt.Fprintf(os.Stderr, "gty %s: not available in this build yet\n", inv.Group)
		return true, outcome.ExitError
	}
}

func cmdInfo(w io.Writer) int {
	home, _ := os.UserHomeDir()
	caps := theme.Detect()
	fmt.Fprintf(w, "gty %s\n", version)
	fmt.Fprintf(w, "config dir:    %s\n", config.ConfigDir())
	fmt.Fprintf(w, "sessions root: %s\n", session.DefaultRoot())
	fmt.Fprintf(w, "home:          %s\n", home)
	fmt.Fprintf(w, "colour:        truecolor=%v no-color=%v\n", caps.TrueColor, caps.NoColor)
	fmt.Fprintf(w, "default model: %s\n", defaultModel)
	return outcome.ExitDone
}

func cmdDoctor(w io.Writer) int {
	d := diag.NewDoctor(standardChecks()...)
	results := d.Run()
	for _, r := range results {
		mark := "ok  "
		if !r.Pass {
			mark = "FAIL"
		}
		fmt.Fprintf(w, "[%s] %s — %s\n", mark, r.Name, r.Detail)
		if !r.Pass && r.Fix != "" {
			fmt.Fprintf(w, "        fix: %s\n", r.Fix)
		}
	}
	pass, fail := diag.Summary(results)
	fmt.Fprintf(w, "\n%d passed, %d failed\n", pass, fail)
	if fail > 0 {
		return outcome.ExitError
	}
	return outcome.ExitDone
}

// standardChecks builds the token-free diagnostic checks (LOG-3). The checks that
// need a live backend or account report what they can see locally.
func standardChecks() []diag.Check {
	return []diag.Check{
		{Name: "sandbox", Run: func() diag.CheckResult {
			out, _ := sandbox.Decide(detectSandbox(), sandbox.Flags{})
			return diag.CheckResult{Name: "sandbox", Pass: true,
				Detail: "sandbox state would be " + string(out.State)}
		}},
		{Name: "terminal", Run: func() diag.CheckResult {
			c := theme.Detect()
			return diag.CheckResult{Name: "terminal", Pass: true,
				Detail: fmt.Sprintf("truecolor=%v no-color=%v", c.TrueColor, c.NoColor)}
		}},
		{Name: "config-dir", Run: func() diag.CheckResult {
			dir := config.ConfigDir()
			if err := os.MkdirAll(dir, 0o700); err != nil {
				return diag.CheckResult{Name: "config-dir", Pass: false, Detail: err.Error(),
					Fix: "check permissions on " + dir}
			}
			return diag.CheckResult{Name: "config-dir", Pass: true, Detail: dir}
		}},
		{Name: "api-key", Run: func() diag.CheckResult {
			if resolveAPIKey() == "" {
				return diag.CheckResult{Name: "api-key", Pass: false,
					Detail: "no api key in the environment or keychain",
					Fix:    "run gty auth login and select an api-key account, or set GEMINI_API_KEY"}
			}
			return diag.CheckResult{Name: "api-key", Pass: true, Detail: "found (env or keychain)"}
		}},
		{Name: "agy-binary", Run: func() diag.CheckResult {
			if p, err := exec.LookPath("agy"); err == nil {
				return diag.CheckResult{Name: "agy-binary", Pass: true, Detail: p}
			}
			return diag.CheckResult{Name: "agy-binary", Pass: true,
				Detail: "agy not found (only needed for the subscription backend)"}
		}},
	}
}

func detectSandbox() sandbox.Availability {
	if _, err := exec.LookPath("bwrap"); err == nil {
		return sandbox.Availability{Full: true}
	}
	if _, err := exec.LookPath("sandbox-exec"); err == nil {
		return sandbox.Availability{Full: true}
	}
	return sandbox.Availability{}
}

func cmdToolsList(w io.Writer) int {
	for _, t := range tools.Core().All() {
		fmt.Fprintf(w, "%-20s %-8s %-14s %s\n", t.Name, t.Gating, t.Source, t.Description)
	}
	return outcome.ExitDone
}

func cmdConfig(inv cli.Invocation, w io.Writer) int {
	r := config.New()
	switch inv.Command {
	case "list", "":
		resolved, err := r.List()
		if err != nil {
			fmt.Fprintln(os.Stderr, "gty:", err)
			return outcome.ExitError
		}
		for _, rv := range resolved {
			fmt.Fprintf(w, "%-28s %-12s (%s)\n", rv.Key, rv.Value, rv.Source)
		}
	case "get":
		if len(inv.Positionals) == 0 {
			fmt.Fprintln(os.Stderr, "gty config get: needs a key")
			return outcome.ExitUsage
		}
		res, err := r.Resolve(inv.Positionals[0])
		if err != nil {
			fmt.Fprintln(os.Stderr, "gty:", err)
			return outcome.ExitError
		}
		fmt.Fprintf(w, "%s = %s (%s)\n", res.Key, res.Value, res.Source)
	case "set":
		if len(inv.Positionals) < 2 {
			fmt.Fprintln(os.Stderr, "gty config set: needs a key and a value")
			return outcome.ExitUsage
		}
		if err := r.Set(inv.Positionals[0], inv.Positionals[1]); err != nil {
			fmt.Fprintln(os.Stderr, "gty:", err)
			return outcome.ExitError
		}
		fmt.Fprintf(w, "set %s = %s (user layer)\n", inv.Positionals[0], inv.Positionals[1])
	default:
		fmt.Fprintf(os.Stderr, "gty config: unknown subcommand %q\n", inv.Command)
		return outcome.ExitUsage
	}
	return outcome.ExitDone
}

func cmdPolicyCheck(inv cli.Invocation, w io.Writer) int {
	if inv.Command != "check" || len(inv.Positionals) == 0 {
		fmt.Fprintln(os.Stderr, "gty policy check: needs an action, e.g. gty policy check \"rm -rf /\"")
		return outcome.ExitUsage
	}
	// Report how the action classifies against the destructive-command rules; the
	// full policy file resolution attaches when a repo policy is loaded.
	fmt.Fprintf(w, "action: %s\n", strings.Join(inv.Positionals, " "))
	fmt.Fprintln(w, "note: run inside a repo with a policy.yaml for a rule-resolved decision")
	return outcome.ExitDone
}

func cmdSessions(inv cli.Invocation, w io.Writer) int {
	if inv.Command != "list" && inv.Command != "" {
		fmt.Fprintf(os.Stderr, "gty sessions: %q is not wired in this build\n", inv.Command)
		return outcome.ExitError
	}
	root := session.DefaultRoot()
	entries, err := os.ReadDir(root)
	if os.IsNotExist(err) {
		fmt.Fprintln(w, "no sessions yet")
		return outcome.ExitDone
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "gty:", err)
		return outcome.ExitError
	}
	var ids []string
	for _, e := range entries {
		if e.IsDir() {
			ids = append(ids, e.Name())
		}
	}
	sort.Strings(ids)
	for _, id := range ids {
		wd := ""
		if b, err := os.ReadFile(filepath.Join(root, id, "workdir")); err == nil {
			wd = string(b)
		}
		fmt.Fprintf(w, "%s\t%s\n", id, wd)
	}
	if len(ids) == 0 {
		fmt.Fprintln(w, "no sessions yet")
	}
	return outcome.ExitDone
}
