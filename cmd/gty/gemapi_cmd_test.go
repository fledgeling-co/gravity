package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/lprhodes/gravity/internal/outcome"
)

// gty research with no key fails with the structured billing error, not an
// opaque failure (GAPI-3, AUTH-16, ERR-5).
func TestResearchCommandNeedsKey(t *testing.T) {
	t.Setenv("GEMINI_API_KEY", "")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	var buf bytes.Buffer
	if code := cmdResearch([]string{"what", "changed"}, nil, false, &buf); code != outcome.ExitError {
		t.Fatalf("code = %d, want error without a key", code)
	}
	var b bytes.Buffer
	if code := cmdResearch(nil, nil, false, &b); code != outcome.ExitUsage {
		t.Fatalf("empty question should be a usage error, got %d", code)
	}
}

// gty tts with no gemini-api CLI fails with a structured error, never an
// install prompt (GAPI-1a, ERR-5).
func TestMediaCommandWithoutCLI(t *testing.T) {
	t.Setenv("GEMINI_API_KEY", "k")
	t.Setenv("GEMINI_API_BIN", "/nonexistent/gemini-api")
	t.Setenv("PATH", "/nonexistent")
	var buf bytes.Buffer
	if code := cmdMedia("tts", []string{"hello"}, &buf); code != outcome.ExitError {
		t.Fatalf("code = %d, want error without the CLI", code)
	}
}

// research and the media tools are reachable, not deferred (the reachability
// gate otherwise lets a built-but-unwired group ship).
func TestGemapiGroupsDispatch(t *testing.T) {
	t.Setenv("GEMINI_API_KEY", "")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	for _, g := range []string{"research", "tts", "music", "video", "transcribe"} {
		var buf bytes.Buffer
		handled, _ := dispatchSubcommand([]string{g}, &buf)
		if !handled {
			t.Errorf("group %q is not dispatched", g)
		}
		if strings.Contains(buf.String(), "not wired") {
			t.Errorf("group %q is still deferred", g)
		}
	}
}
