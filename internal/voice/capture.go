package voice

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/fledgeling-co/gravity/internal/errs"
	"github.com/fledgeling-co/gravity/internal/redact"
)

const (
	// DefaultStopGrace is how long Stop waits for the recorder to finalize the
	// WAV RIFF header after SIGINT before escalating to SIGTERM and SIGKILL.
	DefaultStopGrace = 2 * time.Second
	// DefaultMaxRecordDuration caps a single push-to-talk recording so an
	// abandoned recording cannot exhaust disk space.
	DefaultMaxRecordDuration = 5 * time.Minute
	minWAVSizeBytes          = 44
)

// CaptureTool identifies the local audio recording CLI detected on PATH.
type CaptureTool string

const (
	ToolRec     CaptureTool = "rec"
	ToolSox     CaptureTool = "sox"
	ToolFFmpeg  CaptureTool = "ffmpeg"
	ToolArecord CaptureTool = "arecord"
)

// RecorderConfig configures push-to-talk WAV capture.
type RecorderConfig struct {
	// LookPath resolves capture tool binaries (defaults to exec.LookPath).
	LookPath func(file string) (string, error)
	// CommandBuilder optionally overrides subprocess construction for tests.
	CommandBuilder func(ctx context.Context, outPath string) (*exec.Cmd, error)
	// BaseTempDir overrides os.TempDir() for 0700 recording directories.
	BaseTempDir string
	// StopGrace overrides DefaultStopGrace.
	StopGrace time.Duration
	// MaxRecordDuration overrides DefaultMaxRecordDuration.
	MaxRecordDuration time.Duration
}

// Recorder manages a single push-to-talk audio recording subprocess with
// process-group isolation (Setpgid: true), SIGINT->SIGTERM->SIGKILL teardown
// (zero orphans), and 0600 temporary WAV cleanup.
type Recorder struct {
	cfg RecorderConfig

	mu     sync.Mutex
	active *activeRecording
}

type activeRecording struct {
	cmd         *exec.Cmd
	pid         int
	tempDir     string
	wavPath     string
	stderr      *limitedBuffer
	waitCh      chan error
	cancelWatch context.CancelFunc
	watchDone   chan struct{}

	termOnce sync.Once
	termErr  error
}

// NewRecorder creates an idle Recorder. Construction performs zero microphone
// access and spawns zero processes.
func NewRecorder(cfg RecorderConfig) *Recorder {
	return &Recorder{cfg: cfg}
}

func (r *Recorder) lookPath() func(string) (string, error) {
	if r.cfg.LookPath != nil {
		return r.cfg.LookPath
	}
	return exec.LookPath
}

func (r *Recorder) stopGrace() time.Duration {
	if r.cfg.StopGrace > 0 {
		return r.cfg.StopGrace
	}
	return DefaultStopGrace
}

func (r *Recorder) maxDuration() time.Duration {
	if r.cfg.MaxRecordDuration > 0 {
		return r.cfg.MaxRecordDuration
	}
	return DefaultMaxRecordDuration
}

// DetectCaptureTool checks PATH for a supported local audio recorder without
// opening any audio device or spawning any process.
func DetectCaptureTool(lookPath func(string) (string, error)) (CaptureTool, string, error) {
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	order := []CaptureTool{ToolRec, ToolSox, ToolFFmpeg, ToolArecord}
	if goruntime.GOOS == "darwin" {
		order = []CaptureTool{ToolRec, ToolSox, ToolFFmpeg}
	}
	for _, tool := range order {
		if bin, err := lookPath(string(tool)); err == nil && bin != "" {
			return tool, bin, nil
		}
	}
	return "", "", errs.New(errs.ReasonVoiceUnavailable,
		"no local audio capture tool found on PATH (install sox, ffmpeg, or arecord)",
		map[string]string{"cause": "missing_capture_tool"})
}

// Available reports whether a capture backend is installed (without accessing
// the microphone).
func (r *Recorder) Available() error {
	if r.cfg.CommandBuilder != nil {
		return nil
	}
	_, _, err := DetectCaptureTool(r.lookPath())
	return err
}

// Recording reports whether push-to-talk audio capture is currently active.
func (r *Recorder) Recording() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.active != nil
}

