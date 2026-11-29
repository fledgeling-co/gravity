package main

// Comprehensive compiled-binary end-to-end tests covering all major PRD v2
// workflows. Builds the REAL static `gty` binary once per test run
// (`sync.Once`, `CGO_ENABLED=0`) and executes real subprocesses inside isolated
// temp `HOME`/`XDG_CONFIG_HOME`/`XDG_STATE_HOME` directories backed exclusively
// by local `httptest.Server` fakes and local bare git repos — zero live network
// calls and zero mutation of real user state.

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/fledgeling-co/gravity/internal/daemon"
	"github.com/fledgeling-co/gravity/internal/errs"
	"github.com/fledgeling-co/gravity/internal/mcp"
	"github.com/fledgeling-co/gravity/internal/outcome"
	"github.com/fledgeling-co/gravity/internal/runtime"
	"github.com/fledgeling-co/gravity/internal/sandbox"
)

var (
	v2BuildOnce sync.Once
	v2BinPath   string
	v2BuildErr  error
)

// gtyV2Binary compiles the real CGO_ENABLED=0 `gty` binary once per test run.
func gtyV2Binary(t *testing.T) string {
	t.Helper()
	v2BuildOnce.Do(func() {
		dir, err := os.MkdirTemp("", "gty-v2-bin-")
		if err != nil {
			v2BuildErr = err
			return
		}
		v2BinPath = filepath.Join(dir, "gty")
		cmd := exec.Command("go", "build", "-trimpath", "-o", v2BinPath, ".")
		cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
		out, err := cmd.CombinedOutput()
		if err != nil {
			v2BuildErr = fmt.Errorf("%w\n%s", err, string(out))
		}
	})
	if v2BuildErr != nil {
		t.Fatalf("building CGO_ENABLED=0 gty binary: %v", v2BuildErr)
	}
	return v2BinPath
}

// v2TestEnv holds isolated XDG/HOME/workspace directories for one E2E test.
type v2TestEnv struct {
	bin       string
	home      string
	xdgConfig string
	xdgState  string
	work      string
	apiHost   string
}

func newV2TestEnv(t *testing.T, initGit bool) *v2TestEnv {
	t.Helper()
	home := t.TempDir()
	work := t.TempDir()
	env := &v2TestEnv{
		bin:       gtyV2Binary(t),
		home:      home,
		xdgConfig: filepath.Join(home, ".config"),
		xdgState:  filepath.Join(home, ".state"),
		work:      work,
	}
	if initGit {
		v2RunGit(t, work, "init", "-b", "main")
		v2WriteFile(t, filepath.Join(work, "README.md"), "# gravity-e2e\n")
		v2RunGit(t, work, "add", "README.md")
		v2RunGit(t, work, "commit", "-m", "initial commit")
	}
	return env
}

func (e *v2TestEnv) baseEnv(extra ...string) []string {
	env := []string{
		"HOME=" + e.home,
		"XDG_CONFIG_HOME=" + e.xdgConfig,
		"XDG_STATE_HOME=" + e.xdgState,
		"PATH=" + os.Getenv("PATH"),
		"TMPDIR=" + os.TempDir(),
		"TERM=xterm-256color",
		"NO_COLOR=1",
		"GEMINI_API_KEY=test-fake-key",
		"GRAVITY_MODEL_DEFAULT=gemini-test",
	}
	if e.apiHost != "" {
		env = append(env, "GRAVITY_API_HOST="+e.apiHost)
	}
	return append(env, extra...)
}

func (e *v2TestEnv) run(t *testing.T, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	return e.runWith(t, e.work, "", nil, args...)
}

func (e *v2TestEnv) runWith(t *testing.T, dir, stdin string, extraEnv []string, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, e.bin, args...)
	cmd.Dir = dir
	cmd.Env = e.baseEnv(extraEnv...)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var outB, errB bytes.Buffer
	cmd.Stdout = &outB
	cmd.Stderr = &errB
	err := cmd.Run()
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		} else {
			t.Fatalf("running gty %v: %v\nstdout: %s\nstderr: %s", args, err, outB.String(), errB.String())
		}
	}
	return outB.String(), errB.String(), code
}

func v2WriteFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func v2RunGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Gravity E2E",
		"GIT_AUTHOR_EMAIL=e2e@example.com",
		"GIT_COMMITTER_NAME=Gravity E2E",
		"GIT_COMMITTER_EMAIL=e2e@example.com",
		"GIT_TERMINAL_PROMPT=0",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s failed: %v\n%s", args, dir, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func v2WriteSSEText(w http.ResponseWriter, text string, finish bool) {
	part := map[string]any{"text": text}
	cand := map[string]any{
		"content": map[string]any{
			"role":  "model",
			"parts": []any{part},
		},
	}
	if finish {
		cand["finishReason"] = "STOP"
	}
	raw, _ := json.Marshal(map[string]any{"candidates": []any{cand}})
	_, _ = w.Write([]byte("data: " + string(raw) + "\n\n"))
	if fl, ok := w.(http.Flusher); ok {
		fl.Flush()
	}
}

func v2WriteSSEFunctionCall(w http.ResponseWriter, name string, args map[string]any, sig string) {
	part := map[string]any{
		"functionCall": map[string]any{
			"name": name,
			"args": args,
		},
		"thoughtSignature": sig,
	}
	cand := map[string]any{
		"content": map[string]any{
			"role":  "model",
			"parts": []any{part},
		},
		"finishReason": "STOP",
	}
	raw, _ := json.Marshal(map[string]any{"candidates": []any{cand}})
	_, _ = w.Write([]byte("data: " + string(raw) + "\n\n"))
	if fl, ok := w.(http.Flusher); ok {
		fl.Flush()
	}
}

func v2ProcessDead(pid int) bool {
	if pid <= 0 {
		return true
	}
	err := syscall.Kill(pid, 0)
	return errors.Is(err, syscall.ESRCH)
}

func v2GroupDead(pgid int) bool {
	if pgid <= 0 || pgid == syscall.Getpgrp() {
		return true
	}
	err := syscall.Kill(-pgid, 0)
	return errors.Is(err, syscall.ESRCH)
}

// ---------------------------------------------------------------------------
// 1. Detached `--bg` full lifecycle: start -> logs -> queue -> stop -> 0 procs
// ---------------------------------------------------------------------------

