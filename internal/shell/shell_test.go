package shell

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRunBasic(t *testing.T) {
	r := New()
	res := r.Run(context.Background(), "echo hello", Options{})
	if res.ExitCode != 0 || !strings.Contains(res.Output, "hello") {
		t.Errorf("echo: %+v", res)
	}
	if res.TimedOut {
		t.Error("echo should not time out")
	}
}

func TestRunExitCode(t *testing.T) {
	res := New().Run(context.Background(), "exit 3", Options{})
	if res.ExitCode != 3 {
		t.Errorf("exit code = %d, want 3", res.ExitCode)
	}
}

func TestRunCwd(t *testing.T) {
	dir := t.TempDir()
	res := New().Run(context.Background(), "pwd", Options{Dir: dir})
	if !strings.Contains(res.Output, filepath.Base(dir)) {
		t.Errorf("pwd output %q does not contain %q", res.Output, filepath.Base(dir))
	}
}

// SHELL-1: the environment is an allowlist; a non-allowed var does not leak in.
func TestEnvAllowlist(t *testing.T) {
	t.Setenv("GTY_TEST_SECRET", "leak-me")
	res := New().Run(context.Background(), "echo [$GTY_TEST_SECRET]", Options{})
	if strings.Contains(res.Output, "leak-me") {
		t.Errorf("secret env leaked into the subprocess: %q", res.Output)
	}
	// PATH is allowed so commands resolve
	res = New().Run(context.Background(), "echo $PATH", Options{})
	if strings.TrimSpace(res.Output) == "" {
		t.Error("PATH was not passed to the subprocess")
	}
	// an explicitly-passed var is available
	res = New().Run(context.Background(), "echo $FOO", Options{Env: []string{"FOO=bar"}})
	if !strings.Contains(res.Output, "bar") {
		t.Errorf("explicit env not passed: %q", res.Output)
	}
}

// SHELL-6/7: a timeout kills the process group well within a couple of seconds.
func TestRunTimeout(t *testing.T) {
	start := time.Now()
	res := New().Run(context.Background(), "sleep 5", Options{Timeout: 200 * time.Millisecond})
	if !res.TimedOut {
		t.Error("sleep 5 with a 200ms timeout should time out")
	}
	if time.Since(start) > 2*time.Second {
		t.Errorf("timeout took %v; the process group was not killed promptly", time.Since(start))
	}
}

func TestShapeOutput(t *testing.T) {
	short := "a\nb\nc"
	if ShapeOutput(short, 10) != short {
		t.Error("short output should be unchanged")
	}
	var b strings.Builder
	for i := 0; i < 500; i++ {
		b.WriteString("line\n")
	}
	out := ShapeOutput(b.String(), 10)
	if !strings.Contains(out, "omitted") {
		t.Errorf("long output not shaped: %q", out[:80])
	}
	if strings.Count(out, "\n") > 20 {
		t.Error("shaped output still too long")
	}
}

// A sandbox wrap that fails refuses the command; it never runs unwrapped
// (SBX-5).
func TestWrapFailureRefusesTheCommand(t *testing.T) {
	dir := t.TempDir()
	wrapErr := func([]string) ([]string, error) { return nil, errors.New("profile rejected") }
	res := New().Run(context.Background(), "touch ran", Options{Dir: dir, Wrap: wrapErr})
	if res.ExitCode == 0 || !strings.Contains(res.Output, "could not be sandboxed") {
		t.Fatalf("result = %+v", res)
	}
	if _, err := os.Stat(filepath.Join(dir, "ran")); err == nil {
		t.Fatal("the command ran unwrapped after the wrap failed")
	}
	if _, err := NewJobManager(New()).Start("touch ran2", Options{Dir: dir, Wrap: wrapErr}, ReadySpec{}); err == nil {
		t.Fatal("a background command started unwrapped after the wrap failed")
	}
}
