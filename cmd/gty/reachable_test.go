package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/lprhodes/gravity/internal/cli"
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

// A deferred group reports its reason and exits non-zero, never a bare
// "not available".
func TestDeferredGroupExplains(t *testing.T) {
	var buf bytes.Buffer
	// research is deferred; dispatch writes the reason to stderr, so just assert
	// it is handled and non-zero (stderr not captured here).
	handled, code := dispatchSubcommand([]string{"research", "what is Go"}, &buf)
	if !handled || code == 0 {
		t.Errorf("a deferred group should be handled and non-zero: handled=%v code=%d", handled, code)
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
