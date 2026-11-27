package main

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/lprhodes/gravity/internal/cli"
	"github.com/lprhodes/gravity/internal/config"
	"github.com/lprhodes/gravity/internal/outcome"
	"github.com/lprhodes/gravity/internal/policy"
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
	// Internal: the gated MCP tool server a driven agy spawns (MODEL-9). Not a
	// user-facing command, so it is intercepted before cli.Parse.
	if args[0] == "__acp-tools" {
		return true, cmdACPTools(args[1:])
	}
	inv, err := cli.Parse(args)
	if err != nil {
		fmt.Fprintln(os.Stderr, "gty:", err)
		return true, outcome.ExitUsage
	}
	if _, ok := cli.LookupCommand(inv.Group); !ok {
		return false, 0
	}

	// Global --format=NAME[ATTRIBUTES](PROJECTION) (CLI-2, CLI-3).
	var fmtSpec cli.Format
	hasFmt := false
	if rawFmt := strings.TrimSpace(inv.Flags["format"]); rawFmt != "" {
		parsed, ferr := cli.ParseFormat(rawFmt)
		if ferr != nil {
			fmt.Fprintln(os.Stderr, "gty:", ferr)
			return true, outcome.ExitUsage
		}
		fmtSpec, hasFmt = parsed, true
		if fmtSpec.Name != "none" {
			if done, fcode := formatSubcommand(inv, fmtSpec, w); done {
				return true, fcode
			}
		}
	}
	targetW := w
	var capBuf strings.Builder
	if hasFmt {
		if fmtSpec.Name == "none" {
			targetW = io.Discard
		} else {
			targetW = &capBuf
		}
	}
	finish := func(code int) (bool, int) {
		if hasFmt && fmtSpec.Name != "none" && code == outcome.ExitDone {
			formatPlainFallback(w, fmtSpec, capBuf.String())
		}
		return true, code
	}

	switch inv.Group {
	case "info":
		return finish(cmdInfo(targetW))
	case "doctor":
		return finish(cmdDoctor(inv, targetW))
	case "tools":
		return finish(cmdToolsList(targetW))
	case "config":
		return finish(cmdConfig(inv, targetW))
	case "policy":
		return finish(cmdPolicyCheck(inv, targetW))
	case "sessions":
		return finish(cmdSessions(inv, targetW))
	case "auth":
		return finish(cmdAuth(inv, targetW))
	case "usage":
		return finish(cmdUsage(inv, targetW))
	case "models":
		return finish(cmdModels(inv, targetW))
	case "research":
		return finish(cmdResearch(leafArgs(inv), inv.Flags, inv.Bools["max"], targetW))
	case "analyze":
		return finish(cmdAnalyze(leafArgs(inv), inv.Flags, targetW))
	case "image":
		return finish(cmdImage(leafArgs(inv), inv.Flags, targetW))
	case "files":
		return finish(cmdFiles(inv.Command, inv.Positionals, targetW))
	case "agent":
		return finish(cmdAgent(inv.Command, inv.Positionals, inv.Flags, targetW))
	case "tts", "music", "video", "transcribe":
		return finish(cmdMedia(inv.Group, mediaArgs(inv), targetW))
	case "mcp":
		return finish(cmdMCPManage(inv, targetW))
	case "migrate":
		return finish(cmdMigrate(inv, targetW))
	case "acp":
		return true, cmdACP(w)
	case "eval":
		return finish(cmdEval(inv, targetW))
	case "plugin":
		return finish(cmdPlugin(inv, targetW))
	case "marketplace":
		return finish(cmdMarketplace(inv, targetW))
	case "skills":
		return finish(cmdSkills(inv, targetW))
	default:
		// A known group that is not wired in this build must say WHY (a live
		// credential or endpoint it needs), never a bare "not available". The
		// deferredGroups map is the single source, and TestEveryCommandReachable
		// fails if a CLI-4 group is neither implemented above nor listed there.
		if reason, ok := deferredGroups[inv.Group]; ok {
			fmt.Fprintf(os.Stderr, "gty %s: %s\n", inv.Group, reason)
			return true, outcome.ExitError
		}
		fmt.Fprintf(os.Stderr, "gty %s: not implemented\n", inv.Group)
		return true, outcome.ExitError
	}
}

