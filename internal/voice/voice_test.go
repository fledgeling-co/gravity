package voice

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/fledgeling-co/gravity/internal/errs"
	"github.com/fledgeling-co/gravity/internal/redact"
)

// makeTestWAV constructs a valid minimal 16 kHz mono 16-bit PCM WAV payload.
func makeTestWAV(numSamples int) []byte {
	dataSize := numSamples * 2
	buf := make([]byte, 44+dataSize)
	copy(buf[0:4], "RIFF")
	binary.LittleEndian.PutUint32(buf[4:8], uint32(36+dataSize))
	copy(buf[8:12], "WAVE")
	copy(buf[12:16], "fmt ")
	binary.LittleEndian.PutUint32(buf[16:20], 16)    // PCM fmt chunk size
	binary.LittleEndian.PutUint16(buf[20:22], 1)     // PCM format
	binary.LittleEndian.PutUint16(buf[22:24], 1)     // mono
	binary.LittleEndian.PutUint32(buf[24:28], 16000) // 16kHz
	binary.LittleEndian.PutUint32(buf[28:32], 32000) // byte rate
	binary.LittleEndian.PutUint16(buf[32:34], 2)     // block align
	binary.LittleEndian.PutUint16(buf[34:36], 16)    // bits per sample
	copy(buf[36:40], "data")
	binary.LittleEndian.PutUint32(buf[40:44], uint32(dataSize))
	return buf
}

// TestVoiceRecorderHelperProcess is invoked as a subprocess by recorder tests
// so push-to-talk capture lifecycle, SIGINT header flushing, env-key stripping,
// and -pgid SIGKILL escalation are tested deterministically with zero live mic.
func TestVoiceRecorderHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_VOICE_HELPER") != "1" {
		return
	}
	mode := os.Getenv("VOICE_HELPER_MODE")
	outPath := os.Getenv("VOICE_HELPER_OUT")
	readyFile := os.Getenv("VOICE_HELPER_READY")
	childPIDFile := os.Getenv("VOICE_HELPER_CHILD_PID")

	// Verify API keys were stripped from child environment.
	if os.Getenv("GEMINI_API_KEY") != "" || os.Getenv("GOOGLE_API_KEY") != "" {
		fmt.Fprintln(os.Stderr, "leaked api key into voice recorder subprocess")
		os.Exit(99)
	}

	switch mode {
	case "normal":
		sigCh := make(chan os.Signal, 1)
		signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
		if readyFile != "" {
			_ = os.WriteFile(readyFile, []byte("ready"), 0o600)
		}
		<-sigCh
		if err := os.WriteFile(outPath, makeTestWAV(160), 0o600); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		os.Exit(0)

	case "stubborn":
		// Ignore SIGINT and SIGTERM and spawn a child in the same process group
		// so the parent must escalate to SIGKILL on -pgid.
		signal.Ignore(syscall.SIGINT, syscall.SIGTERM)
		child := exec.Command("sleep", "60")
		if err := child.Start(); err == nil && childPIDFile != "" {
			_ = os.WriteFile(childPIDFile, []byte(strconv.Itoa(child.Process.Pid)), 0o600)
		}
		if readyFile != "" {
			_ = os.WriteFile(readyFile, []byte("ready"), 0o600)
		}
		time.Sleep(60 * time.Second)
		os.Exit(0)

	case "empty":
		// Exits immediately without writing audio bytes, echoing a secret token
		// to stderr to prove Recorder.Stop redacts stderr details and handles
		// already-reaped children cleanly.
		fmt.Fprintln(os.Stderr, "audio device busy AIzaSyStderrSecretLeakCheck1234567890123")
		if readyFile != "" {
			_ = os.WriteFile(readyFile, []byte("done"), 0o600)
		}
		os.Exit(1)

	default:
		os.Exit(3)
	}
}

