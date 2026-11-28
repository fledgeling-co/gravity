package main

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/fledgeling-co/gravity/internal/cli"
	"github.com/fledgeling-co/gravity/internal/gemapi"
	"github.com/fledgeling-co/gravity/internal/outcome"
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
	for _, g := range []string{"research", "analyze", "image", "files", "agent", "tts", "music", "video", "transcribe"} {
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

// cmdResearch prints the interaction id immediately before polling, respects
// --timeout, and prints resume/status instructions carrying the id on timeout.
func TestResearchCommandPrintsIDAndResumeHintOnTimeout(t *testing.T) {
	t.Setenv("GEMINI_API_KEY", "test-key")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"id":"int-cli-42","status":"running"}`))
	}))
	defer srv.Close()

	oldBase := gemapi.InteractionsBase
	gemapi.InteractionsBase = srv.URL
	defer func() { gemapi.InteractionsBase = oldBase }()

	var out, errOut bytes.Buffer
	code := runResearchCmd(context.Background(), []string{"long", "query"}, map[string]string{"timeout": "25ms"}, true, &out, &errOut, 15*time.Millisecond)
	if code != outcome.ExitError {
		t.Fatalf("code = %d, want ExitError on timeout", code)
	}
	if !strings.Contains(out.String(), "interaction id: int-cli-42") {
		t.Errorf("stdout missing immediate interaction id: %q", out.String())
	}
	if !strings.Contains(errOut.String(), "gty research --status=int-cli-42") || !strings.Contains(errOut.String(), "gemini-api agent status int-cli-42") {
		t.Errorf("stderr missing resume/status instructions: %q", errOut.String())
	}

	// Bad --timeout is a usage error.
	var badOut, badErr bytes.Buffer
	if code := runResearchCmd(context.Background(), []string{"q"}, map[string]string{"timeout": "not-a-dur"}, false, &badOut, &badErr, time.Millisecond); code != outcome.ExitUsage {
		t.Fatalf("invalid --timeout code = %d, want ExitUsage", code)
	}
}

// --status=<id> fetches and prints a completed interaction report.
func TestResearchCommandStatusFlag(t *testing.T) {
	t.Setenv("GEMINI_API_KEY", "test-key")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/interactions/int-done-7" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"id":"int-done-7","status":"completed","steps":[{"type":"model_output","content":[{"type":"text","text":"Final findings."}]}]}`))
	}))
	defer srv.Close()

	oldBase := gemapi.InteractionsBase
	gemapi.InteractionsBase = srv.URL
	defer func() { gemapi.InteractionsBase = oldBase }()

	var out, errOut bytes.Buffer
	code := runResearchCmd(context.Background(), nil, map[string]string{"status": "int-done-7"}, false, &out, &errOut, time.Millisecond)
	if code != outcome.ExitDone {
		t.Fatalf("code = %d (stderr=%q), want ExitDone", code, errOut.String())
	}
	if !strings.Contains(out.String(), "Final findings.") {
		t.Errorf("stdout = %q, want report body", out.String())
	}
}

// Cancelling the parent context (SIGINT / Ctrl+C) stops polling, prints the
// interaction id and resume/status instructions, and exits ExitInterrupted (130).
func TestResearchCommandInterruptedPrintsIDAndResumeHint(t *testing.T) {
	t.Setenv("GEMINI_API_KEY", "test-key")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"id":"int-sig-99","status":"running"}`))
	}))
	defer srv.Close()

	oldBase := gemapi.InteractionsBase
	gemapi.InteractionsBase = srv.URL
	defer func() { gemapi.InteractionsBase = oldBase }()

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(25 * time.Millisecond)
		cancel()
	}()

	var out, errOut bytes.Buffer
	code := runResearchCmd(ctx, []string{"interrupted", "query"}, map[string]string{"timeout": "5m"}, true, &out, &errOut, 200*time.Millisecond)
	if code != outcome.ExitInterrupted {
		t.Fatalf("interrupted code = %d, want ExitInterrupted (%d); stderr=%q", code, outcome.ExitInterrupted, errOut.String())
	}
	if !strings.Contains(out.String(), "interaction id: int-sig-99") {
		t.Errorf("stdout missing immediate interaction id: %q", out.String())
	}
	if !strings.Contains(errOut.String(), "gty research --status=int-sig-99") ||
		!strings.Contains(errOut.String(), "gty research --resume=int-sig-99") ||
		!strings.Contains(errOut.String(), "gemini-api agent status int-sig-99") {
		t.Errorf("stderr missing resume/status commands on interrupt: %q", errOut.String())
	}
}

// GAPI-5: media subcommands forward non-global flags (--input=..., --out=...,
// bools) alongside positionals to the gemini-api CLI.
func TestMediaArgsForwardsFlags(t *testing.T) {
	inv, err := cli.Parse([]string{"transcribe", "--input=/tmp/clip.wav", "--out=/tmp/clip.txt", "--no-speakers", "--verbosity=debug"})
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	got := strings.Join(mediaArgs(inv), " ")
	for _, want := range []string{"--input=/tmp/clip.wav", "--out=/tmp/clip.txt", "--no-speakers"} {
		if !strings.Contains(got, want) {
			t.Errorf("mediaArgs = %q, missing %q", got, want)
		}
	}
	if strings.Contains(got, "--verbosity") {
		t.Errorf("mediaArgs leaked global flag: %q", got)
	}
}
