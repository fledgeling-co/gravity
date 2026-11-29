// Package shell runs commands as isolated subprocesses (PRD §11). Each command
// gets its own process group with an explicit working directory, an environment
// allowlist and a timeout (SHELL-1); its output is captured and shaped to a head
// and tail (SHELL-5); an interrupt or timeout terminates the whole process group
// within a short grace so nothing is orphaned (SHELL-6, SHELL-7). There is no
// persistent PTH holding state between calls.
package shell

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

// DefaultTimeout is the foreground command timeout (SHELL-1).
const DefaultTimeout = 120 * time.Second

// killGrace is how long a cancelled command has to exit after SIGTERM before it
// is force-killed (SHELL-6: stop within ~1s).
const killGrace = time.Second

// DefaultEnvAllow is the environment passed through unless the caller widens it
// (SHELL-1): nothing sensitive leaks in by default.
var DefaultEnvAllow = []string{
	"PATH", "HOME", "LANG", "LC_ALL", "LC_CTYPE", "TMPDIR", "TERM", "USER", "SHELL", "TZ", "PWD",
}

// Options configures a run.
type Options struct {
	Dir     string        // working directory
	Env     []string      // extra KEY=VALUE pairs, added after the allowlist
	Timeout time.Duration // 0 → DefaultTimeout
	// Wrap, when set, rewrites the argv before it runs — the sandbox wrapper
	// (SBX-1). An error refuses the command: it is never run unwrapped.
	Wrap func(argv []string) ([]string, error)
}

// Result is the outcome of a foreground run.
type Result struct {
	ExitCode int
	Output   string
	TimedOut bool
	Duration time.Duration
}

// Runner runs commands.
type Runner struct {
	EnvAllow []string
}

// New builds a runner with the default environment allowlist.
func New() *Runner { return &Runner{EnvAllow: DefaultEnvAllow} }

func (r *Runner) filterEnv(extra []string) []string {
	allow := map[string]bool{}
	for _, k := range r.EnvAllow {
		allow[k] = true
	}
	var out []string
	for _, kv := range os.Environ() {
		if i := strings.IndexByte(kv, '='); i > 0 && allow[kv[:i]] {
			out = append(out, kv)
		}
	}
	return append(out, extra...)
}

// Run executes command via `sh -c` as its own process group and returns when it
// exits, times out, or ctx is cancelled (SHELL-1/5/6/7).
func (r *Runner) Run(ctx context.Context, command string, opts Options) Result {
	if opts.Timeout <= 0 {
		opts.Timeout = DefaultTimeout
	}
	cctx, cancel := context.WithTimeout(ctx, opts.Timeout)
	defer cancel()

	argv := []string{"sh", "-c", command}
	if opts.Wrap != nil {
		wrapped, err := opts.Wrap(argv)
		if err != nil {
			// The sandbox could not be applied: refuse rather than run unconfined (SBX-5).
			return Result{ExitCode: -1, Output: "not run: the command could not be sandboxed: " + err.Error()}
		}
		argv = wrapped
	}
	cmd := exec.CommandContext(cctx, argv[0], argv[1:]...)
	cmd.Dir = opts.Dir
	cmd.Env = r.filterEnv(opts.Env)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	// Cancel terminates the whole process group, not just the shell (SHELL-7).
	cmd.Cancel = func() error {
		if cmd.Process != nil {
			return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
		}
		return nil
	}
	cmd.WaitDelay = killGrace // SIGKILL if it has not exited within the grace (SHELL-6)

	// Bounded capture (SHELL-5): a runaway producer keeps only its first and
	// most recent MaxCaptureBytes/2 bytes in memory.
	buf := newCaptureBuffer(MaxCaptureBytes)
	cmd.Stdout = buf
	cmd.Stderr = buf

	start := time.Now()
	err := cmd.Run()
	res := Result{Output: buf.String(), Duration: time.Since(start)}
	if cctx.Err() == context.DeadlineExceeded {
		res.TimedOut = true
	}
	switch {
	case err == nil:
		res.ExitCode = 0
	default:
		if ee, ok := err.(*exec.ExitError); ok {
			res.ExitCode = ee.ExitCode()
		} else {
			res.ExitCode = -1
		}
	}
	return res
}

// DefaultMaxOutputLines is the cap before output is shaped to head+tail (SHELL-5).
const DefaultMaxOutputLines = 200

// ShapeOutput returns s unchanged when it fits, else its head and tail with a
// count of the omitted middle (SHELL-5, TOOL-4).
func ShapeOutput(s string, maxLines int) string {
	if maxLines <= 0 {
		maxLines = DefaultMaxOutputLines
	}
	lines := strings.Split(s, "\n")
	if len(lines) <= maxLines {
		return s
	}
	half := maxLines / 2
	head := strings.Join(lines[:half], "\n")
	tail := strings.Join(lines[len(lines)-half:], "\n")
	omitted := len(lines) - 2*half
	return fmt.Sprintf("%s\n… %d lines omitted …\n%s", head, omitted, tail)
}