func helperCommandBuilder(t *testing.T, mode, readyFile, childPIDFile string) func(ctx context.Context, outPath string) (*exec.Cmd, error) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	return func(_ context.Context, outPath string) (*exec.Cmd, error) {
		cmd := exec.Command(exe, "-test.run=^TestVoiceRecorderHelperProcess$")
		cmd.Env = append(os.Environ(),
			"GO_WANT_VOICE_HELPER=1",
			"VOICE_HELPER_MODE="+mode,
			"VOICE_HELPER_OUT="+outPath,
			"VOICE_HELPER_READY="+readyFile,
			"VOICE_HELPER_CHILD_PID="+childPIDFile,
			"GEMINI_API_KEY=AIzaSyShouldBeStrippedBeforeSpawn1234567890",
		)
		return cmd, nil
	}
}

func waitForFile(t *testing.T, path string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", path)
}

func assertVoiceErrReason(t *testing.T, err error, want errs.Reason) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error %s, got nil", want)
	}
	var ge *errs.Error
	if !errors.As(err, &ge) {
		t.Fatalf("expected *errs.Error(%s), got %T: %v", want, err, err)
	}
	if ge.Reason != want {
		t.Fatalf("reason = %q, want %q (msg: %s)", ge.Reason, want, ge.Message)
	}
}

func TestVoiceDisabledByDefaultZeroMicOrNetworkAccess(t *testing.T) {
	t.Parallel()

	var lookPathCalls, cmdCalls, backendCalls atomic.Int32
	rec := NewRecorder(RecorderConfig{
		LookPath: func(file string) (string, error) {
			lookPathCalls.Add(1)
			return "/usr/bin/" + file, nil
		},
		CommandBuilder: func(_ context.Context, _ string) (*exec.Cmd, error) {
			cmdCalls.Add(1)
			return nil, errors.New("must not be called when disabled")
		},
	})
	backend := TranscribeFunc(func(_ context.Context, _ string) (string, error) {
		backendCalls.Add(1)
		return "should never run", nil
	})

	svc := NewService(Config{
		Enabled:  false, // default off
		Recorder: rec,
		Backend:  backend,
	})

	if svc.Enabled() {
		t.Fatal("expected Enabled() == false")
	}
	if svc.Recording() {
		t.Fatal("expected Recording() == false")
	}

	assertVoiceErrReason(t, svc.Available(), errs.ReasonVoiceUnavailable)
	assertVoiceErrReason(t, svc.Start(context.Background()), errs.ReasonVoiceUnavailable)
	_, err := svc.StopAndTranscribe(context.Background())
	assertVoiceErrReason(t, err, errs.ReasonVoiceUnavailable)
	_, err = svc.Transcribe(context.Background(), "/tmp/any.wav")
	assertVoiceErrReason(t, err, errs.ReasonVoiceUnavailable)

	if lookPathCalls.Load() != 0 || cmdCalls.Load() != 0 || backendCalls.Load() != 0 {
		t.Fatalf("disabled voice service performed side effects: lookPath=%d cmd=%d backend=%d",
			lookPathCalls.Load(), cmdCalls.Load(), backendCalls.Load())
	}
}