// Start begins push-to-talk recording to a private 0700/0600 temporary WAV
// file. Cancelling ctx automatically terminates the recorder process group and
// removes the temporary directory.
func (r *Recorder) Start(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return errs.New(errs.ReasonVoiceUnavailable,
			fmt.Sprintf("voice capture cancelled before start: %v", err), nil)
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.active != nil {
		return errs.New(errs.ReasonVoiceUnavailable,
			"voice recording is already in progress",
			map[string]string{"cause": "already_recording"})
	}

	tempDir, err := os.MkdirTemp(r.cfg.BaseTempDir, "gravity-voice-*")
	if err != nil {
		return errs.New(errs.ReasonVoiceUnavailable,
			fmt.Sprintf("cannot create private voice recording directory: %v", err), nil)
	}
	if err := os.Chmod(tempDir, 0o700); err != nil {
		_ = os.RemoveAll(tempDir)
		return errs.New(errs.ReasonVoiceUnavailable,
			fmt.Sprintf("cannot set permissions on voice recording directory: %v", err), nil)
	}
	wavPath := filepath.Join(tempDir, "recording.wav")
	f, err := os.OpenFile(wavPath, os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0o600)
	if err != nil {
		_ = os.RemoveAll(tempDir)
		return errs.New(errs.ReasonVoiceUnavailable,
			fmt.Sprintf("cannot create private voice recording file: %v", err), nil)
	}
	_ = f.Close()

	cmd, err := r.buildCommand(ctx, wavPath)
	if err != nil {
		_ = os.RemoveAll(tempDir)
		return err
	}
	if cmd.Env == nil {
		cmd.Env = strippedSubprocessEnv(os.Environ())
	} else {
		cmd.Env = strippedSubprocessEnv(cmd.Env)
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	} else {
		cmd.SysProcAttr.Setpgid = true
	}

	stderrBuf := &limitedBuffer{max: 4096}
	cmd.Stderr = stderrBuf

	if err := cmd.Start(); err != nil {
		_ = os.RemoveAll(tempDir)
		return errs.New(errs.ReasonVoiceUnavailable,
			fmt.Sprintf("failed to start audio recorder: %s", sanitizeText(redact.Redact(err.Error()))),
			map[string]string{"cause": "spawn_failed"})
	}

	waitCh := make(chan error, 1)
	go func() {
		waitCh <- cmd.Wait()
	}()

	watchCtx, cancelWatch := context.WithTimeout(ctx, r.maxDuration())
	watchDone := make(chan struct{})

	rec := &activeRecording{
		cmd:         cmd,
		pid:         cmd.Process.Pid,
		tempDir:     tempDir,
		wavPath:     wavPath,
		stderr:      stderrBuf,
		waitCh:      waitCh,
		cancelWatch: cancelWatch,
		watchDone:   watchDone,
	}
	r.active = rec

	go func() {
		defer close(watchDone)
		<-watchCtx.Done()
		r.mu.Lock()
		stillActive := r.active == rec
		if stillActive {
			r.active = nil
		}
		r.mu.Unlock()
		if stillActive {
			rec.terminate(r.stopGrace())
			_ = os.RemoveAll(rec.tempDir)
		}
	}()
	return nil
}

func (r *Recorder) buildCommand(ctx context.Context, outPath string) (*exec.Cmd, error) {
	if r.cfg.CommandBuilder != nil {
		return r.cfg.CommandBuilder(ctx, outPath)
	}
	tool, bin, err := DetectCaptureTool(r.lookPath())
	if err != nil {
		return nil, err
	}
	var args []string
	switch tool {
	case ToolRec:
		args = []string{"-q", "-c", "1", "-r", "16000", "-b", "16", "-e", "signed-integer", "-t", "wav", outPath}
	case ToolSox:
		args = []string{"-q", "-d", "-c", "1", "-r", "16000", "-b", "16", "-e", "signed-integer", "-t", "wav", outPath}
	case ToolFFmpeg:
		if goruntime.GOOS == "darwin" {
			args = []string{"-nostdin", "-hide_banner", "-loglevel", "error", "-y",
				"-f", "avfoundation", "-i", ":default",
				"-ac", "1", "-ar", "16000", "-acodec", "pcm_s16le", "-f", "wav", outPath}
		} else {
			inputFmt := "alsa"
			if os.Getenv("PULSE_SERVER") != "" || os.Getenv("XDG_RUNTIME_DIR") != "" {
				inputFmt = "pulse"
			}
			args = []string{"-nostdin", "-hide_banner", "-loglevel", "error", "-y",
				"-f", inputFmt, "-i", "default",
				"-ac", "1", "-ar", "16000", "-acodec", "pcm_s16le", "-f", "wav", outPath}
		}
	case ToolArecord:
		args = []string{"-q", "-f", "S16_LE", "-r", "16000", "-c", "1", "-t", "wav", outPath}
	default:
		return nil, errs.New(errs.ReasonVoiceUnavailable,
			fmt.Sprintf("unsupported capture tool %q", tool), nil)
	}
	return exec.Command(bin, args...), nil
}