// leafArgs returns all positional arguments for a leaf command group (where
// cli.Parse puts the first positional into inv.Command).
func leafArgs(inv cli.Invocation) []string {
	if inv.Command == "" {
		return inv.Positionals
	}
	out := make([]string, 0, 1+len(inv.Positionals))
	out = append(out, inv.Command)
	out = append(out, inv.Positionals...)
	return out
}

// mediaArgs builds the subprocess argv forwarded to `gemini-api <tool>`,
// preserving positionals plus non-global flags (--input=..., --out=..., bools)
// so media flags are not stripped by Gravity's subcommand parser (GAPI-5).
func mediaArgs(inv cli.Invocation) []string {
	out := append([]string(nil), leafArgs(inv)...)
	fkeys := make([]string, 0, len(inv.Flags))
	for k := range inv.Flags {
		if cli.IsGlobalFlag(k) {
			continue
		}
		fkeys = append(fkeys, k)
	}
	sort.Strings(fkeys)
	for _, k := range fkeys {
		out = append(out, "--"+k+"="+inv.Flags[k])
	}
	bkeys := make([]string, 0, len(inv.Bools))
	for k := range inv.Bools {
		if cli.IsGlobalFlag(k) {
			continue
		}
		bkeys = append(bkeys, k)
	}
	sort.Strings(bkeys)
	for _, k := range bkeys {
		if inv.Bools[k] {
			out = append(out, "--"+k)
		} else {
			out = append(out, "--no-"+k)
		}
	}
	return out
}

// implementedGroups is every CLI-4 group wired to a real implementation above.
var implementedGroups = map[string]bool{
	"": true, "info": true, "doctor": true, "tools": true, "config": true,
	"policy": true, "sessions": true, "auth": true, "usage": true, "models": true,
	"mcp": true, "migrate": true, "acp": true, "eval": true,
	"plugin": true, "marketplace": true, "skills": true,
	"research": true, "analyze": true, "image": true, "files": true, "agent": true,
	"tts": true, "music": true, "video": true, "transcribe": true,
}

// deferredGroups are CLI-4 groups deliberately not wired yet (currently empty;
// all 26 CLI-4 groups dispatch to real implementations).
var deferredGroups = map[string]string{}