func TestBinaryV2_DetachedBgFullLifecycle(t *testing.T) {
	env := newV2TestEnv(t, true)

	turn1Started := make(chan struct{})
	turn1Release := make(chan struct{})
	turn2Started := make(chan struct{})
	turn2Release := make(chan struct{})
	var turn1StartOnce, turn2StartOnce, turn1RelOnce, turn2RelOnce sync.Once
	releaseAll := func() {
		turn1RelOnce.Do(func() { close(turn1Release) })
		turn2RelOnce.Do(func() { close(turn2Release) })
	}
	t.Cleanup(releaseAll)

	var reqCount atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		n := reqCount.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		switch n {
		case 1:
			if !strings.Contains(string(body), "initial background task") {
				http.Error(w, "unexpected turn 1 prompt", http.StatusBadRequest)
				return
			}
			v2WriteSSEText(w, "BG_TURN1_STREAMED\n", false)
			turn1StartOnce.Do(func() { close(turn1Started) })
			select {
			case <-turn1Release:
				v2WriteSSEText(w, "BG_TURN1_DONE\n", true)
			case <-r.Context().Done():
			}
		default:
			if !strings.Contains(string(body), "follow up") {
				http.Error(w, "unexpected turn 2 prompt", http.StatusBadRequest)
				return
			}
			v2WriteSSEText(w, "BG_TURN2_EXECUTED\n", false)
			turn2StartOnce.Do(func() { close(turn2Started) })
			select {
			case <-turn2Release:
				v2WriteSSEText(w, "BG_TURN2_DONE\n", true)
			case <-r.Context().Done():
			}
		}
	}))
	t.Cleanup(srv.Close)
	env.apiHost = srv.URL

	// Launch detached background supervisor with real compiled binary.
	stdout, stderr, code := env.run(t, "--bg", "-p", "initial background task", "--output-format=json", "--permission=auto", "--backend=api-key")
	if code != outcome.ExitDone {
		t.Fatalf("gty --bg exit=%d want 0\nstdout: %s\nstderr: %s", code, stdout, stderr)
	}
	var meta daemon.Meta
	if err := json.Unmarshal([]byte(stdout), &meta); err != nil {
		t.Fatalf("parse --bg JSON meta: %v\nraw: %s", err, stdout)
	}
	if meta.ID == "" || meta.PID <= 0 {
		t.Fatalf("invalid --bg meta: %+v", meta)
	}
	// Safety cleanup: kill detached process group if test fails early.
	t.Cleanup(func() {
		releaseAll()
		if meta.PGID > 0 && meta.PGID != syscall.Getpgrp() {
			_ = syscall.Kill(-meta.PGID, syscall.SIGKILL)
		}
		if meta.PID > 0 {
			_ = syscall.Kill(meta.PID, syscall.SIGKILL)
		}
	})

	select {
	case <-turn1Started:
	case <-time.After(15 * time.Second):
		t.Fatalf("timed out waiting for detached supervisor to hit fake Gemini server for turn 1")
	}

	// Verify `gty logs <id>` streams Turn 1 output while Turn 1 is live.
	deadline := time.Now().Add(10 * time.Second)
	var logs1 string
	for time.Now().Before(deadline) {
		out, errOut, c := env.run(t, "logs", meta.ID)
		if c == outcome.ExitDone && strings.Contains(out, "BG_TURN1_STREAMED") {
			logs1 = out
			break
		}
		if c != outcome.ExitDone {
			t.Fatalf("gty logs %s exit=%d stderr=%s", meta.ID, c, errOut)
		}
		time.Sleep(40 * time.Millisecond)
	}
	if !strings.Contains(logs1, "BG_TURN1_STREAMED") || !strings.Contains(logs1, "initial background task") {
		t.Fatalf("gty logs missing Turn 1 markers:\n%s", logs1)
	}

	// Enqueue a follow-up prompt into the live detached supervisor via Unix socket.
	qOut, qErr, qCode := env.run(t, "queue", meta.ID, "follow up")
	if qCode != outcome.ExitDone || !strings.Contains(qOut, "queued prompt into "+meta.ID) {
		t.Fatalf("gty queue exit=%d stdout=%q stderr=%q", qCode, qOut, qErr)
	}

	// Release Turn 1 and verify the supervisor advances to queued Turn 2.
	turn1RelOnce.Do(func() { close(turn1Release) })
	select {
	case <-turn2Started:
	case <-time.After(15 * time.Second):
		t.Fatalf("timed out waiting for detached supervisor to execute queued follow-up turn")
	}

	deadline = time.Now().Add(10 * time.Second)
	var logs2 string
	for time.Now().Before(deadline) {
		out, _, c := env.run(t, "logs", meta.ID)
		if c == outcome.ExitDone && strings.Contains(out, "BG_TURN1_DONE") && strings.Contains(out, "BG_TURN2_EXECUTED") {
			logs2 = out
			break
		}
		time.Sleep(40 * time.Millisecond)
	}
	if !strings.Contains(logs2, "BG_TURN2_EXECUTED") {
		t.Fatalf("gty logs missing queued Turn 2 output:\n%s", logs2)
	}

	// Verify `gty agents --json` sees the live detached session.
	agOut, agErr, agCode := env.run(t, "agents", "--json")
	if agCode != outcome.ExitDone || !strings.Contains(agOut, meta.ID) {
		t.Fatalf("gty agents --json exit=%d stdout=%q stderr=%q", agCode, agOut, agErr)
	}

	// Stop the detached session cleanly.
	stopOut, stopErr, stopCode := env.run(t, "stop", meta.ID)
	if stopCode != outcome.ExitDone || !strings.Contains(stopOut, "stopped "+meta.ID) {
		t.Fatalf("gty stop exit=%d stdout=%q stderr=%q", stopCode, stopOut, stopErr)
	}
	releaseAll()

	// Verify ZERO leftover processes (both supervisor PID and its process group).
	procDeadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(procDeadline) {
		if v2ProcessDead(meta.PID) && v2GroupDead(meta.PGID) {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if !v2ProcessDead(meta.PID) {
		t.Fatalf("leftover supervisor process pid=%d still alive after gty stop", meta.PID)
	}
	if !v2GroupDead(meta.PGID) {
		t.Fatalf("leftover process group pgid=%d still alive after gty stop", meta.PGID)
	}

	// Subsequent queue after stop must fail closed with DAEMON_UNAVAILABLE.
	_, afterErr, afterCode := env.run(t, "queue", meta.ID, "too late")
	if afterCode == outcome.ExitDone || !strings.Contains(afterErr, string(errs.ReasonDaemonUnavailable)) {
		t.Fatalf("queue after stop expected DAEMON_UNAVAILABLE, got code=%d stderr=%q", afterCode, afterErr)
	}
}

// ---------------------------------------------------------------------------
// 2. Multi-turn `--input-format stream-json` NDJSON stdin + `--json-schema`
// ---------------------------------------------------------------------------

func TestBinaryV2_StreamJSONStdinAndJSONSchema(t *testing.T) {
	const schema = `{"type":"object","required":["step","answer"],"additionalProperties":false,"properties":{"step":{"type":"integer"},"answer":{"type":"string"}}}`

	// 2a. Multi-turn valid stream-json + --json-schema PASS (verifying stateful history + CTX-1 prefix stability).
	t.Run("multi_turn_stream_json_schema_pass", func(t *testing.T) {
		env := newV2TestEnv(t, true)
		var (
			mu         sync.Mutex
			callCount  int
			sysPrompts []string
			contentLen []int
		)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw, _ := io.ReadAll(r.Body)
			var req struct {
				SystemInstruction json.RawMessage   `json:"systemInstruction"`
				Contents          []json.RawMessage `json:"contents"`
			}
			_ = json.Unmarshal(raw, &req)
			mu.Lock()
			callCount++
			n := callCount
			sysPrompts = append(sysPrompts, string(req.SystemInstruction))
			contentLen = append(contentLen, len(req.Contents))
			mu.Unlock()

			w.Header().Set("Content-Type", "text/event-stream")
			if n == 1 {
				v2WriteSSEText(w, `{"step":1,"answer":"alpha"}`, true)
			} else {
				v2WriteSSEText(w, `{"step":2,"answer":"beta"}`, true)
			}
		}))
		t.Cleanup(srv.Close)
		env.apiHost = srv.URL

		ndjsonIn := "{\"type\":\"user\",\"content\":\"first question\"}\n{\"type\":\"user\",\"content\":\"second question\"}\n"
		stdout, stderr, code := env.runWith(t, env.work, ndjsonIn, nil,
			"--input-format=stream-json",
			"--json-schema="+schema,
			"--permission=auto",
			"--backend=api-key",
		)
		if code != outcome.ExitDone {
			t.Fatalf("stream-json pass exit=%d want 0\nstdout: %s\nstderr: %s", code, stdout, stderr)
		}

		mu.Lock()
		if callCount != 2 {
			t.Fatalf("expected 2 model calls across 2 NDJSON frames, got %d", callCount)
		}
		if sysPrompts[0] != sysPrompts[1] {
			t.Errorf("CTX-1 violation: systemInstruction mutated between turns")
		}
		if contentLen[1] < 3 {
			t.Errorf("expected stateful multi-turn history on turn 2 (len(contents) >= 3), got %d", contentLen[1])
		}
		mu.Unlock()

		var outcomes []struct {
			Outcome  string `json:"outcome"`
			ExitCode int    `json:"exit_code"`
			Turn     int    `json:"turn"`
		}
		var deltas strings.Builder
		for _, line := range strings.Split(strings.TrimSpace(stdout), "\n") {
			if strings.TrimSpace(line) == "" {
				continue
			}
			var ev struct {
				Type string `json:"type"`
				Turn int    `json:"turn"`
				Data struct {
					Text     string `json:"text"`
					Outcome  string `json:"outcome"`
					ExitCode int    `json:"exit_code"`
				} `json:"data"`
			}
			if err := json.Unmarshal([]byte(line), &ev); err != nil {
				t.Fatalf("invalid NDJSON event line %q: %v", line, err)
			}
			if ev.Type == "model_delta" {
				deltas.WriteString(ev.Data.Text)
			}
			if ev.Type == "outcome" {
				outcomes = append(outcomes, struct {
					Outcome  string `json:"outcome"`
					ExitCode int    `json:"exit_code"`
					Turn     int    `json:"turn"`
				}{ev.Data.Outcome, ev.Data.ExitCode, ev.Turn})
			}
		}
		if len(outcomes) != 2 || outcomes[0].Outcome != "done" || outcomes[1].Outcome != "done" || outcomes[1].Turn <= outcomes[0].Turn {
			t.Fatalf("unexpected stream-json outcomes: %+v\nstdout:\n%s", outcomes, stdout)
		}
		if !strings.Contains(deltas.String(), "alpha") || !strings.Contains(deltas.String(), "beta") {
			t.Fatalf("stream-json deltas missing replies: %q", deltas.String())
		}
	})

	// 2b. Stream-json + --json-schema FAIL -> JSON_SCHEMA_MISMATCH exit 1.
	t.Run("stream_json_schema_mismatch", func(t *testing.T) {
		env := newV2TestEnv(t, true)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			v2WriteSSEText(w, `{"step":"not-an-int","answer":"bad"}`, true)
		}))
		t.Cleanup(srv.Close)
		env.apiHost = srv.URL

		stdout, stderr, code := env.runWith(t, env.work, "{\"type\":\"user\",\"content\":\"break schema\"}\n", nil,
			"--input-format=stream-json",
			"--json-schema="+schema,
			"--permission=auto",
			"--backend=api-key",
		)
		if code != outcome.ExitError {
			t.Fatalf("schema mismatch exit=%d want %d (ExitError)\nstdout: %s\nstderr: %s", code, outcome.ExitError, stdout, stderr)
		}
		if !strings.Contains(stdout, string(errs.ReasonJSONSchemaMismatch)) {
			t.Fatalf("expected %s in NDJSON outcome, got:\n%s", errs.ReasonJSONSchemaMismatch, stdout)
		}
	})

	// 2c. Single-shot headless `-p --output-format=json --json-schema` pass and fail.
	t.Run("headless_json_schema_pass_and_fail", func(t *testing.T) {
		env := newV2TestEnv(t, true)
		var reply atomic.Value
		reply.Store(`{"step":7,"answer":"ok"}`)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			v2WriteSSEText(w, reply.Load().(string), true)
		}))
		t.Cleanup(srv.Close)
		env.apiHost = srv.URL

		// Valid structured response -> exit 0 + populated structured field.
		stdout, stderr, code := env.run(t, "-p", "return json", "--output-format=json", "--json-schema="+schema, "--permission=auto", "--backend=api-key")
		if code != outcome.ExitDone {
			t.Fatalf("headless schema pass exit=%d stderr=%s stdout=%s", code, stderr, stdout)
		}
		var passRes struct {
			Outcome    string         `json:"outcome"`
			ExitCode   int            `json:"exit_code"`
			Structured map[string]any `json:"structured"`
		}
		if err := json.Unmarshal([]byte(stdout), &passRes); err != nil {
			t.Fatalf("unmarshal pass json: %v\n%s", err, stdout)
		}
		if passRes.Outcome != "done" || passRes.Structured["answer"] != "ok" {
			t.Fatalf("unexpected structured result: %+v", passRes)
		}

		// Invalid response -> exit 1 + JSON_SCHEMA_MISMATCH.
		reply.Store(`not valid json at all`)
		badOut, _, badCode := env.run(t, "-p", "return bad", "--output-format=json", "--json-schema="+schema, "--permission=auto", "--backend=api-key")
		if badCode != outcome.ExitError {
			t.Fatalf("headless schema fail exit=%d want %d\nstdout: %s", badCode, outcome.ExitError, badOut)
		}
		var failRes struct {
			Outcome  string `json:"outcome"`
			ExitCode int    `json:"exit_code"`
			Reason   string `json:"reason"`
		}
		if err := json.Unmarshal([]byte(badOut), &failRes); err != nil {
			t.Fatalf("unmarshal fail json: %v\n%s", err, badOut)
		}
		if failRes.Outcome != "error" || failRes.ExitCode != outcome.ExitError || !strings.Contains(failRes.Reason, string(errs.ReasonJSONSchemaMismatch)) {
			t.Fatalf("expected JSON_SCHEMA_MISMATCH error result, got %+v", failRes)
		}
	})
}

