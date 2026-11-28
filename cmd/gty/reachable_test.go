package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/fledgeling-co/gravity/internal/cli"
)

// Every CLI-4 command group must be reachable: either wired to a real
// implementation, or explicitly deferred with a reason. A group in neither map
// is a command that silently falls through — the exact gap that let auth/usage
// ship unreachable. This gate makes "wired" checkable.
func TestEveryCommandReachable(t *testing.T) {
	for _, c := range cli.Registry {
		if c.Group == "" {
			continue // the bare interactive/headless entry is not a dispatch group
		}
		_, impl := implementedGroups[c.Group]
		reason, deferred := deferredGroups[c.Group]
		if !impl && !deferred {
			t.Errorf("command group %q is neither implemented nor deferred-with-reason (silently falls through)", c.Group)
		}
		if deferred && strings.TrimSpace(reason) == "" {
			t.Errorf("deferred group %q has an empty reason", c.Group)
		}
		if impl && deferred {
			t.Errorf("group %q is both implemented and deferred", c.Group)
		}
	}
}

// All CLI-4 groups are now wired; any group missing an API key or required args
// fails cleanly with a non-zero exit code rather than falling through.
func TestAllGemapiGroupsHandled(t *testing.T) {
	t.Setenv("GEMINI_API_KEY", "")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if len(deferredGroups) != 0 {
		t.Fatalf("expected all CLI-4 groups implemented, remaining deferred: %v", deferredGroups)
	}
	for _, args := range [][]string{
		{"research", "what is Go"},
		{"analyze"},
		{"image", "blueprint"},
		{"files", "list"},
		{"agent", "list", "environments"},
		{"agent", "run", "what is Go"},
	} {
		var buf bytes.Buffer
		handled, code := dispatchSubcommand(args, &buf)
		if !handled || code == 0 {
			t.Errorf("%v without key/args should be handled and non-zero: handled=%v code=%d", args, handled, code)
		}
	}
	// Leaf command positional forwarding: `research "what is Go"` must reach the
	// missing-key check (ExitError), not ExitUsage for an empty prompt.
	var leafBuf bytes.Buffer
	if handled, code := dispatchSubcommand([]string{"research", "what is Go"}, &leafBuf); !handled || code != 1 {
		t.Errorf("leaf research positional forwarding: handled=%v code=%d, want handled=true code=1 (ExitError)", handled, code)
	}
}

// The newly wired groups return success on their read paths.
func TestWiredGroupsRun(t *testing.T) {
	for _, args := range [][]string{
		{"models", "list"}, {"mcp", "list"}, {"migrate", "agy"}, {"eval", "list"},
	} {
		var buf bytes.Buffer
		handled, code := dispatchSubcommand(args, &buf)
		if !handled || code != 0 {
			t.Errorf("%v: handled=%v code=%d out=%q", args, handled, code, buf.String())
		}
	}
}