func TestPushToTalkLifecycleAndGeminiTranscription(t *testing.T) {
	t.Parallel()

	const fakeKey = "AIzaSyTestVoiceSecretKey12345678901234567"
	var (
		gotPath     string
		gotAPIKey   string
		gotQueryKey string
		gotMIME     string
		gotDecoded  []byte
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAPIKey = r.Header.Get("x-goog-api-key")
		gotQueryKey = r.URL.Query().Get("key")

		var req struct {
			Contents []struct {
				Parts []struct {
					Text       string `json:"text"`
					InlineData *struct {
						MIMEType string `json:"mimeType"`
						Data     string `json:"data"`
					} `json:"inlineData"`
				} `json:"parts"`
			} `json:"contents"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if len(req.Contents) > 0 && len(req.Contents[0].Parts) >= 2 && req.Contents[0].Parts[1].InlineData != nil {
			gotMIME = req.Contents[0].Parts[1].InlineData.MIMEType
			gotDecoded, _ = base64.StdEncoding.DecodeString(req.Contents[0].Parts[1].InlineData.Data)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"candidates":[{"content":{"parts":[{"text":"  \u001b]0;pwn\u0007refactor internal voice\nplease  "}]}}]}`))
	}))
	defer srv.Close()

	baseTmp := t.TempDir()
	readyFile := filepath.Join(t.TempDir(), "ready")

	rec := NewRecorder(RecorderConfig{
		CommandBuilder: helperCommandBuilder(t, "normal", readyFile, ""),
		BaseTempDir:    baseTmp,
		StopGrace:      2 * time.Second,
	})
	tr := &GeminiTranscriber{
		APIKey:   fakeKey,
		BaseURL:  srv.URL,
		Model:    "gemini-2.5-flash",
		Home:     filepath.Join(t.TempDir(), "home"),
		Redactor: redact.New(),
	}
	svc := NewService(Config{
		Enabled:  true,
		Recorder: rec,
		Backend:  tr,
	})

	if err := svc.Available(); err != nil {
		t.Fatalf("Available(): %v", err)
	}
	if err := svc.Start(context.Background()); err != nil {
		t.Fatalf("Start(): %v", err)
	}
	if !svc.Recording() {
		t.Fatal("expected Recording() == true after Start")
	}
	// Starting a second time while active fails cleanly.
	assertVoiceErrReason(t, svc.Start(context.Background()), errs.ReasonVoiceUnavailable)

	waitForFile(t, readyFile, 5*time.Second)

	// Verify private 0700 temp dir and 0600 temp WAV permissions while active.
	entries, err := os.ReadDir(baseTmp)
	if err != nil || len(entries) != 1 {
		t.Fatalf("expected 1 temp recording dir in %s, got %d (err=%v)", baseTmp, len(entries), err)
	}
	recDir := filepath.Join(baseTmp, entries[0].Name())
	if fi, serr := os.Stat(recDir); serr != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("recording dir perms = %o, want 0700 (err=%v)", fi.Mode().Perm(), serr)
	}
	wavFile := filepath.Join(recDir, "recording.wav")
	if fi, serr := os.Stat(wavFile); serr != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("recording wav perms = %o, want 0600 (err=%v)", fi.Mode().Perm(), serr)
	}

	transcript, err := svc.StopAndTranscribe(context.Background())
	if err != nil {
		t.Fatalf("StopAndTranscribe(): %v", err)
	}
	if svc.Recording() {
		t.Fatal("expected Recording() == false after StopAndTranscribe")
	}
	if transcript != "refactor internal voice please" {
		t.Fatalf("transcript = %q, want sanitized %q", transcript, "refactor internal voice please")
	}
	if gotPath != "/models/gemini-2.5-flash:generateContent" {
		t.Fatalf("request path = %q", gotPath)
	}
	if gotAPIKey != fakeKey || gotQueryKey != "" {
		t.Fatalf("API key must be in x-goog-api-key header only (header=%q query=%q)", gotAPIKey, gotQueryKey)
	}
	if gotMIME != "audio/wav" || len(gotDecoded) < 44 {
		t.Fatalf("unexpected uploaded audio: mime=%q bytes=%d", gotMIME, len(gotDecoded))
	}

	// Temporary recording directory MUST be deleted automatically after StopAndTranscribe.
	if _, err := os.Stat(recDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("temp recording dir %s was not cleaned up (err=%v)", recDir, err)
	}
}

