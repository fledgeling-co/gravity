package main

// Binary end-to-end scenarios. These build the real gty binary and run it as a
// subprocess against an in-process fake Gemini endpoint, reached through the
// GRAVITY_API_HOST seam. Unlike the in-process runtime tests, this exercises
// main() itself: argument parsing, the headless entry, the backend selection, the
// output formats and the CLI exit codes — the shipped program, start to finish,
// with only the network destination swapped for a fake. The child runs with an
// isolated HOME so it reads no real account or configuration.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

var (
	buildOnce sync.Once
	binPath   string
	buildErr  error
)

// gtyBinary builds the gty binary once and returns its path.
func gtyBinary(t *testing.T) string {
	t.Helper()
	buildOnce.Do(func() {
		dir, err := os.MkdirTemp("", "gty-bin-")
		if err != nil {
			buildErr = err
			return
		}
		binPath = filepath.Join(dir, "gty")
		out, err := exec.Command("go", "build", "-o", binPath, ".").CombinedOutput()
		if err != nil {
			buildErr = err
			binPath = string(out)
		}
	})
	if buildErr != nil {
		t.Fatalf("building gty: %v\n%s", buildErr, binPath)
	}
	return binPath
}

// fakeTextModel returns a server that replies with one text event (no tool call,
// so no thought signature is needed). It captures how many times it was hit.
func fakeTextModel(t *testing.T, reply string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(`data: {"candidates":[{"content":{"role":"model","parts":[{"text":"` + reply + `"}]},"finishReason":"STOP"}]}` + "\n\n"))
	}))
	t.Cleanup(srv.Close)
	return srv
}

// runGty runs the binary with an isolated environment pointed at fakeHost.
func runGty(t *testing.T, fakeHost string, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	bin := gtyBinary(t)
	home := t.TempDir()
	work := t.TempDir()
	_ = exec.Command("git", "-C", work, "init", "-q").Run()

	cmd := exec.Command(bin, args...)
	cmd.Dir = work
	cmd.Env = []string{
		"HOME=" + home,
		"XDG_CONFIG_HOME=" + filepath.Join(home, ".config"),
		"PATH=" + os.Getenv("PATH"),
		"GEMINI_API_KEY=test-key",
		"GRAVITY_MODEL_DEFAULT=gemini-test",
	}
	if fakeHost != "" {
		cmd.Env = append(cmd.Env, "GRAVITY_API_HOST="+fakeHost)
	}
	var outB, errB strings.Builder
	cmd.Stdout = &outB
	cmd.Stderr = &errB
	err := cmd.Run()
	code = 0
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		} else {
			t.Fatalf("running gty %v: %v", args, err)
		}
	}
	return outB.String(), errB.String(), code
}

func TestBinary_HeadlessText(t *testing.T) {
	fake := fakeTextModel(t, "HELLO_FROM_FAKE_BINARY")
	stdout, stderr, code := runGty(t, fake.URL, "-p", "say hello", "--output-format=text", "--permission=auto", "--backend=api-key")
	if code != 0 {
		t.Fatalf("exit = %d, want 0\nstdout: %s\nstderr: %s", code, stdout, stderr)
	}
	if !strings.Contains(stdout, "HELLO_FROM_FAKE_BINARY") {
		t.Fatalf("stdout = %q, want the fake model's reply", stdout)
	}
}

func TestBinary_HeadlessJSON(t *testing.T) {
	fake := fakeTextModel(t, "the answer")
	stdout, stderr, code := runGty(t, fake.URL, "-p", "ask", "--output-format=json", "--permission=auto", "--backend=api-key")
	if code != 0 {
		t.Fatalf("exit = %d, want 0\nstderr: %s", code, stderr)
	}
	var got struct {
		Outcome  string `json:"outcome"`
		ExitCode int    `json:"exit_code"`
		Text     string `json:"text"`
	}
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatalf("stdout is not valid JSON: %v\n%s", err, stdout)
	}
	if got.Outcome != "done" || got.Text != "the answer" {
		t.Fatalf("json result = %+v", got)
	}
}

func TestBinary_Version(t *testing.T) {
	stdout, _, code := runGty(t, "", "version")
	if code != 0 || !strings.Contains(stdout, "gty "+version) {
		t.Fatalf("version: exit %d stdout %q", code, stdout)
	}
}

func TestBinary_Help(t *testing.T) {
	stdout, _, code := runGty(t, "", "--help")
	if code != 0 || !strings.Contains(stdout, "NAME") || !strings.Contains(stdout, "SYNOPSIS") || !strings.Contains(stdout, "GLOBAL FLAGS") {
		t.Fatalf("help: exit %d stdout %q", code, stdout)
	}
}

func TestBinary_UnknownPermissionIsUsageError(t *testing.T) {
	_, stderr, code := runGty(t, "", "-p", "hi", "--permission=bogus")
	if code != 2 { // outcome.ExitUsage
		t.Fatalf("exit = %d, want 2 (usage error)", code)
	}
	if !strings.Contains(stderr, "unknown --permission") {
		t.Fatalf("stderr = %q, want it to name the bad flag", stderr)
	}
}
