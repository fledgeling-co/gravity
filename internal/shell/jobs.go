package shell

import (
	"context"
	"errors"
	"fmt"
	"math"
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

// MaxStatusWait caps how long a single Status call may block, whatever
// wait_seconds the model asks for (SHELL-3): a huge value can never pin a turn
// past its wall-clock budget.
const MaxStatusWait = 300 * time.Second

// stopGrace is how long a stopped job has to exit after SIGTERM before its
// process group is SIGKILLed, and again after SIGKILL before Stop reports it.
const stopGrace = 2 * time.Second

// readyWindowBytes bounds the trailing output the readiness regex is matched
// against (SHELL-4), so each write costs O(window) rather than O(all output).
// A readiness pattern must therefore match within the most recent 64 KiB.
const readyWindowBytes = 64 << 10

// ReadySpec declares how a job signals readiness (SHELL-4).
type ReadySpec struct {
	Regex string
	Port  int
}

// Job is a running background command.
type Job struct {
	ID string

	mu   sync.Mutex
	cond *sync.Cond
	// out holds output not yet returned by Status, bounded to MaxCaptureBytes;
	// Status drains it so consumed output is never retained.
	out       *captureBuffer
	readyWin  []byte // trailing output window for readyRe; nil once ready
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
	_, _ = j.out.Write(p)
	if !j.ready && j.readyRe != nil {
		j.readyWin = append(j.readyWin, p...)
		if j.readyRe.Match(j.readyWin) {
			j.ready = true
			j.readyWin = nil
		} else if n := len(j.readyWin); n > readyWindowBytes {
			j.readyWin = append(j.readyWin[:0], j.readyWin[n-readyWindowBytes:]...)
		}
	}
	j.cond.Broadcast()
	j.mu.Unlock()
	return len(p), nil
}

// waitExitLocked blocks (with j.mu held) until the job has exited or d
// elapses, and reports whether it exited.
func (j *Job) waitExitLocked(d time.Duration) bool {
	if j.exited {
		return true
	}
	deadline := time.Now().Add(d)
	timer := time.AfterFunc(d, func() {
		j.mu.Lock()
		j.cond.Broadcast()
		j.mu.Unlock()
	})
	defer timer.Stop()
	for !j.exited && time.Now().Before(deadline) {
		j.cond.Wait()
	}
	return j.exited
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
	mu     sync.Mutex
	jobs   map[string]*Job
	seq    int
	closed bool
	envr   *Runner
}

// NewJobManager builds a job manager using the given runner's env allowlist.
func NewJobManager(r *Runner) *JobManager {
	if r == nil {
		r = New()
	}
	return &JobManager{jobs: map[string]*Job{}, envr: r}
}

// errJobManagerClosed is returned by Start once Close has run.
var errJobManagerClosed = errors.New("not started: background jobs are shut down for this session")

// Start launches a background command and returns its job id (SHELL-2).
func (jm *JobManager) Start(command string, opts Options, ready ReadySpec) (string, error) {
	jm.mu.Lock()
	if jm.closed {
		jm.mu.Unlock()
		return "", errJobManagerClosed
	}
	jm.seq++
	id := fmt.Sprintf("job%d", jm.seq)
	jm.mu.Unlock()

	j := &Job{ID: id, readyPort: ready.Port, out: newCaptureBuffer(MaxCaptureBytes)}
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

	jm.mu.Lock()
	if jm.closed {
		// Close ran while this job was starting: it must not outlive the session.
		jm.mu.Unlock()
		if err := stopJob(j); err != nil {
			return "", fmt.Errorf("%w (and stopping the just-started process failed: %v)", errJobManagerClosed, err)
		}
		return "", errJobManagerClosed
	}
	jm.jobs[id] = j
	jm.mu.Unlock()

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

// statusWait converts a model-supplied wait_seconds into a bounded duration:
// non-positive and NaN mean no wait; anything above MaxStatusWait (including
// +Inf) is capped to it.
func statusWait(waitSeconds float64) time.Duration {
	if math.IsNaN(waitSeconds) || waitSeconds <= 0 {
		return 0
	}
	if waitSeconds >= MaxStatusWait.Seconds() {
		return MaxStatusWait
	}
	return time.Duration(waitSeconds * float64(time.Second))
}

// Status returns incremental output and exit status, waiting up to waitSeconds
// (capped at MaxStatusWait) for the job to exit or produce new output
// (SHELL-3). waitSeconds ≤ 0 returns immediately with whatever is available.
// If ctx is cancelled first, Status returns ctx's error and leaves the unread
// output in place for the next call. Returned output is released from memory.
func (jm *JobManager) Status(ctx context.Context, id string, waitSeconds float64) (JobStatus, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	jm.mu.Lock()
	j := jm.jobs[id]
	jm.mu.Unlock()
	if j == nil {
		return JobStatus{}, fmt.Errorf("no job %q", id)
	}

	j.mu.Lock()
	defer j.mu.Unlock()
	wasReady := j.ready
	if wait := statusWait(waitSeconds); wait > 0 && ctx.Err() == nil {
		wake := func() {
			j.mu.Lock()
			j.cond.Broadcast()
			j.mu.Unlock()
		}
		deadline := time.Now().Add(wait)
		timer := time.AfterFunc(wait, wake)
		defer timer.Stop()
		// sync.Cond cannot select on ctx.Done(), so cancellation broadcasts.
		stopWake := context.AfterFunc(ctx, wake)
		defer stopWake()
		for j.out.Len() == 0 && !j.exited && !(j.ready && !wasReady) && ctx.Err() == nil && time.Now().Before(deadline) {
			j.cond.Wait()
		}
	}
	if err := ctx.Err(); err != nil {
		return JobStatus{}, err
	}
	out := j.out.String()
	j.out.Reset()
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

// Stop terminates a job's process group: SIGTERM, then SIGKILL if it is still
// running after a short grace (SHELL-6). It returns once the job has exited,
// or an error if it could not be confirmed dead. Stopping a job that already
// exited is a no-op.
func (jm *JobManager) Stop(id string) error {
	jm.mu.Lock()
	j := jm.jobs[id]
	jm.mu.Unlock()
	if j == nil {
		return fmt.Errorf("no job %q", id)
	}
	return stopJob(j)
}

// Close stops every running job (SIGTERM, then SIGKILL after the grace) and
// refuses further Starts, so no background process outlives the session. Jobs
// are stopped concurrently, so Close takes at most about two grace periods.
func (jm *JobManager) Close() error {
	jm.mu.Lock()
	jm.closed = true
	jobs := make([]*Job, 0, len(jm.jobs))
	for _, j := range jm.jobs {
		jobs = append(jobs, j)
	}
	jm.mu.Unlock()

	errsByJob := make([]error, len(jobs))
	var wg sync.WaitGroup
	for i, j := range jobs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errsByJob[i] = stopJob(j)
		}()
	}
	wg.Wait()
	return errors.Join(errsByJob...)
}

func stopJob(j *Job) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.exited || j.cmd == nil || j.cmd.Process == nil {
		return nil
	}
	pgid := j.cmd.Process.Pid
	var err error
	if kerr := syscall.Kill(-pgid, syscall.SIGTERM); kerr != nil && !errors.Is(kerr, syscall.ESRCH) {
		err = fmt.Errorf("SIGTERM job %s: %w", j.ID, kerr)
	}
	if j.waitExitLocked(stopGrace) {
		return nil
	}
	if kerr := syscall.Kill(-pgid, syscall.SIGKILL); kerr != nil && !errors.Is(kerr, syscall.ESRCH) {
		return errors.Join(err, fmt.Errorf("SIGKILL job %s: %w", j.ID, kerr))
	}
	if !j.waitExitLocked(stopGrace) {
		return errors.Join(err, fmt.Errorf("job %s did not exit after SIGKILL", j.ID))
	}
	return nil
}