func TestRecorderProcessGroupSIGKILLNoOrphansAndTempCleanup(t *testing.T) {
	t.Parallel()

	baseTmp := t.TempDir()
	auxDir := t.TempDir()
	readyFile := filepath.Join(auxDir, "ready")
	childPIDFile := filepath.Join(auxDir, "child.pid")

	rec := NewRecorder(RecorderConfig{
		CommandBuilder: helperCommandBuilder(t, "stubborn", readyFile, childPIDFile),
		BaseTempDir:    baseTmp,
		StopGrace:      120 * time.Millisecond,
	})

	if err := rec.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitForFile(t, readyFile, 5*time.Second)

	childPIDBytes, err := os.ReadFile(childPIDFile)
	if err != nil {
		t.Fatalf("ReadFile(childPIDFile): %v", err)
	}
	childPID, err := strconv.Atoi(strings.TrimSpace(string(childPIDBytes)))
	if err != nil || childPID <= 0 {
		t.Fatalf("invalid child pid: %q (%v)", string(childPIDBytes), err)
	}

	// Cancel must escalate past ignored SIGINT/SIGTERM to SIGKILL on -pgid.
	rec.Cancel()

	// Verify temp dir removed.
	entries, err := os.ReadDir(baseTmp)
	if err != nil || len(entries) != 0 {
		t.Fatalf("expected temp dir cleaned on Cancel, found %d entries", len(entries))
	}

	// Verify grandchild process in the same process group is dead (zero orphans).
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if err := syscall.Kill(childPID, 0); errors.Is(err, syscall.ESRCH) {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("orphan child process %d survived process-group SIGKILL", childPID)
}

func TestRecorderContextCancelAndEmptyRecordingCleanup(t *testing.T) {
	t.Parallel()

	t.Run("context cancel kills recorder and cleans temp dir", func(t *testing.T) {
		baseTmp := t.TempDir()
		readyFile := filepath.Join(t.TempDir(), "ready")
		rec := NewRecorder(RecorderConfig{
			CommandBuilder: helperCommandBuilder(t, "normal", readyFile, ""),
			BaseTempDir:    baseTmp,
			StopGrace:      500 * time.Millisecond,
		})
		ctx, cancel := context.WithCancel(context.Background())
		if err := rec.Start(ctx); err != nil {
			t.Fatalf("Start: %v", err)
		}
		waitForFile(t, readyFile, 5*time.Second)
		cancel()

		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			entries, _ := os.ReadDir(baseTmp)
			if !rec.Recording() && len(entries) == 0 {
				return
			}
			time.Sleep(25 * time.Millisecond)
		}
		t.Fatal("recorder did not clean up after context cancellation")
	})

	t.Run("empty recording fails closed, redacts stderr, and cleans temp dir", func(t *testing.T) {
		baseTmp := t.TempDir()
		doneFile := filepath.Join(t.TempDir(), "empty-done")
		rec := NewRecorder(RecorderConfig{
			CommandBuilder: helperCommandBuilder(t, "empty", doneFile, ""),
			BaseTempDir:    baseTmp,
			StopGrace:      500 * time.Millisecond,
		})
		if err := rec.Start(context.Background()); err != nil {
			t.Fatalf("Start: %v", err)
		}
		waitForFile(t, doneFile, 5*time.Second)
		// Let the helper exit and be reaped by cmd.Wait() to also exercise the
		// already-reaped PID guard in activeRecording.terminate.
		time.Sleep(50 * time.Millisecond)
		_, _, err := rec.Stop()
		assertVoiceErrReason(t, err, errs.ReasonVoiceUnavailable)
		if strings.Contains(err.Error(), "AIzaSyStderrSecretLeakCheck") {
			t.Fatalf("recorder stderr secret leaked in error: %v", err)
		}
		if !strings.Contains(err.Error(), redact.Mask) {
			t.Fatalf("expected redacted mask in recorder error: %v", err)
		}
		entries, _ := os.ReadDir(baseTmp)
		if len(entries) != 0 {
			t.Fatalf("expected temp dir removed on empty recording, got %d", len(entries))
		}
	})
}