// Stop ends the active push-to-talk recording, cleanly finalizing the WAV file
// and returning (wavPath, cleanup, err). Callers MUST invoke cleanup() (e.g.
// via defer) once transcription finishes; if Stop returns an error, all
// temporary files are already removed.
func (r *Recorder) Stop() (wavPath string, cleanup func(), err error) {
	r.mu.Lock()
	rec := r.active
	r.active = nil
	r.mu.Unlock()

	if rec == nil {
		return "", nil, errs.New(errs.ReasonVoiceUnavailable,
			"no active voice recording to stop",
			map[string]string{"cause": "not_recording"})
	}

	rec.cancelWatch()
	<-rec.watchDone

	rec.terminate(r.stopGrace())
	_ = os.Chmod(rec.wavPath, 0o600)

	info, serr := os.Stat(rec.wavPath)
	if serr != nil || info.Size() < minWAVSizeBytes || !hasWAVHeader(rec.wavPath) {
		_ = os.RemoveAll(rec.tempDir)
		detail := strings.TrimSpace(sanitizeText(redact.Redact(rec.stderr.String())))
		if detail != "" {
			return "", nil, errs.New(errs.ReasonVoiceUnavailable,
				fmt.Sprintf("voice recording produced no valid audio (%s)", detail),
				map[string]string{"cause": "empty_recording"})
		}
		return "", nil, errs.New(errs.ReasonVoiceUnavailable,
			"voice recording produced no valid audio",
			map[string]string{"cause": "empty_recording"})
	}

	var cleanOnce sync.Once
	clean := func() {
		cleanOnce.Do(func() {
			_ = os.RemoveAll(rec.tempDir)
		})
	}
	return rec.wavPath, clean, nil
}

// Cancel aborts any active recording, kills its entire process group, and
// deletes its temporary files immediately. Safe to call when idle.
func (r *Recorder) Cancel() {
	r.mu.Lock()
	rec := r.active
	r.active = nil
	r.mu.Unlock()

	if rec == nil {
		return
	}
	rec.cancelWatch()
	<-rec.watchDone
	rec.terminate(r.stopGrace())
	_ = os.RemoveAll(rec.tempDir)
}

func (a *activeRecording) terminate(grace time.Duration) {
	a.termOnce.Do(func() {
		// Guard against signalling a process group that already exited and was
		// reaped by the cmd.Wait() goroutine.
		select {
		case err := <-a.waitCh:
			a.termErr = err
			return
		default:
		}
		if a.pid <= 0 {
			return
		}
		// 1. SIGINT lets rec/sox/ffmpeg/arecord flush WAV headers cleanly.
		_ = syscall.Kill(-a.pid, syscall.SIGINT)
		if a.waitTimeout(grace) {
			return
		}
		// 2. Escalate to SIGTERM for graceful shutdown.
		_ = syscall.Kill(-a.pid, syscall.SIGTERM)
		termGrace := grace / 4
		if termGrace < 50*time.Millisecond {
			termGrace = 50 * time.Millisecond
		}
		if termGrace > 500*time.Millisecond {
			termGrace = 500 * time.Millisecond
		}
		if a.waitTimeout(termGrace) {
			return
		}
		// 3. Hard SIGKILL to the entire process group (zero orphans).
		_ = syscall.Kill(-a.pid, syscall.SIGKILL)
		a.termErr = <-a.waitCh
	})
}

func (a *activeRecording) waitTimeout(d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case err := <-a.waitCh:
		a.termErr = err
		return true
	case <-timer.C:
		return false
	}
}

func hasWAVHeader(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	var hdr [12]byte
	if _, err := f.Read(hdr[:]); err != nil {
		return false
	}
	return bytes.Equal(hdr[0:4], []byte("RIFF")) && bytes.Equal(hdr[8:12], []byte("WAVE"))
}

type limitedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
	max int
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	rem := l.max - l.buf.Len()
	if rem > 0 {
		if len(p) > rem {
			_, _ = l.buf.Write(p[:rem])
		} else {
			_, _ = l.buf.Write(p)
		}
	}
	return len(p), nil
}

func (l *limitedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

func strippedSubprocessEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		k, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		u := strings.ToUpper(k)
		if strings.Contains(u, "API_KEY") ||
			strings.Contains(u, "SECRET") ||
			strings.Contains(u, "TOKEN") ||
			strings.Contains(u, "PASSWORD") {
			continue
		}
		out = append(out, kv)
	}
	return out
}