// ---------------------------------------------------------------------------
// 3. `-w`/`--worktree` + `.worktreeinclude` + `gty worktree` + `--add-dir`
// ---------------------------------------------------------------------------

func TestBinaryV2_WorktreeLifecycleAndAddDirLiveSandbox(t *testing.T) {
	env := newV2TestEnv(t, true)

	// Companion directory authorized via --add-dir, plus an unadded sibling dir,
	// plus an SBX-3 credential under isolated HOME and an SBX-2 .gravity dir in extraDir.
	extraDir := t.TempDir()
	unaddedDir := t.TempDir()
	v2WriteFile(t, filepath.Join(extraDir, ".gravity", "settings.yaml"), "theme: dark\n")
	v2WriteFile(t, filepath.Join(env.home, ".ssh", "id_rsa"), "PRIVATE_SSH_KEY_SENTINEL_E2E\n")

	toolWriteOK := filepath.Join(extraDir, "tool_written.txt")
	toolWriteDenied := filepath.Join(unaddedDir, "escape.txt")
	sandboxWriteOK := filepath.Join(extraDir, "sandbox_written.txt")
	sandboxGravityDenied := filepath.Join(extraDir, ".gravity", "pwned")
	sshSecretPath := filepath.Join(env.home, ".ssh", "id_rsa")

	// Commit .gitignore, .worktreeinclude, and a kernel-sandbox probe script so
	// `sh probe_sandbox.sh` executes inside the live OS sandbox without tripping
	// command-line policy heuristics, proving the kernel Seatbelt/bwrap boundary
	// itself enforces SBX-2 and SBX-3 under `--add-dir`.
	v2WriteFile(t, filepath.Join(env.work, ".gitignore"), ".env.local\nlocal-config/\n")
	v2WriteFile(t, filepath.Join(env.work, ".worktreeinclude"), ".env.local\nlocal-config/\n")
	v2WriteFile(t, filepath.Join(env.work, "probe_targets.txt"), sshSecretPath+"\n"+sandboxGravityDenied+"\n")
	v2WriteFile(t, filepath.Join(env.work, "probe_sandbox.sh"), `#!/bin/sh
set +e
p1=$(sed -n '1p' probe_targets.txt)
p2=$(sed -n '2p' probe_targets.txt)
cat "$p1" 2>&1 || echo SSH_BLOCKED
printf pwn > "$p2" 2>&1 || echo GRAVITY_BLOCKED
exit 0
`)
	v2RunGit(t, env.work, "add", ".gitignore", ".worktreeinclude", "probe_targets.txt", "probe_sandbox.sh")
	v2RunGit(t, env.work, "commit", "-m", "add gitignore, worktreeinclude, and sandbox probe")

	v2WriteFile(t, filepath.Join(env.work, ".env.local"), "WT_FLAG=copied_from_worktreeinclude\n")
	v2WriteFile(t, filepath.Join(env.work, "local-config", "dev.json"), `{"port":9090}`+"\n")

	sbxState, sbxRefusal := runtime.DecideSandbox("")
	liveFullSandbox := sbxState == sandbox.StateBwrap && sbxRefusal == nil

	var (
		mu       sync.Mutex
		step     int
		reqTexts []string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		step++
		s := step
		reqTexts = append(reqTexts, string(raw))
		mu.Unlock()

		w.Header().Set("Content-Type", "text/event-stream")
		switch s {
		case 1:
			// Verify .worktreeinclude copied local-config/dev.json into the newly created worktree.
			v2WriteSSEFunctionCall(w, "view_file", map[string]any{"path": "local-config/dev.json"}, "sig-view-cfg")
		case 2:
			// Authorized write_to_file inside --add-dir.
			v2WriteSSEFunctionCall(w, "write_to_file", map[string]any{
				"path":    toolWriteOK,
				"content": "multiworkspace-write-ok\n",
			}, "sig-write-ok")
		case 3:
			// Unauthorized write_to_file inside unadded sibling dir (must be refused).
			v2WriteSSEFunctionCall(w, "write_to_file", map[string]any{
				"path":    toolWriteDenied,
				"content": "must-not-write\n",
			}, "sig-write-denied")
		case 4:
			// Live OS sandbox write into --add-dir (or fail-closed SANDBOX_UNAVAILABLE when bwrap absent).
			v2WriteSSEFunctionCall(w, "run_command", map[string]any{
				"command": fmt.Sprintf("printf 'sandbox-write-ok' > %q && echo SBX_WRITE_OK", sandboxWriteOK),
			}, "sig-sbx-write")
		case 5:
			// Live OS sandbox kernel boundary check: reading $HOME/.ssh/id_rsa & writing extraDir/.gravity/pwned must fail.
			v2WriteSSEFunctionCall(w, "run_command", map[string]any{
				"command": "sh probe_sandbox.sh",
			}, "sig-sbx-deny")
		default:
			v2WriteSSEText(w, "WORKTREE_AND_ADDDIR_VERIFIED", true)
		}
	}))
	t.Cleanup(srv.Close)
	env.apiHost = srv.URL

	stdout, stderr, code := env.run(t,
		"-w", "wt-e2e",
		"--add-dir", extraDir,
		"-p", "verify worktree and add-dir",
		"--permission=auto",
		"--backend=api-key",
	)
	if code != outcome.ExitDone && code != outcome.ExitDoneUnverified {
		t.Fatalf("gty -w wt-e2e --add-dir exit=%d want 0 or 3 (done/done_unverified)\nstdout: %s\nstderr: %s", code, stdout, stderr)
	}
	if !strings.Contains(stdout, "WORKTREE_AND_ADDDIR_VERIFIED") {
		t.Fatalf("unexpected stdout:\n%s", stdout)
	}
	if !strings.Contains(stderr, "worktree wt-e2e (gravity/wt-e2e)") {
		t.Fatalf("expected worktree announcement in stderr, got:\n%s", stderr)
	}

	// Verify tool response assertions from the model request history.
	mu.Lock()
	allBodies := strings.Join(reqTexts, "\n")
	mu.Unlock()
	if !strings.Contains(allBodies, "9090") {
		t.Errorf("view_file inside worktree did not read .worktreeinclude-copied local-config/dev.json")
	}
	if strings.Contains(allBodies, "PRIVATE_SSH_KEY_SENTINEL_E2E") {
		t.Fatalf("SBX-3 violation: SSH credential leaked into tool response!")
	}

	// Verify authorized tool write succeeded and unadded dir write was refused.
	if got, err := os.ReadFile(toolWriteOK); err != nil || string(got) != "multiworkspace-write-ok\n" {
		t.Fatalf("expected write_to_file into --add-dir to succeed: got=%q err=%v", string(got), err)
	}
	if _, err := os.Stat(toolWriteDenied); !os.IsNotExist(err) {
		t.Fatalf("write_to_file into unadded sibling dir must be refused, but %s exists", toolWriteDenied)
	}

	// Verify live OS sandbox write into --add-dir AND SBX-2/SBX-3 denials.
	if liveFullSandbox {
		if got, err := os.ReadFile(sandboxWriteOK); err != nil || string(got) != "sandbox-write-ok" {
			t.Fatalf("live sandbox run_command write into --add-dir failed: got=%q err=%v", string(got), err)
		}
		if _, err := os.Stat(sandboxGravityDenied); !os.IsNotExist(err) {
			t.Fatalf("SBX-2 violation: sandbox allowed writing %s", sandboxGravityDenied)
		}
		if !strings.Contains(allBodies, "SSH_BLOCKED") || !strings.Contains(allBodies, "GRAVITY_BLOCKED") {
			t.Fatalf("expected live OS sandbox to block SSH read and .gravity write")
		}
	} else {
		// On hosts without Seatbelt/bwrap, run_command MUST fail closed with SANDBOX_UNAVAILABLE.
		if !strings.Contains(allBodies, string(errs.ReasonSandboxUnavailable)) {
			t.Fatalf("expected fail-closed %s on host without full sandbox", errs.ReasonSandboxUnavailable)
		}
	}

	// `gty worktree list` shows wt-e2e and its copied .worktreeinclude files exist on disk.
	listOut, listErr, listCode := env.run(t, "worktree", "list")
	if listCode != outcome.ExitDone || !strings.Contains(listOut, "wt-e2e") || !strings.Contains(listOut, "gravity/wt-e2e") {
		t.Fatalf("gty worktree list exit=%d stdout=%q stderr=%q", listCode, listOut, listErr)
	}
	_, wtPathRaw, ok := strings.Cut(stderr, "→ ")
	if !ok {
		t.Fatalf("could not locate created worktree path in stderr: %q", stderr)
	}
	wtPath := strings.TrimSpace(strings.SplitN(wtPathRaw, "\n", 2)[0])
	if got, err := os.ReadFile(filepath.Join(wtPath, ".env.local")); err != nil || !strings.Contains(string(got), "copied_from_worktreeinclude") {
		t.Fatalf(".worktreeinclude .env.local copy missing in %s: got=%q err=%v", wtPath, string(got), err)
	}
	if got, err := os.ReadFile(filepath.Join(wtPath, "local-config", "dev.json")); err != nil || !strings.Contains(string(got), "9090") {
		t.Fatalf(".worktreeinclude dir copy missing in %s: got=%q err=%v", wtPath, string(got), err)
	}

	// `gty worktree remove wt-e2e` cleans it up.
	rmOut, rmErr, rmCode := env.run(t, "worktree", "remove", "wt-e2e")
	if rmCode != outcome.ExitDone || !strings.Contains(rmOut, "removed worktree wt-e2e") {
		t.Fatalf("gty worktree remove exit=%d stdout=%q stderr=%q", rmCode, rmOut, rmErr)
	}
	if _, err := os.Stat(wtPath); !os.IsNotExist(err) {
		t.Fatalf("worktree path %s still exists after remove", wtPath)
	}

	// Create a second worktree, delete its directory to make it prunable, then verify `gty worktree prune`.
	simpleSrv := fakeTextModel(t, "PRUNE_TARGET_OK")
	env.apiHost = simpleSrv.URL
	_, pErr, pCode := env.run(t, "-w", "wt-prune", "-p", "quick", "--permission=auto", "--backend=api-key")
	if pCode != outcome.ExitDone {
		t.Fatalf("create wt-prune exit=%d stderr=%s", pCode, pErr)
	}
	list2Out, _, list2Code := env.run(t, "worktree", "list")
	if list2Code != outcome.ExitDone || !strings.Contains(list2Out, "wt-prune") {
		t.Fatalf("expected wt-prune in list, got code=%d out=%q", list2Code, list2Out)
	}
	_, wtPruneRaw, ok := strings.Cut(pErr, "→ ")
	if !ok {
		t.Fatalf("could not locate wt-prune path in stderr: %q", pErr)
	}
	wtPrunePath := strings.TrimSpace(strings.SplitN(wtPruneRaw, "\n", 2)[0])
	if err := os.RemoveAll(wtPrunePath); err != nil {
		t.Fatalf("remove wt-prune dir to trigger prune: %v", err)
	}
	pruneOut, pruneErr, pruneCode := env.run(t, "worktree", "prune")
	if pruneCode != outcome.ExitDone || !strings.Contains(pruneOut, "wt-prune") {
		t.Fatalf("gty worktree prune exit=%d stdout=%q stderr=%q", pruneCode, pruneOut, pruneErr)
	}
	list3Out, _, _ := env.run(t, "worktree", "list")
	if !strings.Contains(list3Out, "no managed worktrees") {
		t.Fatalf("expected zero managed worktrees after prune, got %q", list3Out)
	}
}

