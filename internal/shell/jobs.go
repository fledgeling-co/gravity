package shell

import (
	"fmt"
	"net"
	"os/exec"
	"regexp"
	"sync"
	"syscall"
	"time"
)

// Background jobs (PRD §11): run_command background mode returns a job id
// (SHELL-2); command_status reads incremental output and exit status, returning
// as soon as the job exits or new output arrives rather than sleeping (SHELL-3);
// a job may declare readiness by a regex on output or a TCP port (SHELL-4).

// ReadySpec declares how a job signals readiness (SHELL-4).
type ReadySpec struct {
	Regex string
	Port  int
}

// Job is a running background command.
type Job struct {
	ID string

	mu        sync.Mutex
	cond      *sync.Cond
	buf       []byte
	readOff   int
	exited    bool
	exitCode  int
	ready     bool
	readyRe   *regexp.Regexp
	readyPort int
	cmd       *exec.Cmd
}

type jobWriter struct{ j *Job }

func (w jobWriter) Write(p []byte) (int, error) {
	j := w.j
	j.mu.Lock()
	j.buf = append(j.buf, p...)
	if !j.ready && j.readyRe != nil && j.readyRe.Match(j.buf) {
		j.ready = true
	}
	j.cond.Broadcast()
	j.mu.Unlock()
	return len(p), nil
}

// JobStatus is a snapshot of a job (SHELL-3).
type JobStatus struct {
	ID       string
	Output   string // incremental output since the last Status call
	Running  bool
	ExitCode int
	Ready    bool
}

// JobManager runs and tracks background jobs.
type JobManager struct {
	mu   sync.Mutex
	jobs map[string]*Job
	seq  int
	envr *Runner
}

// NewJobManager builds a job manager using the given runner's env allowlist.
func NewJobManager(r *Runner) *JobManager {
	if r == nil {
		r = New()
	}
	return &JobManager{jobs: map[string]*Job{}, envr: r}
}

// Start launches a background command and returns its job id (SHELL-2).
func (jm *JobManager) Start(command string, opts Options, ready ReadySpec) (string, error) {
	jm.mu.Lock()
	jm.seq++
	id := fmt.Sprintf("job%d", jm.seq)
	jm.mu.Unlock()

	j := &Job{ID: id, readyPort: ready.Port}
	j.cond = sync.NewCond(&j.mu)
	if ready.Regex != "" {
		re, err := regexp.Compile(ready.Regex)
		if err != nil {
			return "", err
		}
		j.readyRe = re
	}

	argv := []string{"sh", "-c", command}
	if opts.Wrap != nil {
		wrapped, err := opts.Wrap(argv) // sandbox the background command too (SBX-1)
		if err != nil {
			return "", fmt.Errorf("not started: the command could not be sandboxed: %w", err)
		}
		argv = wrapped
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = opts.Dir
	cmd.Env = jm.envr.filterEnv(opts.Env)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Stdout = jobWriter{j}
	cmd.Stderr = jobWriter{j}
	if err := cmd.Start(); err != nil {
		return "", err
	}
	j.cmd = cmd

	jm.mu.Lock()
	jm.jobs[id] = j
	jm.mu.Unlock()

	go func() {
		err := cmd.Wait()
		j.mu.Lock()
		j.exited = true
		if ee, ok := err.(*exec.ExitError); ok {
			j.exitCode = ee.ExitCode()
		} else if err != nil {
			j.exitCode = -1
		}
		j.cond.Broadcast()
		j.mu.Unlock()
	}()

	if j.readyPort > 0 {
		go jm.pollPort(j)
	}
	return id, nil
}

func (jm *JobManager) pollPort(j *Job) {
	for i := 0; i < 600; i++ {
		conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", j.readyPort), 100*time.Millisecond)
		if err == nil {
			conn.Close()
			j.mu.Lock()
			j.ready = true
			j.cond.Broadcast()
			j.mu.Unlock()
			return
		}
		j.mu.Lock()
		done := j.exited
		j.mu.Unlock()
		if done {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// Status returns incremental output and exit status, waiting up to waitSeconds
// for the job to exit or produce new output (SHELL-3). waitSeconds ≤ 0 returns
// immediately with whatever is available.
func (jm *JobManager) Status(id string, waitSeconds float64) (JobStatus, error) {
	jm.mu.Lock()
	j := jm.jobs[id]
	jm.mu.Unlock()
	if j == nil {
		return JobStatus{}, fmt.Errorf("no job %q", id)
	}

	j.mu.Lock()
	defer j.mu.Unlock()
	if waitSeconds > 0 {
		deadline := time.Now().Add(time.Duration(waitSeconds * float64(time.Second)))
		timer := time.AfterFunc(time.Until(deadline), func() {
			j.mu.Lock()
			j.cond.Broadcast()
			j.mu.Unlock()
		})
		defer timer.Stop()
		for j.readOff >= len(j.buf) && !j.exited && time.Now().Before(deadline) {
			j.cond.Wait()
		}
	}
	out := string(j.buf[j.readOff:])
	j.readOff = len(j.buf)
	return JobStatus{ID: id, Output: out, Running: !j.exited, ExitCode: j.exitCode, Ready: j.ready}, nil
}

// List returns a snapshot of every job (SHELL-2: the TUI and /jobs list them).
func (jm *JobManager) List() []JobStatus {
	jm.mu.Lock()
	defer jm.mu.Unlock()
	var out []JobStatus
	for id, j := range jm.jobs {
		j.mu.Lock()
		out = append(out, JobStatus{ID: id, Running: !j.exited, ExitCode: j.exitCode, Ready: j.ready})
		j.mu.Unlock()
	}
	return out
}

// Stop terminates a job's process group.
func (jm *JobManager) Stop(id string) {
	jm.mu.Lock()
	j := jm.jobs[id]
	jm.mu.Unlock()
	if j != nil && j.cmd != nil && j.cmd.Process != nil {
		syscall.Kill(-j.cmd.Process.Pid, syscall.SIGTERM)
	}
}