func cmdInfo(w io.Writer) int {
	home, _ := os.UserHomeDir()
	caps := theme.Detect()
	fmt.Fprintf(w, "gty %s\n", version)
	fmt.Fprintf(w, "config dir:    %s\n", config.ConfigDir())
	fmt.Fprintf(w, "sessions root: %s\n", session.DefaultRoot())
	fmt.Fprintf(w, "home:          %s\n", home)
	fmt.Fprintf(w, "colour:        truecolor=%v no-color=%v\n", caps.TrueColor, caps.NoColor)
	fmt.Fprintf(w, "default model: %s\n", defaultModelID())
	return outcome.ExitDone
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
	cwd, _ := os.Getwd()
	repo := inv.Bools["repo"]
	fail := func(err error) int {
		fmt.Fprintln(os.Stderr, "gty:", err)
		return outcome.ExitError
	}
	switch inv.Command {
	case "list", "":
		resolved, err := configResolver().List()
		if err != nil {
			return fail(err)
		}
		for _, rv := range resolved {
			fmt.Fprintf(w, "%-28s %-12s (%s)\n", rv.Key, rv.Value, rv.Source)
		}
	case "get":
		if len(inv.Positionals) == 0 {
			fmt.Fprintln(os.Stderr, "gty config get: needs a key")
			return outcome.ExitUsage
		}
		res, err := configResolver().Resolve(inv.Positionals[0])
		if err != nil {
			return fail(err)
		}
		fmt.Fprintf(w, "%s = %s (%s)\n", res.Key, res.Value, res.Source)
	case "set":
		if len(inv.Positionals) < 2 {
			fmt.Fprintln(os.Stderr, "gty config set: needs a key and a value")
			return outcome.ExitUsage
		}
		key, val := inv.Positionals[0], inv.Positionals[1]
		if repo {
			if err := config.WriteRepo(cwd, key, val); err != nil {
				return fail(err)
			}
			fmt.Fprintf(w, "set %s = %s in %s\n", key, val, config.RepoSettingsPath(cwd))
			// A repository may only tighten a security setting (CFG-3); say so when
			// this value does not take effect.
			if res, err := configResolver().Resolve(key); err == nil && res.Source != config.LayerRepo {
				fmt.Fprintf(w, "note: a repository can only make %s stricter, so it stays %s (from %s)\n", key, res.Value, res.Source)
			}
			break
		}
		if err := config.WriteUser(selectedConfig, key, val); err != nil {
			return fail(err)
		}
		fmt.Fprintf(w, "set %s = %s in configuration %s\n", key, val, configName())
	case "unset":
		if len(inv.Positionals) == 0 {
			fmt.Fprintln(os.Stderr, "gty config unset: needs a key")
			return outcome.ExitUsage
		}
		key := inv.Positionals[0]
		var err error
		where := "configuration " + configName()
		if repo {
			err, where = config.UnsetRepo(cwd, key), config.RepoSettingsPath(cwd)
		} else {
			err = config.UnsetUser(selectedConfig, key)
		}
		if err != nil {
			return fail(err)
		}
		fmt.Fprintf(w, "unset %s in %s\n", key, where)
	case "configurations":
		return cmdConfigurations(inv, w)
	default:
		fmt.Fprintf(os.Stderr, "gty config: unknown subcommand %q\n", inv.Command)
		return outcome.ExitUsage
	}
	return outcome.ExitDone
}

// configName is the configuration this command writes: --config, or the active one.
func configName() string {
	if selectedConfig != "" {
		return selectedConfig
	}
	return config.ActiveConfigurationName()
}

// cmdConfigurations handles `gty config configurations create|activate|list`
// (CFG-2): separate named profiles, one active.
func cmdConfigurations(inv cli.Invocation, w io.Writer) int {
	sub, name := "list", ""
	if len(inv.Positionals) > 0 {
		sub = inv.Positionals[0]
	}
	if len(inv.Positionals) > 1 {
		name = inv.Positionals[1]
	}
	switch sub {
	case "list":
		names, err := config.ListConfigurations()
		if err != nil {
			fmt.Fprintln(os.Stderr, "gty:", err)
			return outcome.ExitError
		}
		active := config.ActiveConfigurationName()
		if len(names) == 0 {
			fmt.Fprintf(w, "no configurations yet; %s is used and is created by the first gty config set\n", active)
			return outcome.ExitDone
		}
		for _, n := range names {
			mark := "  "
			if n == active {
				mark = "❯ "
			}
			fmt.Fprintln(w, mark+n)
		}
	case "create", "activate":
		if name == "" {
			fmt.Fprintf(os.Stderr, "gty config configurations %s: needs a name\n", sub)
			return outcome.ExitUsage
		}
		var err error
		if sub == "create" {
			err = config.CreateConfiguration(name)
		} else {
			err = config.ActivateConfiguration(name)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "gty:", err)
			return outcome.ExitError
		}
		verb := map[string]string{"create": "created", "activate": "activated"}[sub]
		fmt.Fprintf(w, "%s configuration %s\n", verb, name)
	default:
		fmt.Fprintf(os.Stderr, "gty config configurations: unknown subcommand %q (use list, create or activate)\n", sub)
		return outcome.ExitUsage
	}
	return outcome.ExitDone
}