func TestGeminiTranscriberRedactionSecurityAndSBX3(t *testing.T) {
	t.Parallel()

	const secretKey = "AIzaSySuperSecretKeyValue123456789012345"
	const leakedToken = "ghp_1234567890abcdefghij1234567890"

	t.Run("redacts API key from HTTP error body and cleans temp file on failure", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = fmt.Fprintf(w, `{"error":{"message":"invalid key %s \u001b]0;bad\u0007"}}`, secretKey)
		}))
		defer srv.Close()

		baseTmp := t.TempDir()
		readyFile := filepath.Join(t.TempDir(), "ready")
		rec := NewRecorder(RecorderConfig{
			CommandBuilder: helperCommandBuilder(t, "normal", readyFile, ""),
			BaseTempDir:    baseTmp,
		})
		svc := NewService(Config{
			Enabled:  true,
			Recorder: rec,
			Backend: &GeminiTranscriber{
				APIKey:  secretKey,
				BaseURL: srv.URL,
				Home:    filepath.Join(t.TempDir(), "home"),
			},
		})
		if err := svc.Start(context.Background()); err != nil {
			t.Fatalf("Start: %v", err)
		}
		waitForFile(t, readyFile, 5*time.Second)

		_, err := svc.StopAndTranscribe(context.Background())
		assertVoiceErrReason(t, err, errs.ReasonVoiceUnavailable)
		if strings.Contains(err.Error(), secretKey) {
			t.Fatalf("API key leaked in transcription error: %v", err)
		}
		if strings.ContainsRune(err.Error(), '\x1b') {
			t.Fatalf("escape sequence leaked in transcription error: %v", err)
		}
		entries, _ := os.ReadDir(baseTmp)
		if len(entries) != 0 {
			t.Fatalf("temp dir not cleaned up after transcription error (%d left)", len(entries))
		}
	})

	t.Run("redacts secrets in returned transcript", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"candidates":[{"content":{"parts":[{"text":"my token is %s"}]}}]}`, leakedToken)
		}))
		defer srv.Close()

		wavPath := filepath.Join(t.TempDir(), "clip.wav")
		if err := os.WriteFile(wavPath, makeTestWAV(64), 0o600); err != nil {
			t.Fatal(err)
		}
		tr := &GeminiTranscriber{
			APIKey:  secretKey,
			BaseURL: srv.URL,
			Home:    filepath.Join(t.TempDir(), "home"),
		}
		got, err := tr.Transcribe(context.Background(), wavPath)
		if err != nil {
			t.Fatalf("Transcribe: %v", err)
		}
		if strings.Contains(got, leakedToken) || !strings.Contains(got, redact.Mask) {
			t.Fatalf("transcript did not redact token: %q", got)
		}
	})

	t.Run("refuses non-HTTPS remote endpoint", func(t *testing.T) {
		tr := &GeminiTranscriber{
			APIKey:  secretKey,
			BaseURL: "http://untrusted.example.com/v1beta",
		}
		assertVoiceErrReason(t, tr.Available(), errs.ReasonVoiceUnavailable)
	})

	t.Run("does not follow redirects that could leak x-goog-api-key", func(t *testing.T) {
		var targetHit atomic.Int32
		target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			targetHit.Add(1)
			w.WriteHeader(http.StatusOK)
		}))
		defer target.Close()

		redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, target.URL, http.StatusFound)
		}))
		defer redirector.Close()

		wavPath := filepath.Join(t.TempDir(), "clip.wav")
		if err := os.WriteFile(wavPath, makeTestWAV(32), 0o600); err != nil {
			t.Fatal(err)
		}
		tr := &GeminiTranscriber{
			APIKey:  secretKey,
			BaseURL: redirector.URL,
			Home:    filepath.Join(t.TempDir(), "home"),
		}
		_, err := tr.Transcribe(context.Background(), wavPath)
		assertVoiceErrReason(t, err, errs.ReasonVoiceUnavailable)
		if targetHit.Load() != 0 {
			t.Fatalf("redirect target was hit %d times — API key could leak", targetHit.Load())
		}
	})

	t.Run("SBX-3 credential read-deny + symlinks + broken symlinks + size/format", func(t *testing.T) {
		root := t.TempDir()
		realHome := filepath.Join(root, "real-home")
		sshDir := filepath.Join(realHome, ".ssh")
		if err := os.MkdirAll(sshDir, 0o700); err != nil {
			t.Fatal(err)
		}
		linkHome := filepath.Join(root, "link-home")
		if err := os.Symlink(realHome, linkHome); err != nil {
			t.Fatal(err)
		}
		sshWav := filepath.Join(sshDir, "id_rsa.wav")
		if err := os.WriteFile(sshWav, makeTestWAV(32), 0o600); err != nil {
			t.Fatal(err)
		}
		symWav := filepath.Join(root, "sym.wav")
		if err := os.Symlink(sshWav, symWav); err != nil {
			t.Fatal(err)
		}
		brokenSym := filepath.Join(root, "broken.wav")
		if err := os.Symlink(filepath.Join(sshDir, "missing.wav"), brokenSym); err != nil {
			t.Fatal(err)
		}

		for _, p := range []string{sshWav, symWav, brokenSym} {
			_, _, err := ReadValidatedAudioFile(p, DefaultMaxAudioBytes, linkHome)
			assertVoiceErrReason(t, err, errs.ReasonPathOutsideWorkspace)
		}

		// Unsupported magic bytes.
		spoofWav := filepath.Join(root, "spoof.wav")
		if err := os.WriteFile(spoofWav, []byte("not audio data at all"), 0o600); err != nil {
			t.Fatal(err)
		}
		_, _, err := ReadValidatedAudioFile(spoofWav, DefaultMaxAudioBytes, linkHome)
		assertVoiceErrReason(t, err, errs.ReasonMediaUnsupported)

		// Oversize audio.
		bigWav := filepath.Join(root, "big.wav")
		if err := os.WriteFile(bigWav, makeTestWAV(200), 0o600); err != nil {
			t.Fatal(err)
		}
		_, _, err = ReadValidatedAudioFile(bigWav, 64, linkHome)
		assertVoiceErrReason(t, err, errs.ReasonMediaTooLarge)
	})
}

func TestVoiceServiceConcurrentRaceSafety(t *testing.T) {
	t.Parallel()

	rec := NewRecorder(RecorderConfig{
		LookPath: func(string) (string, error) { return "", exec.ErrNotFound },
	})
	svc := NewService(Config{
		Enabled:  true,
		Recorder: rec,
		Backend: TranscribeFunc(func(_ context.Context, _ string) (string, error) {
			return "ok", nil
		}),
	})

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				_ = svc.Enabled()
				_ = svc.Recording()
				_ = svc.Available()
				svc.Cancel()
			}
		}()
	}
	wg.Wait()
}

func TestServiceRedactsCustomBackendTranscripts(t *testing.T) {
	t.Parallel()

	const tok = "ghp_1234567890abcdefghij1234567890"
	readyFile := filepath.Join(t.TempDir(), "ready")
	rec := NewRecorder(RecorderConfig{
		CommandBuilder: helperCommandBuilder(t, "normal", readyFile, ""),
		BaseTempDir:    t.TempDir(),
	})
	svc := NewService(Config{
		Enabled:  true,
		Recorder: rec,
		Backend: TranscribeFunc(func(_ context.Context, _ string) (string, error) {
			return "\x1b]0;pwn\x07deploy with " + tok, nil
		}),
	})

	// Transcribe path
	got, err := svc.Transcribe(context.Background(), "/tmp/unused.wav")
	if err != nil {
		t.Fatalf("Transcribe: %v", err)
	}
	if strings.Contains(got, tok) || strings.ContainsRune(got, '\x1b') || !strings.Contains(got, redact.Mask) {
		t.Fatalf("Transcribe did not redact/sanitize custom backend output: %q", got)
	}

	// StopAndTranscribe path
	if err := svc.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitForFile(t, readyFile, 5*time.Second)
	got, err = svc.StopAndTranscribe(context.Background())
	if err != nil {
		t.Fatalf("StopAndTranscribe: %v", err)
	}
	if strings.Contains(got, tok) || strings.ContainsRune(got, '\x1b') || !strings.Contains(got, redact.Mask) {
		t.Fatalf("StopAndTranscribe did not redact/sanitize custom backend output: %q", got)
	}
}

func TestDetectAudioMIMEStrictMPEGAndFormats(t *testing.T) {
	t.Parallel()

	valid := []struct {
		name string
		data []byte
		want string
	}{
		{"WAV", makeTestWAV(4), "audio/wav"},
		{"FLAC", []byte("fLaC\x00\x00\x00\x22"), "audio/flac"},
		{"OGG", []byte("OggS\x00\x02\x00\x00"), "audio/ogg"},
		{"ID3 MP3", []byte("ID3\x03\x00\x00\x00"), "audio/mpeg"},
		{"raw MPEG1 Layer III frame", []byte{0xff, 0xfb, 0x90, 0x00}, "audio/mpeg"},
		{"raw MPEG2 Layer III frame", []byte{0xff, 0xf3, 0x84, 0x00}, "audio/mpeg"},
		{"MP4 ftyp", []byte{0x00, 0x00, 0x00, 0x18, 'f', 't', 'y', 'p', 'M', '4', 'A', ' '}, "audio/mp4"},
		{"WebM EBML", []byte{0x1a, 0x45, 0xdf, 0xa3, 0x9f, 0x42}, "audio/webm"},
	}
	for _, tc := range valid {
		t.Run("accept_"+tc.name, func(t *testing.T) {
			got, err := DetectAudioMIME(tc.data)
			if err != nil || got != tc.want {
				t.Fatalf("DetectAudioMIME(%s) = (%q, %v), want (%q, nil)", tc.name, got, err, tc.want)
			}
		})
	}

	invalid := []struct {
		name string
		data []byte
	}{
		{"all 0xFF garbage", []byte{0xff, 0xff, 0xff, 0xff}},
		{"reserved layer 0xFF 0xE0", []byte{0xff, 0xe0, 0x90, 0x00}},
		{"reserved version 0xFF 0xE8", []byte{0xff, 0xe8, 0x90, 0x00}},
		{"reserved version+layer 0xFF 0xEA", []byte{0xff, 0xea, 0x90, 0x00}},
		{"UTF-16LE BOM text", []byte{0xff, 0xfe, 'h', 0x00, 'i', 0x00}},
		{"invalid bitrate 0xF0", []byte{0xff, 0xfb, 0xf0, 0x00}},
		{"reserved sample rate 0x0C", []byte{0xff, 0xfb, 0x9c, 0x00}},
		{"truncated 2-byte sync", []byte{0xff, 0xfb}},
	}
	for _, tc := range invalid {
		t.Run("reject_"+tc.name, func(t *testing.T) {
			got, err := DetectAudioMIME(tc.data)
			if err == nil {
				t.Fatalf("DetectAudioMIME(%s) accepted as %q; expected MEDIA_UNSUPPORTED", tc.name, got)
			}
			assertVoiceErrReason(t, err, errs.ReasonMediaUnsupported)
		})
	}
}

// b5-017: ReadValidatedAudioFile rejects FIFOs without hanging os.Open, and
// sanitizeText strips Unicode bidi override / invisible format runes.
func TestReadValidatedAudioFileRejectsFIFOAndSanitizeStripsBidi(t *testing.T) {
	fifo := filepath.Join(t.TempDir(), "audio.wav")
	if err := syscall.Mkfifo(fifo, 0o600); err == nil {
		done := make(chan error, 1)
		go func() {
			_, _, err := ReadValidatedAudioFile(fifo, DefaultMaxAudioBytes, t.TempDir())
			done <- err
		}()
		select {
		case err := <-done:
			assertVoiceErrReason(t, err, errs.ReasonMediaUnsupported)
		case <-time.After(2 * time.Second):
			t.Fatal("ReadValidatedAudioFile hung on FIFO")
		}
	}

	raw := "run \u202esafe\u202c \u2066iso\u2069 \u200fcmd\u200e\ufeff"
	got := sanitizeText(raw)
	for _, bad := range []rune{'\u202e', '\u202c', '\u2066', '\u2069', '\u200f', '\u200e', '\ufeff'} {
		if strings.ContainsRune(got, bad) {
			t.Fatalf("sanitizeText leaked bidi/format rune %U in %q", bad, got)
		}
	}
	if got != "run safe iso cmd" {
		t.Fatalf("sanitizeText = %q, want %q", got, "run safe iso cmd")
	}
}
