package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fledgeling-co/gravity/internal/cli"
	"github.com/fledgeling-co/gravity/internal/outcome"
)

func buildFixtureCLIMarketplace(t *testing.T) string {
	t.Helper()
	mk := t.TempDir()
	write := func(rel, body string) {
		full := filepath.Join(mk, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(".gravity-plugin/marketplace.json", `{"name":"acme-cli","plugins":[
		{"name":"toolkit","source":"./plugins/toolkit","version":"2.1.0","description":"Engineering toolkit"}
	]}`)
	write("CHANGELOG.md", "# Acme CLI Marketplace\n- Added toolkit 2.1.0\n")
	write("plugins/toolkit/.gravity-plugin/plugin.json", `{"name":"toolkit","version":"2.1.0","description":"Engineering toolkit"}`)
	write("plugins/toolkit/skills/code-audit/SKILL.md", "---\ndescription: Audit Go packages\n---\n# code-audit\n")
	write("plugins/toolkit/commands/check.md", "---\ndescription: Run checks\n---\nCheck everything.\n")
	write("plugins/toolkit/.mcp.json", `{"servers":[{"name":"audit-mcp","transport":"http","url":"https://mcp.example.com/audit"}]}`)
	write("plugins/toolkit/hooks/hooks.json", `{"hooks":{"pre_tool":[{"command":"true"}]}}`)
	write("plugins/toolkit/CHANGELOG.md", "# Toolkit Changelog\n- v2.1.0 initial toolkit\n")
	return mk
}

// EXT-11: end-to-end test of `gty marketplace`, `gty plugin`, and `gty skills`
// CLI subcommands against an isolated XDG config dir.
func TestPluginMarketplaceAndSkillsCLI(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, ".local", "state"))
	selectedConfig = ""
	t.Cleanup(func() { selectedConfig = "" })

	mk := buildFixtureCLIMarketplace(t)

	run := func(fn func(cli.Invocation, *bytes.Buffer) int, inv cli.Invocation) (int, string) {
		var buf bytes.Buffer
		return fn(inv, &buf), buf.String()
	}
	runMkt := func(inv cli.Invocation) (int, string) {
		return run(func(i cli.Invocation, b *bytes.Buffer) int { return cmdMarketplace(i, b) }, inv)
	}
	runPlug := func(inv cli.Invocation) (int, string) {
		return run(func(i cli.Invocation, b *bytes.Buffer) int { return cmdPlugin(i, b) }, inv)
	}
	runSk := func(inv cli.Invocation) (int, string) {
		return run(func(i cli.Invocation, b *bytes.Buffer) int { return cmdSkills(i, b) }, inv)
	}

	// 1. Marketplace add, list, changelog, auto-update, update.
	if code, out := runMkt(cli.Invocation{Group: "marketplace", Command: "add", Positionals: []string{mk}}); code != outcome.ExitDone || !strings.Contains(out, "added marketplace acme-cli") {
		t.Fatalf("marketplace add: code=%d out=%q", code, out)
	}
	if code, out := runMkt(cli.Invocation{Group: "marketplace", Command: "list"}); code != outcome.ExitDone || !strings.Contains(out, "acme-cli") {
		t.Fatalf("marketplace list: code=%d out=%q", code, out)
	}
	if code, out := runMkt(cli.Invocation{Group: "marketplace", Command: "changelog", Positionals: []string{"acme-cli"}}); code != outcome.ExitDone || !strings.Contains(out, "Added toolkit 2.1.0") {
		t.Fatalf("marketplace changelog: code=%d out=%q", code, out)
	}
	if code, out := runMkt(cli.Invocation{Group: "marketplace", Command: "auto-update", Positionals: []string{"on"}}); code != outcome.ExitDone || !strings.Contains(out, "true") {
		t.Fatalf("marketplace auto-update: code=%d out=%q", code, out)
	}
	if code, out := runMkt(cli.Invocation{Group: "marketplace", Command: "update", Positionals: []string{"acme-cli"}}); code != outcome.ExitDone || !strings.Contains(out, "local") {
		t.Fatalf("marketplace update: code=%d out=%q", code, out)
	}

	// 2. Plugin search, install (unqualified unambiguous name), list, details, changelog, validate.
	if code, out := runPlug(cli.Invocation{Group: "plugin", Command: "search", Positionals: []string{"audit"}}); code != outcome.ExitDone || !strings.Contains(out, "toolkit@acme-cli") {
		t.Fatalf("plugin search: code=%d out=%q", code, out)
	}
	if code, out := runPlug(cli.Invocation{Group: "plugin", Command: "install", Positionals: []string{"toolkit"}}); code != outcome.ExitDone || !strings.Contains(out, "installed toolkit@acme-cli") {
		t.Fatalf("plugin install: code=%d out=%q", code, out)
	}
	if code, out := runPlug(cli.Invocation{Group: "plugin", Command: "list"}); code != outcome.ExitDone || !strings.Contains(out, "toolkit@acme-cli") || !strings.Contains(out, "enabled") {
		t.Fatalf("plugin list: code=%d out=%q", code, out)
	}
	if code, out := runPlug(cli.Invocation{Group: "plugin", Command: "details", Positionals: []string{"toolkit"}}); code != outcome.ExitDone ||
		!strings.Contains(out, "code-audit") || !strings.Contains(out, "audit-mcp") || !strings.Contains(out, "token cost:") {
		t.Fatalf("plugin details: code=%d out=%q", code, out)
	}
	if code, out := runPlug(cli.Invocation{Group: "plugin", Command: "changelog", Positionals: []string{"toolkit"}}); code != outcome.ExitDone || !strings.Contains(out, "v2.1.0 initial toolkit") {
		t.Fatalf("plugin changelog: code=%d out=%q", code, out)
	}
	if code, out := runPlug(cli.Invocation{Group: "plugin", Command: "validate", Positionals: []string{"toolkit"}}); code != outcome.ExitDone || !strings.Contains(out, "valid plugin") {
		t.Fatalf("plugin validate: code=%d out=%q", code, out)
	}

	// 3. Skills list, search, info, disable/enable via skill name.
	if code, out := runSk(cli.Invocation{Group: "skills", Command: "list"}); code != outcome.ExitDone || !strings.Contains(out, "code-audit") {
		t.Fatalf("skills list: code=%d out=%q", code, out)
	}
	if code, out := runSk(cli.Invocation{Group: "skills", Command: "search", Positionals: []string{"audit"}}); code != outcome.ExitDone || !strings.Contains(out, "code-audit") {
		t.Fatalf("skills search: code=%d out=%q", code, out)
	}
	if code, out := runSk(cli.Invocation{Group: "skills", Command: "info", Positionals: []string{"code-audit"}}); code != outcome.ExitDone || !strings.Contains(out, "toolkit@acme-cli") {
		t.Fatalf("skills info: code=%d out=%q", code, out)
	}
	if code, out := runSk(cli.Invocation{Group: "skills", Command: "disable", Positionals: []string{"code-audit"}}); code != outcome.ExitDone || !strings.Contains(out, "disabled") {
		t.Fatalf("skills disable: code=%d out=%q", code, out)
	}
	// Disabled plugin's skill must no longer show up in `gty skills list`.
	if code, out := runSk(cli.Invocation{Group: "skills", Command: "list"}); code != outcome.ExitDone || strings.Contains(out, "code-audit") {
		t.Fatalf("skills list should exclude disabled plugin's skill: code=%d out=%q", code, out)
	}
	if code, out := runSk(cli.Invocation{Group: "skills", Command: "enable", Positionals: []string{"code-audit"}}); code != outcome.ExitDone || !strings.Contains(out, "enabled") {
		t.Fatalf("skills enable: code=%d out=%q", code, out)
	}

	// 4. Plugin disable, enable, doctor (detect broken symlink + --fix), uninstall, skills install.
	if code, out := runPlug(cli.Invocation{Group: "plugin", Command: "disable", Positionals: []string{"toolkit"}}); code != outcome.ExitDone || !strings.Contains(out, "disabled toolkit") {
		t.Fatalf("plugin disable: code=%d out=%q", code, out)
	}
	if code, out := runPlug(cli.Invocation{Group: "plugin", Command: "enable", Positionals: []string{"toolkit"}}); code != outcome.ExitDone || !strings.Contains(out, "enabled toolkit") {
		t.Fatalf("plugin enable: code=%d out=%q", code, out)
	}

	brokenSym := filepath.Join(mk, "plugins", "toolkit", "skills", "dead-link")
	if err := os.Symlink(filepath.Join(home, "nonexistent"), brokenSym); err != nil {
		t.Fatal(err)
	}
	if code, out := runPlug(cli.Invocation{Group: "plugin", Command: "doctor"}); code != outcome.ExitError || !strings.Contains(out, "broken symlink") {
		t.Fatalf("plugin doctor should fail on broken symlink: code=%d out=%q", code, out)
	}
	if code, out := runPlug(cli.Invocation{Group: "plugin", Command: "doctor", Bools: map[string]bool{"fix": true}}); code != outcome.ExitDone || !strings.Contains(out, "[fixed]") {
		t.Fatalf("plugin doctor --fix should repair broken symlink: code=%d out=%q", code, out)
	}

	if code, out := runPlug(cli.Invocation{Group: "plugin", Command: "uninstall", Positionals: []string{"toolkit"}}); code != outcome.ExitDone || !strings.Contains(out, "uninstalled toolkit") {
		t.Fatalf("plugin uninstall: code=%d out=%q", code, out)
	}
	// Reinstall by skill name via `gty skills install code-audit`.
	if code, out := runSk(cli.Invocation{Group: "skills", Command: "install", Positionals: []string{"code-audit"}}); code != outcome.ExitDone || !strings.Contains(out, "installed plugin toolkit@acme-cli") {
		t.Fatalf("skills install by skill name: code=%d out=%q", code, out)
	}

	// 5. Marketplace remove cleans up.
	if code, out := runMkt(cli.Invocation{Group: "marketplace", Command: "remove", Positionals: []string{"acme-cli"}}); code != outcome.ExitDone || !strings.Contains(out, "removed marketplace acme-cli") {
		t.Fatalf("marketplace remove: code=%d out=%q", code, out)
	}
}