func cmdPolicyCheck(inv cli.Invocation, w io.Writer) int {
	if inv.Command != "check" || len(inv.Positionals) == 0 {
		fmt.Fprintln(os.Stderr, "gty policy check: needs an action, e.g. gty policy check \"rm -rf /\"")
		return outcome.ExitUsage
	}
	action := strings.Join(inv.Positionals, " ")
	fmt.Fprintf(w, "action: %s\n", action)
	cwd, _ := os.Getwd()
	pol := loadPolicy(cwd)
	if dec, ok := pol.Evaluate(policy.Action{Tool: "run_command", Command: action}); ok {
		fmt.Fprintf(w, "policy rule: %s\n", dec)
	} else {
		fmt.Fprintln(w, "policy rule: none (mode decides)")
	}
	if destructive, why := policy.IsDestructive(action); destructive {
		fmt.Fprintf(w, "destructive: yes (%s) — needs approval in every mode (POL-4)\n", why)
	} else {
		fmt.Fprintln(w, "destructive: no")
	}
	return outcome.ExitDone
}

func cmdSessions(inv cli.Invocation, w io.Writer) int {
	root := session.DefaultRoot()
	switch inv.Command {
	case "list", "":
		return listSessions(root, w)
	case "describe":
		if len(inv.Positionals) == 0 {
			fmt.Fprintln(os.Stderr, "gty sessions describe: needs a session id")
			return outcome.ExitUsage
		}
		s, err := session.Open(root, inv.Positionals[0])
		if err != nil {
			fmt.Fprintln(os.Stderr, "gty:", err)
			return outcome.ExitError
		}
		defer s.Close()
		evs, _ := s.Events()
		fmt.Fprintf(w, "session %s\t%d events\n", s.ID, len(evs))
		return outcome.ExitDone
	case "fork":
		if len(inv.Positionals) < 1 {
			fmt.Fprintln(os.Stderr, "gty sessions fork: needs a source session id")
			return outcome.ExitUsage
		}
		dst := inv.Positionals[0] + "-fork"
		atTurn := 0
		if t := inv.Flags["at-turn"]; t != "" {
			atTurn, _ = strconv.Atoi(t)
		}
		s, err := session.Fork(root, inv.Positionals[0], dst, atTurn)
		if err != nil {
			fmt.Fprintln(os.Stderr, "gty:", err)
			return outcome.ExitError
		}
		s.Close()
		fmt.Fprintf(w, "forked %s → %s at turn %d\n", inv.Positionals[0], dst, atTurn)
		return outcome.ExitDone
	case "search":
		if len(inv.Positionals) == 0 {
			fmt.Fprintln(os.Stderr, "gty sessions search: needs a query")
			return outcome.ExitUsage
		}
		return searchSessions(root, inv.Positionals[0], w)
	case "resume":
		fmt.Fprintln(w, "resume reopens a session in the TUI; run `gty` in the session's directory to be offered it (TUI-15)")
		return outcome.ExitDone
	default:
		fmt.Fprintf(os.Stderr, "gty sessions: unknown subcommand %q\n", inv.Command)
		return outcome.ExitUsage
	}
}

func listSessions(root string, w io.Writer) int {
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

func searchSessions(root, query string, w io.Writer) int {
	entries, err := os.ReadDir(root)
	if err != nil {
		fmt.Fprintln(w, "no sessions yet")
		return outcome.ExitDone
	}
	hits := 0
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		s, err := session.Open(root, e.Name())
		if err != nil {
			continue
		}
		evs, _ := s.Search(query)
		s.Close()
		if len(evs) > 0 {
			fmt.Fprintf(w, "%s\t%d match(es)\n", e.Name(), len(evs))
			hits++
		}
	}
	if hits == 0 {
		fmt.Fprintf(w, "no sessions match %q\n", query)
	}
	return outcome.ExitDone
}
