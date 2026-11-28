package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/fledgeling-co/gravity/internal/outcome"
)

func TestDispatchInfo(t *testing.T) {
	var buf bytes.Buffer
	handled, code := dispatchSubcommand([]string{"info"}, &buf)
	if !handled || code != outcome.ExitDone {
		t.Fatalf("info handled=%v code=%d", handled, code)
	}
	if !strings.Contains(buf.String(), "config dir:") {
		t.Errorf("info output = %q", buf.String())
	}
}

func TestDispatchToolsList(t *testing.T) {
	var buf bytes.Buffer
	handled, _ := dispatchSubcommand([]string{"tools", "list"}, &buf)
	if !handled || !strings.Contains(buf.String(), "view_file") || !strings.Contains(buf.String(), "run_command") {
		t.Errorf("tools list = %q", buf.String())
	}
}

func TestDispatchConfigGetSet(t *testing.T) {
	var buf bytes.Buffer
	handled, code := dispatchSubcommand([]string{"config", "get", "concurrency.max"}, &buf)
	if !handled || code != outcome.ExitDone || !strings.Contains(buf.String(), "concurrency.max = 4") {
		t.Errorf("config get = %q code=%d", buf.String(), code)
	}
	buf.Reset()
	_, code = dispatchSubcommand([]string{"config", "get"}, &buf)
	if code != outcome.ExitUsage {
		t.Errorf("config get with no key should be a usage error, got %d", code)
	}
	buf.Reset()
	_, code = dispatchSubcommand([]string{"config", "set", "theme", "dark"}, &buf)
	if code != outcome.ExitDone {
		t.Errorf("config set valid value code=%d", code)
	}
}

func TestDispatchUnknownGroupFallsThrough(t *testing.T) {
	var buf bytes.Buffer
	handled, _ := dispatchSubcommand([]string{"frobnicate"}, &buf)
	if handled {
		t.Error("an unknown group should fall through to the TUI, not be handled")
	}
}

func TestDispatchFlagOnlyFallsThroughToTUI(t *testing.T) {
	var buf bytes.Buffer
	handled, code := dispatchSubcommand([]string{"--model=gemini-4-hydrogen"}, &buf)
	if handled || code != 0 {
		t.Fatalf("flag-only args must fall through to TUI: handled=%v code=%d out=%q", handled, code, buf.String())
	}
}

func TestDispatchDoctorRuns(t *testing.T) {
	var buf bytes.Buffer
	handled, _ := dispatchSubcommand([]string{"doctor"}, &buf)
	out := buf.String()
	// LOG-3: one line per check — sandbox, account, agy, backend, api key, MCP,
	// terminal — and a summary line.
	for _, want := range []string{"gty doctor", "sandbox", "account", "agy binary", "backend", "api-key", "mcp", "terminal", " ok"} {
		if !handled || !strings.Contains(out, want) {
			t.Errorf("doctor output is missing %q:\n%s", want, out)
		}
	}
}