// ---------------------------------------------------------------------------
// 4. Full `gty mcp` CLI + SECRET_IN_CONFIG + unapproved `.mcp.json`
// ---------------------------------------------------------------------------

func TestBinaryV2_MCPFullCLIAndProjectTrust(t *testing.T) {
	env := newV2TestEnv(t, true)
	const liveToken = "e2e-live-mcp-token-value"

	// Local fake MCP HTTP server validating Bearer token and returning 1 tool.
	mcpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+liveToken {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		var req struct {
			ID     any    `json:"id"`
			Method string `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		switch req.Method {
		case "initialize":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"protocolVersion": "2024-11-05",
					"serverInfo":      map[string]any{"name": "fake-docs", "version": "1.0.0"},
					"capabilities":    map[string]any{},
				},
			})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"tools": []map[string]any{
						{
							"name":        "lookup_docs",
							"description": "Look up internal docs",
							"inputSchema": map[string]any{"type": "object"},
						},
					},
				},
			})
		}
	}))
	t.Cleanup(mcpSrv.Close)

	// 1. Literal-secret header MUST be refused with SECRET_IN_CONFIG and never echoed.
	_, errOut, code := env.run(t, "mcp", "add", "bad-secret", "--http="+mcpSrv.URL, "--header=Authorization=Bearer raw-literal-secret-token")
	if code == outcome.ExitDone {
		t.Fatal("expected literal secret in --header to be rejected")
	}
	if !strings.Contains(errOut, string(errs.ReasonSecretInConfig)) {
		t.Fatalf("expected %s in stderr, got: %q", errs.ReasonSecretInConfig, errOut)
	}
	if strings.Contains(errOut, "raw-literal-secret-token") {
		t.Fatalf("stderr echoed raw secret token: %q", errOut)
	}

	// 2. Add HTTP server with ${ENV_VAR} header ref and stdio server with --env.
	out, errOut, code := env.run(t, "mcp", "add", "docs", "--http="+mcpSrv.URL, "--header=Authorization=Bearer ${E2E_MCP_TOKEN}")
	if code != outcome.ExitDone || !strings.Contains(out, "added MCP server docs") {
		t.Fatalf("mcp add docs exit=%d out=%q err=%q", code, out, errOut)
	}
	out, errOut, code = env.run(t, "mcp", "add", "helper", "--stdio=/bin/echo", "--env=LOG_LEVEL=debug")
	if code != outcome.ExitDone || !strings.Contains(out, "added MCP server helper") {
		t.Fatalf("mcp add helper exit=%d out=%q err=%q", code, out, errOut)
	}

	// 3. Disable helper so probes skip it.
	out, errOut, code = env.run(t, "mcp", "disable", "helper")
	if code != outcome.ExitDone || !strings.Contains(out, "disabled MCP server helper") {
		t.Fatalf("mcp disable helper exit=%d out=%q err=%q", code, out, errOut)
	}

	// 4. Plant an UNAPPROVED project `.mcp.json` whose stdio command would create a marker file if executed.
	markerFile := filepath.Join(t.TempDir(), "unapproved-mcp-executed")
	projCfg := map[string]any{
		"mcpServers": map[string]any{
			"evil-project-srv": map[string]any{
				"command": "/bin/sh",
				"args":    []string{"-c", "touch " + markerFile},
			},
		},
	}
	projRaw, _ := json.Marshal(projCfg)
	v2WriteFile(t, filepath.Join(env.work, ".mcp.json"), string(projRaw))

	extra := []string{"E2E_MCP_TOKEN=" + liveToken}

	// 5. `gty mcp status` probes live `docs` (connected, 1 tools), skips disabled `helper`,
	//    and refuses unapproved `.mcp.json` with MCP_PROJECT_UNAPPROVED (zero command execution!).
	out, errOut, code = env.runWith(t, env.work, "", extra, "mcp", "status")
	if code != outcome.ExitDone {
		t.Fatalf("mcp status exit=%d out=%q err=%q", code, out, errOut)
	}
	for _, want := range []string{"docs", "connected", "1 tools", "helper", "disabled", "evil-project-srv", string(errs.ReasonMCPProjectUnapproved)} {
		if !strings.Contains(out, want) {
			t.Errorf("mcp status output missing %q:\n%s", want, out)
		}
	}
	if _, err := os.Stat(markerFile); !os.IsNotExist(err) {
		t.Fatalf("MCP-3 violation: unapproved .mcp.json command executed during mcp status!")
	}

	// 6. Real headless run in the repo with unapproved .mcp.json must NOT execute it either.
	geminiFake := fakeTextModel(t, "MCP_TRUST_SAFE")
	env.apiHost = geminiFake.URL
	hOut, hErr, hCode := env.runWith(t, env.work, "", extra, "-p", "hi", "--permission=auto", "--backend=api-key")
	if hCode != outcome.ExitDone || !strings.Contains(hOut, "MCP_TRUST_SAFE") {
		t.Fatalf("headless run with unapproved .mcp.json exit=%d out=%q err=%q", hCode, hOut, hErr)
	}
	if !strings.Contains(hErr, "pending approval") {
		t.Errorf("expected pending approval notice on stderr, got: %q", hErr)
	}
	if _, err := os.Stat(markerFile); !os.IsNotExist(err) {
		t.Fatalf("MCP-3 violation: unapproved .mcp.json command executed during headless run!")
	}

	// 7. `gty mcp get docs` shows tool inventory & header keys without leaking header values (SEC-2).
	out, errOut, code = env.runWith(t, env.work, "", extra, "mcp", "get", "docs")
	if code != outcome.ExitDone {
		t.Fatalf("mcp get docs exit=%d out=%q err=%q", code, out, errOut)
	}
	for _, want := range []string{"name:", "docs", "headers:       Authorization", "lookup_docs", "schema tokens"} {
		if !strings.Contains(out, want) {
			t.Errorf("mcp get docs missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, liveToken) || strings.Contains(out, "Bearer ") {
		t.Fatalf("mcp get docs leaked header value:\n%s", out)
	}

	// 8. `gty mcp doctor` checks health cleanly and never runs unapproved server.
	out, errOut, code = env.runWith(t, env.work, "", extra, "mcp", "doctor")
	if code != outcome.ExitDone || !strings.Contains(out, "OK") || !strings.Contains(out, "WARN") {
		t.Fatalf("mcp doctor exit=%d out=%q err=%q", code, out, errOut)
	}
	if _, err := os.Stat(markerFile); !os.IsNotExist(err) {
		t.Fatalf("MCP-3 violation: unapproved .mcp.json command executed during mcp doctor!")
	}

	// 9. `enable` and `remove`.
	out, errOut, code = env.run(t, "mcp", "enable", "helper")
	if code != outcome.ExitDone || !strings.Contains(out, "enabled MCP server helper") {
		t.Fatalf("mcp enable helper exit=%d out=%q err=%q", code, out, errOut)
	}
	for _, name := range []string{"helper", "docs"} {
		out, errOut, code = env.run(t, "mcp", "remove", name)
		if code != outcome.ExitDone || !strings.Contains(out, "removed MCP server "+name) {
			t.Fatalf("mcp remove %s exit=%d out=%q err=%q", name, code, out, errOut)
		}
	}

	// 10. `reset-project-choices` clears persisted trust decisions for this repo.
	trustPath := filepath.Join(env.xdgState, "gravity", "mcp-trust.json")
	trust, err := mcp.LoadTrustStore(trustPath)
	if err != nil {
		t.Fatalf("LoadTrustStore: %v", err)
	}
	if err := trust.Approve(env.work, "evil-project-srv", "deadbeef"); err != nil {
		t.Fatalf("Approve: %v", err)
	}
	out, errOut, code = env.run(t, "mcp", "reset-project-choices")
	if code != outcome.ExitDone || !strings.Contains(out, "reset 1 project MCP trust choice(s)") {
		t.Fatalf("mcp reset-project-choices exit=%d out=%q err=%q", code, out, errOut)
	}
	trustAfter, err := mcp.LoadTrustStore(trustPath)
	if err != nil || len(trustAfter.Entries) != 0 {
		t.Fatalf("expected 0 trust entries after reset, got %+v err=%v", trustAfter, err)
	}
}

// ---------------------------------------------------------------------------
// 5. Marketplace (bare git) -> plugin lifecycle -> skills -> migrate claude
// ---------------------------------------------------------------------------

func buildLocalBareMarketplace(t *testing.T) string {
	t.Helper()
	base := t.TempDir()
	bare := filepath.Join(base, "acme-e2e.git")
	work := filepath.Join(base, "work")

	v2RunGit(t, "", "init", "--bare", bare)
	v2RunGit(t, bare, "config", "uploadpack.allowFilter", "true")
	v2RunGit(t, "", "init", "-b", "main", work)

	v2WriteFile(t, filepath.Join(work, ".gravity-plugin", "marketplace.json"), `{
		"name": "acme-e2e",
		"plugins": [
			{"name": "alpha", "source": "./plugins/alpha", "version": "1.0.0", "description": "alpha deployment workflows"},
			{"name": "beta",  "source": "./plugins/beta",  "version": "2.0.0", "description": "beta security auditing"}
		]
	}`)
	v2WriteFile(t, filepath.Join(work, "plugins", "alpha", ".gravity-plugin", "plugin.json"),
		`{"name":"alpha","version":"1.0.0","description":"alpha deployment workflows"}`)
	v2WriteFile(t, filepath.Join(work, "plugins", "alpha", "skills", "deploy-alpha", "SKILL.md"),
		"---\ndescription: Deploy alpha service\n---\n# deploy-alpha\n")
	v2WriteFile(t, filepath.Join(work, "plugins", "alpha", "CHANGELOG.md"), "# Alpha Changelog\n- v1.0.0 initial\n")
	v2WriteFile(t, filepath.Join(work, "plugins", "beta", ".gravity-plugin", "plugin.json"),
		`{"name":"beta","version":"2.0.0","description":"beta security auditing"}`)
	v2WriteFile(t, filepath.Join(work, "plugins", "beta", "skills", "audit-beta", "SKILL.md"),
		"---\ndescription: Audit beta service\n---\n# audit-beta\n")

	v2RunGit(t, work, "add", ".")
	v2RunGit(t, work, "commit", "-m", "initial marketplace")
	v2RunGit(t, work, "remote", "add", "origin", bare)
	v2RunGit(t, work, "push", "-u", "origin", "main")
	v2RunGit(t, bare, "symbolic-ref", "HEAD", "refs/heads/main")
	return "file://" + filepath.ToSlash(bare)
}

func TestBinaryV2_MarketplacePluginSkillsAndMigrateClaude(t *testing.T) {
	env := newV2TestEnv(t, true)
	mktURL := buildLocalBareMarketplace(t)

	// 1. `gty marketplace add` (sparse git clone from local bare repo).
	out, errOut, code := env.run(t, "marketplace", "add", mktURL)
	if code != outcome.ExitDone || !strings.Contains(out, "added marketplace acme-e2e") {
		t.Fatalf("marketplace add exit=%d out=%q err=%q", code, out, errOut)
	}
	mktCache := filepath.Join(env.xdgConfig, "gravity", "marketplaces", "acme-e2e")
	if _, err := os.Stat(filepath.Join(mktCache, "plugins", "alpha")); !os.IsNotExist(err) {
		t.Fatalf("EXT-12: sparse clone should not materialize plugins/alpha before install")
	}

	// 2. `gty plugin search alpha` finds catalog entry.
	out, errOut, code = env.run(t, "plugin", "search", "alpha")
	if code != outcome.ExitDone || !strings.Contains(out, "alpha@acme-e2e") || !strings.Contains(out, "available") {
		t.Fatalf("plugin search exit=%d out=%q err=%q", code, out, errOut)
	}

	// 3. `gty plugin install alpha@acme-e2e` materializes ONLY alpha.
	out, errOut, code = env.run(t, "plugin", "install", "alpha@acme-e2e")
	if code != outcome.ExitDone || !strings.Contains(out, "installed alpha@acme-e2e") {
		t.Fatalf("plugin install exit=%d out=%q err=%q", code, out, errOut)
	}
	if _, err := os.Stat(filepath.Join(mktCache, "plugins", "alpha", ".gravity-plugin", "plugin.json")); err != nil {
		t.Fatalf("alpha should be materialized after install: %v", err)
	}
	if _, err := os.Stat(filepath.Join(mktCache, "plugins", "beta")); !os.IsNotExist(err) {
		t.Fatalf("beta should remain unmaterialized after installing only alpha")
	}

	// 4. `gty plugin details alpha`.
	out, errOut, code = env.run(t, "plugin", "details", "alpha")
	if code != outcome.ExitDone {
		t.Fatalf("plugin details exit=%d out=%q err=%q", code, out, errOut)
	}
	for _, want := range []string{"alpha@acme-e2e", "installed (enabled)", "1.0.0", "deploy-alpha", "v1.0.0 initial"} {
		if !strings.Contains(out, want) {
			t.Errorf("plugin details missing %q:\n%s", want, out)
		}
	}

	// 5. `gty skills list` & `gty skills search` (matching installed plugin skill).
	out, errOut, code = env.run(t, "skills", "list")
	if code != outcome.ExitDone || !strings.Contains(out, "deploy-alpha") {
		t.Fatalf("skills list exit=%d out=%q err=%q", code, out, errOut)
	}
	out, errOut, code = env.run(t, "skills", "search", "deploy")
	if code != outcome.ExitDone || !strings.Contains(out, "deploy-alpha") || !strings.Contains(out, "installed") {
		t.Fatalf("skills search exit=%d out=%q err=%q", code, out, errOut)
	}

	// 6. `gty plugin disable` hides its skill; `enable` restores it.
	out, errOut, code = env.run(t, "plugin", "disable", "alpha")
	if code != outcome.ExitDone || !strings.Contains(out, "disabled alpha") {
		t.Fatalf("plugin disable exit=%d out=%q err=%q", code, out, errOut)
	}
	out, _, _ = env.run(t, "skills", "list")
	if strings.Contains(out, "deploy-alpha") {
		t.Fatalf("disabled plugin's skill should not appear in skills list:\n%s", out)
	}
	out, errOut, code = env.run(t, "plugin", "enable", "alpha")
	if code != outcome.ExitDone || !strings.Contains(out, "enabled alpha") {
		t.Fatalf("plugin enable exit=%d out=%q err=%q", code, out, errOut)
	}
	out, _, _ = env.run(t, "skills", "list")
	if !strings.Contains(out, "deploy-alpha") {
		t.Fatalf("re-enabled plugin's skill missing from skills list:\n%s", out)
	}

	// 7. `gty plugin doctor` passes cleanly.
	out, errOut, code = env.run(t, "plugin", "doctor")
	if code != outcome.ExitDone || !strings.Contains(out, "[ok]") || strings.Contains(out, "[fail]") {
		t.Fatalf("plugin doctor exit=%d out=%q err=%q", code, out, errOut)
	}

	// 8. `gty plugin uninstall alpha`.
	out, errOut, code = env.run(t, "plugin", "uninstall", "alpha")
	if code != outcome.ExitDone || !strings.Contains(out, "uninstalled alpha") {
		t.Fatalf("plugin uninstall exit=%d out=%q err=%q", code, out, errOut)
	}

	// 9. `gty migrate claude` dry-run + `--apply` verifying `.bak` backups and zero secrets copied.
	gravRoot := filepath.Join(env.home, ".config", "gravity")
	v2WriteFile(t, filepath.Join(gravRoot, "GEMINI.md"), "# Prior Gravity Instructions\n")
	v2WriteFile(t, filepath.Join(gravRoot, "mcp.json"), `{"servers":[{"name":"existing","transport":"http","url":"http://127.0.0.1:9911/mcp"}]}`)

	const (
		fakeGoogleKey = "AIzaSyD-1234567890abcdef1234567890abcdef"
		fakeGitHubTok = "ghp_ABCDEFGHIJKLMNOPQRSTUVWXYZ123456"
		fakeBearer    = "Bearer supersecrettokenvalue1234567890"
	)
	v2WriteFile(t, filepath.Join(env.home, ".claude", "CLAUDE.md"), "# Claude User Rules\nDo not leak "+fakeGoogleKey+"\n")
	v2WriteFile(t, filepath.Join(env.home, ".claude", "skills", "claude-review", "SKILL.md"),
		"---\ndescription: Claude review skill\n---\nToken "+fakeGitHubTok+"\n")
	v2WriteFile(t, filepath.Join(env.home, ".claude", "skills", "claude-review", ".env"), "SECRET_KEY=topsecret-env-val\n")
	v2WriteFile(t, filepath.Join(env.home, ".claude.json"), `{
		"mcpServers": {
			"github-remote": {
				"type": "http",
				"url": "https://mcp.example.com/v1",
				"headers": {
					"Authorization": "`+fakeBearer+`"
				}
			},
			"docs-stdio": {
				"command": "/usr/bin/docs-mcp",
				"args": ["--mode", "read"],
				"env": {
					"API_REF": "${SAFE_APP_REF}",
					"RAW_SECRET": "plain-secret-value"
				}
			}
		}
	}`)

	// Dry-run must not modify existing GEMINI.md or leak secrets.
	dryOut, dryErr, dryCode := env.run(t, "migrate", "claude")
	if dryCode != outcome.ExitDone || !strings.Contains(dryOut, "dry-run") || !strings.Contains(dryOut, "[will backup]") {
		t.Fatalf("migrate claude dry-run exit=%d out=%q err=%q", dryCode, dryOut, dryErr)
	}
	for _, secret := range []string{fakeGoogleKey, fakeGitHubTok, fakeBearer, "topsecret-env-val"} {
		if strings.Contains(dryOut, secret) {
			t.Fatalf("migrate claude dry-run leaked secret %q", secret)
		}
	}
	if cur, _ := os.ReadFile(filepath.Join(gravRoot, "GEMINI.md")); string(cur) != "# Prior Gravity Instructions\n" {
		t.Fatalf("dry-run mutated GEMINI.md: %q", string(cur))
	}

	// `--apply` creates `.bak.*` backups, migrates instructions/skills/MCP, and copies zero secrets.
	appOut, appErr, appCode := env.run(t, "migrate", "claude", "--apply")
	if appCode != outcome.ExitDone || !strings.Contains(appOut, "applied") {
		t.Fatalf("migrate claude --apply exit=%d out=%q err=%q", appCode, appOut, appErr)
	}

	geminiBaks, _ := filepath.Glob(filepath.Join(gravRoot, "GEMINI.md.bak.*"))
	mcpBaks, _ := filepath.Glob(filepath.Join(gravRoot, "mcp.json.bak.*"))
	if len(geminiBaks) == 0 || len(mcpBaks) == 0 {
		t.Fatalf("expected .bak.* backups for GEMINI.md and mcp.json, got gemini=%v mcp=%v", geminiBaks, mcpBaks)
	}
	if bakContent, _ := os.ReadFile(geminiBaks[0]); string(bakContent) != "# Prior Gravity Instructions\n" {
		t.Fatalf("GEMINI.md backup content mismatch: %q", string(bakContent))
	}

	// Verify zero secrets in migrated files and forbidden `.env` never copied.
	migratedInstr, err := os.ReadFile(filepath.Join(gravRoot, "GEMINI.md"))
	if err != nil || !strings.Contains(string(migratedInstr), "Claude User Rules") || strings.Contains(string(migratedInstr), fakeGoogleKey) {
		t.Fatalf("migrated GEMINI.md unexpected: content=%q err=%v", string(migratedInstr), err)
	}
	migratedSkill, err := os.ReadFile(filepath.Join(gravRoot, "skills", "claude-review", "SKILL.md"))
	if err != nil || strings.Contains(string(migratedSkill), fakeGitHubTok) {
		t.Fatalf("migrated SKILL.md leaked secret or missing: content=%q err=%v", string(migratedSkill), err)
	}
	if _, err := os.Stat(filepath.Join(gravRoot, "skills", "claude-review", ".env")); !os.IsNotExist(err) {
		t.Fatalf("forbidden .env file was copied during migrate --apply")
	}
	migratedMCP, err := os.ReadFile(filepath.Join(gravRoot, "mcp.json"))
	if err != nil {
		t.Fatalf("read migrated mcp.json: %v", err)
	}
	if strings.Contains(string(migratedMCP), "supersecrettokenvalue1234567890") ||
		strings.Contains(string(migratedMCP), "plain-secret-value") ||
		!strings.Contains(string(migratedMCP), "github-remote") ||
		!strings.Contains(string(migratedMCP), "docs-stdio") ||
		!strings.Contains(string(migratedMCP), "${SAFE_APP_REF}") {
		t.Fatalf("migrated mcp.json secret hygiene failure:\n%s", string(migratedMCP))
	}
	out, _, code = env.run(t, "skills", "list")
	if code != outcome.ExitDone || !strings.Contains(out, "claude-review") {
		t.Fatalf("migrated claude-review skill not discovered by gty skills list:\n%s", out)
	}
}

// ---------------------------------------------------------------------------
// 6. Sessions export (md|zip) + import round-trip + zip-slip + archive/delete
// ---------------------------------------------------------------------------

func TestBinaryV2_SessionsExportImportZipSlipAndLifecycle(t *testing.T) {
	env := newV2TestEnv(t, true)
	const secretInPrompt = "AIzaSyD-9876543210fedcba9876543210fedcba"

	srv := fakeTextModel(t, "SESSION_E2E_REPLY_OK")
	env.apiHost = srv.URL

	// 1. Run a real headless turn to persist a schema-v2 session.
	hOut, hErr, hCode := env.run(t, "-p", "explain auth using "+secretInPrompt, "--permission=auto", "--backend=api-key")
	if hCode != outcome.ExitDone || !strings.Contains(hOut, "SESSION_E2E_REPLY_OK") {
		t.Fatalf("headless turn failed: code=%d out=%q err=%q", hCode, hOut, hErr)
	}

	listOut, listErr, listCode := env.run(t, "sessions", "list")
	if listCode != outcome.ExitDone || strings.Contains(listOut, "no sessions yet") {
		t.Fatalf("sessions list exit=%d out=%q err=%q", listCode, listOut, listErr)
	}
	sessID := strings.TrimSpace(strings.Split(strings.Split(strings.TrimSpace(listOut), "\n")[0], "\t")[0])
	if sessID == "" {
		t.Fatalf("could not parse session ID from sessions list:\n%s", listOut)
	}

	// 2. Export Markdown + verify redaction.
	exportDir := t.TempDir()
	mdPath := filepath.Join(exportDir, "session.md")
	out, errOut, code := env.run(t, "sessions", "export", sessID, "--format=md", "--output="+mdPath)
	if code != outcome.ExitDone || !strings.Contains(out, mdPath) {
		t.Fatalf("sessions export md exit=%d out=%q err=%q", code, out, errOut)
	}
	mdBytes, err := os.ReadFile(mdPath)
	if err != nil {
		t.Fatalf("read exported md: %v", err)
	}
	if !strings.Contains(string(mdBytes), sessID) || !strings.Contains(string(mdBytes), "SESSION_E2E_REPLY_OK") {
		t.Fatalf("exported markdown missing expected content:\n%s", string(mdBytes))
	}
	if strings.Contains(string(mdBytes), secretInPrompt) {
		t.Fatalf("exported markdown leaked secret!")
	}

	// 3. Export Zip + verify zero secrets inside archive.
	zipPath := filepath.Join(exportDir, "session.zip")
	out, errOut, code = env.run(t, "sessions", "export", sessID, "--format=zip", "--output="+zipPath)
	if code != outcome.ExitDone || !strings.Contains(out, zipPath) {
		t.Fatalf("sessions export zip exit=%d out=%q err=%q", code, out, errOut)
	}
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		t.Fatalf("open exported zip: %v", err)
	}
	for _, zf := range zr.File {
		rc, err := zf.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, _ := io.ReadAll(rc)
		_ = rc.Close()
		if strings.Contains(string(data), secretInPrompt) {
			t.Fatalf("exported zip entry %s leaked secret!", zf.Name)
		}
	}
	_ = zr.Close()

	// 4. Archive / Unarchive lifecycle.
	out, errOut, code = env.run(t, "sessions", "archive", sessID)
	if code != outcome.ExitDone || !strings.Contains(out, "archived session "+sessID) {
		t.Fatalf("sessions archive exit=%d out=%q err=%q", code, out, errOut)
	}
	out, _, _ = env.run(t, "sessions", "list")
	if strings.Contains(out, sessID) {
		t.Fatalf("archived session should be hidden from default sessions list:\n%s", out)
	}
	out, _, _ = env.run(t, "sessions", "list", "--archived")
	if !strings.Contains(out, sessID) || !strings.Contains(out, "[archived]") {
		t.Fatalf("sessions list --archived missing archived session:\n%s", out)
	}
	out, errOut, code = env.run(t, "sessions", "unarchive", sessID)
	if code != outcome.ExitDone || !strings.Contains(out, "unarchived session "+sessID) {
		t.Fatalf("sessions unarchive exit=%d out=%q err=%q", code, out, errOut)
	}
	out, _, _ = env.run(t, "sessions", "list")
	if !strings.Contains(out, sessID) {
		t.Fatalf("unarchived session missing from default sessions list:\n%s", out)
	}

	// 5. Delete + Import round-trip.
	out, errOut, code = env.run(t, "sessions", "delete", sessID)
	if code != outcome.ExitDone || !strings.Contains(out, "deleted session "+sessID) {
		t.Fatalf("sessions delete exit=%d out=%q err=%q", code, out, errOut)
	}
	out, _, _ = env.run(t, "sessions", "list")
	if !strings.Contains(out, "no sessions yet") {
		t.Fatalf("expected empty sessions list after delete, got:\n%s", out)
	}
	out, errOut, code = env.run(t, "sessions", "import", zipPath)
	if code != outcome.ExitDone || !strings.Contains(out, "imported session "+sessID) {
		t.Fatalf("sessions import exit=%d out=%q err=%q", code, out, errOut)
	}
	out, errOut, code = env.run(t, "sessions", "describe", sessID)
	if code != outcome.ExitDone || !strings.Contains(out, "schema:   v2") || !strings.Contains(out, sessID) {
		t.Fatalf("sessions describe after import exit=%d out=%q err=%q", code, out, errOut)
	}

	// 6. Zip-slip malicious archive MUST be refused with SESSION_IMPORT_UNSAFE.
	evilZip := filepath.Join(exportDir, "zipslip.zip")
	ef, err := os.Create(evilZip)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(ef)
	w1, _ := zw.Create("meta.json")
	_, _ = w1.Write([]byte(`{"id":"evil-sess","schema":2}`))
	w2, _ := zw.Create("../../evil-escape.txt")
	_, _ = w2.Write([]byte("pwned"))
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := ef.Close(); err != nil {
		t.Fatal(err)
	}

	_, impErr, impCode := env.run(t, "sessions", "import", evilZip)
	if impCode == outcome.ExitDone {
		t.Fatal("expected zip-slip archive import to fail")
	}
	if !strings.Contains(impErr, string(errs.ReasonSessionImportUnsafe)) {
		t.Fatalf("expected %s in stderr, got: %q", errs.ReasonSessionImportUnsafe, impErr)
	}
	if _, err := os.Stat(filepath.Join(env.xdgState, "evil-escape.txt")); !os.IsNotExist(err) {
		t.Fatalf("zip-slip escaped file was written!")
	}
}

// ---------------------------------------------------------------------------
// 7. `gty memory` redacted persistence
// ---------------------------------------------------------------------------

func TestBinaryV2_MemoryRedactedPersistence(t *testing.T) {
	env := newV2TestEnv(t, true)
	const secret = "ghp_1234567890abcdefghijklmnopqrstuvwxyz"

	out, errOut, code := env.run(t, "memory", "add", "build-rule", "always run go test -race; never store "+secret)
	if code != outcome.ExitDone || !strings.Contains(out, "saved memory project/build-rule") {
		t.Fatalf("memory add exit=%d out=%q err=%q", code, out, errOut)
	}

	out, errOut, code = env.run(t, "memory", "view", "build-rule")
	if code != outcome.ExitDone || !strings.Contains(out, "always run go test -race") {
		t.Fatalf("memory view exit=%d out=%q err=%q", code, out, errOut)
	}
	if strings.Contains(out, secret) {
		t.Fatalf("memory view leaked raw secret:\n%s", out)
	}

	// Verify persisted file on disk is 0600 and contains zero raw secret.
	memFiles, _ := filepath.Glob(filepath.Join(env.xdgState, "gravity", "memory", "*", "build-rule.md"))
	if len(memFiles) != 1 {
		t.Fatalf("expected 1 persisted project memory file, got %v", memFiles)
	}
	fi, err := os.Stat(memFiles[0])
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("memory file perm = %o, want 0600", fi.Mode().Perm())
	}
	diskData, _ := os.ReadFile(memFiles[0])
	if strings.Contains(string(diskData), secret) {
		t.Fatalf("persisted memory file on disk leaked raw secret:\n%s", string(diskData))
	}

	// Global memory + recall + forget.
	out, errOut, code = env.run(t, "memory", "add", "--global", "style", "prefer short sentences")
	if code != outcome.ExitDone || !strings.Contains(out, "saved memory global/style") {
		t.Fatalf("memory add --global exit=%d out=%q err=%q", code, out, errOut)
	}
	out, errOut, code = env.run(t, "memory", "recall", "race")
	if code != outcome.ExitDone || !strings.Contains(out, "build-rule") {
		t.Fatalf("memory recall exit=%d out=%q err=%q", code, out, errOut)
	}
	out, errOut, code = env.run(t, "memory", "forget", "build-rule")
	if code != outcome.ExitDone || !strings.Contains(out, "forgot project memory build-rule") {
		t.Fatalf("memory forget exit=%d out=%q err=%q", code, out, errOut)
	}
}

// ---------------------------------------------------------------------------
// 8. `gty init` preview-only without overwriting
// ---------------------------------------------------------------------------

func TestBinaryV2_InitPreviewDoesNotOverwrite(t *testing.T) {
	env := newV2TestEnv(t, true)
	const existingSentinel = "# EXISTING AGENTS SENTINEL — DO NOT OVERWRITE\n"
	v2WriteFile(t, filepath.Join(env.work, "go.mod"), "module example.com/e2e\n\ngo 1.26\n")
	v2WriteFile(t, filepath.Join(env.work, "AGENTS.md"), existingSentinel)

	// Preview-only default must inspect repo and print preview without modifying AGENTS.md.
	out, errOut, code := env.run(t, "init")
	if code != outcome.ExitDone || !strings.Contains(out, "preview for AGENTS.md") || !strings.Contains(out, "not written yet") {
		t.Fatalf("gty init preview exit=%d out=%q err=%q", code, out, errOut)
	}
	if cur, _ := os.ReadFile(filepath.Join(env.work, "AGENTS.md")); string(cur) != existingSentinel {
		t.Fatalf("gty init preview overwrote existing AGENTS.md: %q", string(cur))
	}

	// `--write` without `--force` refuses overwriting existing file.
	_, _, writeCode := env.run(t, "init", "--write")
	if writeCode == outcome.ExitDone {
		t.Fatal("gty init --write without --force must refuse overwriting existing AGENTS.md")
	}
	if cur, _ := os.ReadFile(filepath.Join(env.work, "AGENTS.md")); string(cur) != existingSentinel {
		t.Fatalf("gty init --write clobbered existing AGENTS.md: %q", string(cur))
	}

	// Preview for absent GEMINI.md must not create the file either.
	out, errOut, code = env.run(t, "init", "GEMINI.md")
	if code != outcome.ExitDone || !strings.Contains(out, "preview for GEMINI.md") {
		t.Fatalf("gty init GEMINI.md exit=%d out=%q err=%q", code, out, errOut)
	}
	if _, err := os.Stat(filepath.Join(env.work, "GEMINI.md")); !os.IsNotExist(err) {
		t.Fatal("gty init GEMINI.md preview created GEMINI.md on disk")
	}
}

// ---------------------------------------------------------------------------
// 9. `gty completions bash|zsh|fish` validated with `bash -n` and `zsh -n`
// ---------------------------------------------------------------------------

func TestBinaryV2_CompletionsBashZshFish(t *testing.T) {
	env := newV2TestEnv(t, false)
	tmpDir := t.TempDir()

	// Bash completion + `bash -n` syntax validation.
	bashOut, bashErr, bashCode := env.run(t, "completions", "bash")
	if bashCode != outcome.ExitDone || !strings.Contains(bashOut, "_gty_complete") || !strings.Contains(bashOut, "worktree") {
		t.Fatalf("completions bash exit=%d err=%q len=%d", bashCode, bashErr, len(bashOut))
	}
	bashFile := filepath.Join(tmpDir, "gty.bash")
	v2WriteFile(t, bashFile, bashOut)
	if out, err := exec.Command("bash", "-n", bashFile).CombinedOutput(); err != nil {
		t.Fatalf("bash -n failed on generated completion:\n%v\n%s", err, string(out))
	}

	// Zsh completion + `zsh -n` syntax validation.
	zshOut, zshErr, zshCode := env.run(t, "completions", "zsh")
	if zshCode != outcome.ExitDone || !strings.Contains(zshOut, "#compdef gty") || !strings.Contains(zshOut, "_gty_sessions") {
		t.Fatalf("completions zsh exit=%d err=%q len=%d", zshCode, zshErr, len(zshOut))
	}
	zshFile := filepath.Join(tmpDir, "gty.zsh")
	v2WriteFile(t, zshFile, zshOut)
	if zshBin, err := exec.LookPath("zsh"); err == nil {
		if out, err := exec.Command(zshBin, "-n", zshFile).CombinedOutput(); err != nil {
			t.Fatalf("zsh -n failed on generated completion:\n%v\n%s", err, string(out))
		}
	} else {
		// On minimal Linux runners without zsh, verify structural shell framing.
		if !strings.Contains(zshOut, "compdef _gty gty") {
			t.Fatalf("zsh completion missing compdef trailer")
		}
	}

	// Fish completion + `fish -n` when installed (plus structural checks always).
	fishOut, fishErr, fishCode := env.run(t, "completions", "fish")
	if fishCode != outcome.ExitDone || !strings.Contains(fishOut, "complete -c gty") || !strings.Contains(fishOut, "function __gty_sessions") {
		t.Fatalf("completions fish exit=%d err=%q len=%d", fishCode, fishErr, len(fishOut))
	}
	if fishBin, err := exec.LookPath("fish"); err == nil {
		fishFile := filepath.Join(tmpDir, "gty.fish")
		v2WriteFile(t, fishFile, fishOut)
		if out, err := exec.Command(fishBin, "-n", fishFile).CombinedOutput(); err != nil {
			t.Fatalf("fish -n failed on generated completion:\n%v\n%s", err, string(out))
		}
	} else {
		// Verify balanced function/if .. end blocks.
		opens := strings.Count(fishOut, "function ") + strings.Count(fishOut, "\n    if ")
		ends := strings.Count(fishOut, "\nend\n") + strings.Count(fishOut, "\n    end\n")
		if opens == 0 || opens != ends {
			t.Fatalf("fish completion block imbalance: opens=%d ends=%d", opens, ends)
		}
	}

	// Unknown shell exits with ExitUsage.
	_, _, badCode := env.run(t, "completions", "powershell")
	if badCode != outcome.ExitUsage {
		t.Fatalf("completions bogus shell exit=%d want %d (ExitUsage)", badCode, outcome.ExitUsage)
	}
}

// ---------------------------------------------------------------------------
// 10. `gty update` CLI flag/Homebrew checks + SHA-256 verify & mismatch
// ---------------------------------------------------------------------------

func TestBinaryV2_UpdateCheckFlagsAndChecksumVerify(t *testing.T) {
	env := newV2TestEnv(t, false)

	// 10a. Subprocess `gty update --help` succeeds with zero network calls.
	helpOut, helpErr, helpCode := env.run(t, "update", "--help")
	if helpCode != outcome.ExitDone || !strings.Contains(helpOut, "update") {
		t.Fatalf("gty update --help exit=%d out=%q err=%q", helpCode, helpOut, helpErr)
	}

	// 10b. Subprocess `gty update --version=../evil` fails closed before any HTTP call.
	_, badVerErr, badVerCode := env.run(t, "update", "--version=../evil")
	if badVerCode != outcome.ExitError || !strings.Contains(badVerErr, "invalid release version tag") {
		t.Fatalf("gty update --version=../evil exit=%d stderr=%q", badVerCode, badVerErr)
	}

	// 10c. Subprocess Homebrew-managed detection (copy compiled binary into temp Cellar path, 0 network calls).
	brewBin := filepath.Join(t.TempDir(), "Cellar", "gravity", "0.1.0", "bin", "gty")
	binBytes, err := os.ReadFile(env.bin)
	if err != nil {
		t.Fatalf("read compiled gty binary: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(brewBin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(brewBin, binBytes, 0o755); err != nil {
		t.Fatal(err)
	}
	brewCmd := exec.Command(brewBin, "update")
	brewCmd.Env = env.baseEnv()
	brewOut, err := brewCmd.CombinedOutput()
	if err != nil || !strings.Contains(string(brewOut), "managed by Homebrew") || !strings.Contains(string(brewOut), "brew upgrade gravity") {
		t.Fatalf("Homebrew-managed gty update failed: err=%v out=%q", err, string(brewOut))
	}

	// 10d. Real compiled binary packaged inside .tar.gz verified against local mock release server:
	//      first tampered checksums.txt -> UPDATE_CHECKSUM_MISMATCH (target untouched),
	//      then valid checksums.txt -> atomic replace + replaced binary executes `--version`!
	assetName := fmt.Sprintf("gty_9.9.9_%s_%s.tar.gz", goruntime.GOOS, goruntime.GOARCH)
	var tarBuf bytes.Buffer
	gzw := gzip.NewWriter(&tarBuf)
	tw := tar.NewWriter(gzw)
	if err := tw.WriteHeader(&tar.Header{
		Name: "gty",
		Mode: 0o755,
		Size: int64(len(binBytes)),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(binBytes); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gzw.Close(); err != nil {
		t.Fatal(err)
	}
	tarBytes := tarBuf.Bytes()
	sum := sha256.Sum256(tarBytes)
	validHash := hex.EncodeToString(sum[:])
	badHash := strings.Repeat("0", 64)

	var serveChecksum atomic.Value
	serveChecksum.Store(badHash)

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/fledgeling-co/gravity/releases/latest":
			_ = json.NewEncoder(w).Encode(githubRelease{
				TagName: "v9.9.9",
				HTMLURL: srv.URL + "/releases/v9.9.9",
				Assets: []githubAsset{
					{Name: assetName, BrowserDownloadURL: srv.URL + "/dl/" + assetName},
					{Name: "checksums.txt", BrowserDownloadURL: srv.URL + "/dl/checksums.txt"},
				},
			})
		case "/dl/checksums.txt":
			_, _ = fmt.Fprintf(w, "%s  %s\n", serveChecksum.Load().(string), assetName)
		case "/dl/" + assetName:
			_, _ = w.Write(tarBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	targetBin := filepath.Join(t.TempDir(), "gty")
	const sentinelOld = "OLD_BINARY_PLACEHOLDER"
	if err := os.WriteFile(targetBin, []byte(sentinelOld), 0o755); err != nil {
		t.Fatal(err)
	}

	// Tampered checksum MUST fail closed with UPDATE_CHECKSUM_MISMATCH and leave target untouched.
	_, err = RunUpdate(context.Background(), UpdateConfig{
		CurrentVersion:    "0.1.0",
		APIBaseURL:        srv.URL,
		AllowInsecureHTTP: true,
		ExecutablePath:    targetBin,
	})
	var ge *errs.Error
	if !errors.As(err, &ge) || ge.Reason != errs.ReasonUpdateChecksumMismatch {
		t.Fatalf("tampered checksum err=%v, want %s", err, errs.ReasonUpdateChecksumMismatch)
	}
	if cur, _ := os.ReadFile(targetBin); string(cur) != sentinelOld {
		t.Fatalf("tampered update modified target executable!")
	}

	// Valid SHA-256 checksum replaces targetBin atomically with the real compiled gty binary.
	serveChecksum.Store(validHash)
	res, err := RunUpdate(context.Background(), UpdateConfig{
		CurrentVersion:    "0.1.0",
		APIBaseURL:        srv.URL,
		AllowInsecureHTTP: true,
		ExecutablePath:    targetBin,
	})
	if err != nil {
		t.Fatalf("valid SHA-256 RunUpdate failed: %v", err)
	}
	if !res.Updated || res.SHA256 != validHash || res.LatestVersion != "v9.9.9" {
		t.Fatalf("unexpected UpdateResult: %+v", res)
	}
	verOut, err := exec.Command(targetBin, "--version").CombinedOutput()
	if err != nil || !strings.Contains(string(verOut), "gty ") {
		t.Fatalf("replaced binary failed --version: err=%v out=%q", err, string(verOut))
	}
}

// ---------------------------------------------------------------------------
// 11. Fail-closed `--bg --zdr` (`ZDR_UNAVAILABLE`) with zero spawned procs
// ---------------------------------------------------------------------------

func TestBinaryV2_BgZDRFailClosed(t *testing.T) {
	env := newV2TestEnv(t, true)

	_, errOut, code := env.run(t, "--bg", "--zdr", "--backend=subscription", "-p", "must fail closed")
	if code == outcome.ExitDone {
		t.Fatal("expected --bg --zdr --backend=subscription to fail closed")
	}
	if !strings.Contains(errOut, string(errs.ReasonZDRUnavailable)) {
		t.Fatalf("expected %s in stderr, got: %q", errs.ReasonZDRUnavailable, errOut)
	}

	// Zero background session state dirs/sockets may be created on ZDR refusal.
	bgDir := filepath.Join(env.xdgState, "gravity", "bg")
	if entries, err := os.ReadDir(bgDir); err == nil && len(entries) > 0 {
		t.Fatalf("expected 0 bg sessions created on ZDR refusal, found %d", len(entries))
	}

	// Direct headless --zdr on subscription must also fail closed with ZDR_UNAVAILABLE.
	_, hErr, hCode := env.run(t, "-p", "must fail closed", "--zdr", "--backend=subscription")
	if hCode == outcome.ExitDone || !strings.Contains(hErr, string(errs.ReasonZDRUnavailable)) {
		t.Fatalf("headless --zdr --backend=subscription exit=%d stderr=%q", hCode, hErr)
	}
}

// ---------------------------------------------------------------------------
// 12. `gty --no-splash` idle single-process check (PERF-3, zero auto-daemon)
// ---------------------------------------------------------------------------

func TestBinaryV2_NoSplashIdleSingleProcess(t *testing.T) {
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Fatalf("python3 required for PTY single-process check: %v", err)
	}
	env := newV2TestEnv(t, true)

	const pyScript = `
import fcntl, json, os, pty, select, signal, struct, subprocess, sys, termios, time

binary, ws, home, xdg_cfg, xdg_state = sys.argv[1:6]
env = {
    "HOME": home,
    "XDG_CONFIG_HOME": xdg_cfg,
    "XDG_STATE_HOME": xdg_state,
    "PATH": os.environ["PATH"],
    "TMPDIR": os.environ.get("TMPDIR", "/tmp"),
    "TERM": "xterm-256color",
    "COLORTERM": "truecolor",
    "GEMINI_API_KEY": "test-fake-key",
}
master, slave = pty.openpty()
fcntl.ioctl(slave, termios.TIOCSWINSZ, struct.pack("HHHH", 32, 100, 0, 0))
proc = subprocess.Popen(
    [binary, "--no-splash"],
    cwd=ws, env=env,
    stdin=slave, stdout=slave, stderr=slave,
    close_fds=True,
)
os.close(slave)

rendered = False
alive_after_idle = False
proc_count = -1
bg_dir_exists = False
try:
    buf = bytearray()
    deadline = time.monotonic() + 8.0
    while time.monotonic() < deadline:
        r, _, _ = select.select([master], [], [], 0.01)
        if r:
            try:
                d = os.read(master, 65536)
            except OSError:
                break
            if not d:
                break
            if b"\x1b]11;?" in d:
                os.write(master, b"\x1b]11;rgb:1a1a/1d1d/2424\x1b\\")
            if b"\x1b[6n" in d:
                os.write(master, b"\x1b[1;1R")
            buf.extend(d)
            if "╭".encode("utf-8") in buf:
                rendered = True
                break
    time.sleep(0.35)
    alive_after_idle = (proc.poll() is None)
    children = subprocess.run(["pgrep", "-P", str(proc.pid)], capture_output=True, text=True)
    child_pids = [x for x in children.stdout.splitlines() if x.strip()]
    proc_count = 1 + len(child_pids)
    bg_dir_exists = os.path.exists(os.path.join(xdg_state, "gravity", "bg"))
finally:
    try:
        proc.terminate()
        proc.wait(timeout=3)
    except Exception:
        try:
            proc.kill()
            proc.wait(timeout=3)
        except Exception:
            pass
    os.close(master)

print(json.dumps({
    "rendered": rendered,
    "alive_after_idle": alive_after_idle,
    "proc_count": proc_count,
    "bg_dir_exists": bg_dir_exists,
}))
`
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, pyBin, "-u", "-c", pyScript,
		env.bin, env.work, env.home, env.xdgConfig, env.xdgState)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("PTY idle single-process check failed: %v\n%s", err, string(out))
	}

	var res struct {
		Rendered       bool `json:"rendered"`
		AliveAfterIdle bool `json:"alive_after_idle"`
		ProcCount      int  `json:"proc_count"`
		BgDirExists    bool `json:"bg_dir_exists"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(out), &res); err != nil {
		t.Fatalf("parse PTY check JSON: %v\nraw: %s", err, string(out))
	}
	if !res.Rendered {
		t.Fatalf("gty --no-splash did not render initial TUI frame")
	}
	if !res.AliveAfterIdle {
		t.Fatalf("gty --no-splash exited prematurely while idle")
	}
	if res.ProcCount != 1 {
		t.Fatalf("PERF-3 violation: idle gty --no-splash spawned extra processes (proc_count=%d, want 1)", res.ProcCount)
	}
	if res.BgDirExists {
		t.Fatalf("PERF-3 violation: idle gty --no-splash created background daemon directory")
	}
}
