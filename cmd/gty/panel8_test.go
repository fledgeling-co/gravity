package main

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fledgeling-co/gravity/internal/model"
	"github.com/fledgeling-co/gravity/internal/outcome"
	"github.com/fledgeling-co/gravity/internal/runtime"
	"github.com/fledgeling-co/gravity/internal/session"
	"github.com/fledgeling-co/gravity/internal/tui"
	"github.com/fledgeling-co/gravity/internal/workspace"
)

// Panel #8: CLI accepts both --flag=val and --flag val forms, and fails fast
// with ExitUsage on missing flag values, unknown flags, or invalid backends.
func TestBinary_Panel8FlagParsing(t *testing.T) {
	fake := fakeTextModel(t, "SPACE_FLAG_OK")
	stdout, stderr, code := runGty(t, fake.URL,
		"--output-format", "json",
		"--permission", "auto",
		"--backend", "api-key",
		"--model", "gemini-test",
		"-p", "hello",
	)
	if code != 0 {
		t.Fatalf("space-separated flags exit=%d want 0\nstdout: %s\nstderr: %s", code, stdout, stderr)
	}
	var got struct {
		Outcome string `json:"outcome"`
		Text    string `json:"text"`
	}
	if err := json.Unmarshal([]byte(stdout), &got); err != nil || got.Outcome != "done" || got.Text != "SPACE_FLAG_OK" {
		t.Fatalf("space-separated JSON result = %+v (raw %q, err %v)", got, stdout, err)
	}

	// Missing value for -p, --permission, --backend, --model -> ExitUsage (2).
	for _, args := range [][]string{
		{"-p"},
		{"--permission"},
		{"--backend"},
		{"--model"},
		{"-p", "hi", "--not-a-real-flag"},
		{"-p", "hi", "--backend", "bogus"},
		{"-p", "hi", "--permission", "bogus"},
	} {
		_, _, c := runGty(t, "", args...)
		if c != outcome.ExitUsage {
			t.Errorf("args %v -> exit %d, want %d (ExitUsage)", args, c, outcome.ExitUsage)
		}
	}

	// Bare "version" after a subcommand must not trigger top-level version output.
	out, _, _ := runGty(t, "", "sessions", "show", "version")
	if strings.HasPrefix(strings.TrimSpace(out), "gty ") {
		t.Fatalf("positional 'version' hijacked subcommand: stdout=%q", out)
	}
}

// Panel #8: tuiConvo.rewind preserves file permissions and persists truncated
// history; tuiConvo.compact shifts marks and persists; setSession closes prior session.
func TestTuiConvoRewindPermissionsCompactMarksAndSessionClose(t *testing.T) {
	wsDir := t.TempDir()
	script := filepath.Join(wsDir, "run.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\necho v1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	c := newTuiConvo(wsDir)
	sessRoot := t.TempDir()
	s1, err := session.Create(sessRoot, "s1")
	if err != nil {
		t.Fatal(err)
	}
	s2, err := session.Create(sessRoot, "s2")
	if err != nil {
		t.Fatal(err)
	}
	c.setSession(s1)
	c.setSession(s2) // must close s1 so s1's flock is released
	defer c.closeSession()

	// Verify s1's flock was released by opening s1 writable.
	s1Reopen, err := session.Open(sessRoot, "s1")
	if err != nil {
		t.Fatalf("reopen s1 after replacement: %v", err)
	}
	if s1Reopen.ReadOnly {
		t.Fatal("s1 remained locked after setSession(s2) replaced it")
	}
	s1Reopen.Close()

	// Turn 1: edit run.sh and commit history.
	_, eh, turn := c.begin()
	eh.Record("run.sh", turn, []byte("#!/bin/sh\necho v1\n"), true)
	if err := os.WriteFile(script, []byte("#!/bin/sh\necho v2\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	eh.NoteWrite("run.sh", []byte("#!/bin/sh\necho v2\n"))
	c.commit([]model.Content{
		{Role: model.RoleUser, Parts: []model.Part{{Text: "edit script"}}},
		{Role: model.RoleModel, Parts: []model.Part{{Text: "edited"}}},
	})

	// Rewind turn 1: content restored, 0755 executable bit preserved, history.json updated.
	if _, err := c.rewind(); err != nil {
		t.Fatalf("rewind: %v", err)
	}
	gotBytes, _ := os.ReadFile(script)
	if string(gotBytes) != "#!/bin/sh\necho v1\n" {
		t.Fatalf("rewound content = %q, want v1", gotBytes)
	}
	fi, err := os.Stat(script)
	if err != nil || fi.Mode().Perm() != 0o755 {
		t.Fatalf("rewound file mode = %o (err=%v), want 0755", fi.Mode().Perm(), err)
	}
	hb, ok := session.HistoryBytes(sessRoot, "s2")
	if !ok || strings.TrimSpace(string(hb)) != "[]" {
		t.Fatalf("history.json after rewind = %q (ok=%v), want []", hb, ok)
	}

	// Build a multi-turn conversation, compact it, verify marks remain valid and
	// a subsequent rewind succeeds without panic or stale out-of-bounds mark.
	var hist []model.Content
	for i := 0; i < 6; i++ {
		c.begin()
		hist = append(hist,
			model.Content{Role: model.RoleUser, Parts: []model.Part{{Text: strings.Repeat("u", 40)}}},
			model.Content{Role: model.RoleModel, Parts: []model.Part{{Text: strings.Repeat("m", 40)}}},
		)
		c.commit(append([]model.Content{}, hist...))
	}
	note := c.compact()
	if !strings.Contains(note, "compacted:") {
		t.Fatalf("compact() = %q, want compacted note", note)
	}
	for i, m := range c.marks {
		if m < 0 || m > len(c.history) {
			t.Fatalf("mark[%d] = %d out of bounds for compacted len %d", i, m, len(c.history))
		}
	}
	if _, err := c.rewind(); err != nil {
		t.Fatalf("rewind after compact failed: %v", err)
	}
}

// Panel #8: turnTracker.diff deletes its pending snapshot even on tool error.
func TestTurnTrackerDiffDeletesPendingOnError(t *testing.T) {
	wsDir := t.TempDir()
	ws, err := workspace.New(wsDir)
	if err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(wsDir, "f.txt"), []byte("hello\n"), 0o644)
	tr := &turnTracker{ws: ws, before: map[string]string{}, pending: map[string]string{}}
	call := model.FunctionCall{Name: "edit", Args: map[string]any{"path": "f.txt"}}
	tr.snapshot(call)
	if len(tr.pending) != 1 {
		t.Fatalf("expected 1 pending entry, got %d", len(tr.pending))
	}
	_ = tr.diff(call, runtime.ToolResult{Output: "failed", IsError: true})
	if len(tr.pending) != 0 {
		t.Fatalf("expected pending entry cleaned up on error, still have %d", len(tr.pending))
	}
}

type staticTransport struct {
	reply model.StreamEvent
}

func (s staticTransport) Stream(ctx context.Context, _ model.Request) (<-chan model.StreamEvent, error) {
	ch := make(chan model.StreamEvent, 1)
	ch <- s.reply
	close(ch)
	return ch, nil
}

// Panel #8: cancelling a TUI turn while blocked in l.Approve unblocks cleanly
// and closes the session event channel (no goroutine leak).
func TestTuiRunnerCancelDuringApprovalNoLeak(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	wsDir := t.TempDir()
	convo := newTuiConvo(wsDir)
	defer convo.closeSession()

	tr := staticTransport{reply: model.StreamEvent{
		Parts: []model.Part{{
			FunctionCall: &model.FunctionCall{
				Name: "write_to_file",
				Args: map[string]any{"path": "out.txt", "content": "hi"},
			},
			ThoughtSignature: "sig",
		}},
		FinishReason: "STOP",
	}}
	runner := tuiRunner(wsDir, func(string, bool) (model.Transport, error) { return tr, nil }, &runtime.Environment{}, nil, tuiSettings{
		mode:  func() string { return string(runtime.ModeAsk) },
		model: func() string { return "gemini-test" },
		think: func() string { return "" },
	}, convo)

	rctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch := runner(rctx, "write a file")

	deadline := time.After(5 * time.Second)
	gotApproval := false
	for !gotApproval {
		select {
		case ev, ok := <-ch:
			if !ok {
				t.Fatal("channel closed before EvApproval arrived")
			}
			if _, isApp := ev.(tui.EvApproval); isApp {
				gotApproval = true
				cancel() // cancel WITHOUT replying on ev.Reply
			}
		case <-deadline:
			t.Fatal("timed out waiting for EvApproval")
		}
	}

	// The channel must now drain and close promptly (goroutine exited).
	closeDeadline := time.After(5 * time.Second)
	for {
		select {
		case _, ok := <-ch:
			if !ok {
				return // success: runner goroutine exited cleanly
			}
		case <-closeDeadline:
			t.Fatal("tuiRunner leaked goroutine after context cancel during approval")
		}
	}
}

// Panel #8: real binary `gty acp` and `gty --screen-reader` retain conversation
// history across turns within a session.
func TestBinary_StatefulACPAndScreenReader(t *testing.T) {
	var mu sync.Mutex
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(b))
		callNo := len(bodies)
		mu.Unlock()
		reply := "ACK_1"
		if strings.Contains(string(b), "CODEWORD_42") && callNo >= 2 {
			reply = "RECALLED_CODEWORD_42"
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(`data: {"candidates":[{"content":{"role":"model","parts":[{"text":"` + reply + `"}]},"finishReason":"STOP"}]}` + "\n\n"))
	}))
	defer srv.Close()

	bin := gtyBinary(t)
	newEnv := func() (string, []string) {
		home := t.TempDir()
		work := t.TempDir()
		_ = exec.Command("git", "-C", work, "init", "-q").Run()
		return work, []string{
			"HOME=" + home,
			"XDG_CONFIG_HOME=" + filepath.Join(home, ".config"),
			"XDG_STATE_HOME=" + filepath.Join(home, ".state"),
			"PATH=" + os.Getenv("PATH"),
			"GEMINI_API_KEY=test-key",
			"GRAVITY_MODEL_DEFAULT=gemini-test",
			"GRAVITY_API_HOST=" + srv.URL,
		}
	}

	// 1. Stateful multi-turn `gty acp`.
	work, env := newEnv()
	cmd := exec.Command(bin, "acp", "--backend", "api-key", "--permission", "auto")
	cmd.Dir = work
	cmd.Env = env
	in, _ := cmd.StdinPipe()
	out, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	sc := bufio.NewScanner(out)
	send := func(v any) {
		b, _ := json.Marshal(v)
		_, _ = in.Write(append(b, '\n'))
	}
	recv := func() map[string]any {
		t.Helper()
		if !sc.Scan() {
			t.Fatal("unexpected EOF from gty acp")
		}
		var m map[string]any
		if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
			t.Fatalf("bad JSON %q: %v", sc.Text(), err)
		}
		return m
	}

	send(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": map[string]any{"protocolVersion": 1}})
	_ = recv()
	send(map[string]any{"jsonrpc": "2.0", "id": 2, "method": "session/new", "params": map[string]any{"cwd": work}})
	sid := recv()["result"].(map[string]any)["sessionId"].(string)

	send(map[string]any{"jsonrpc": "2.0", "id": 3, "method": "session/prompt", "params": map[string]any{
		"sessionId": sid, "prompt": []map[string]any{{"type": "text", "text": "remember CODEWORD_42"}},
	}})
	for {
		m := recv()
		if m["id"] != nil {
			break
		}
	}
	send(map[string]any{"jsonrpc": "2.0", "id": 4, "method": "session/prompt", "params": map[string]any{
		"sessionId": sid, "prompt": []map[string]any{{"type": "text", "text": "what was the codeword?"}},
	}})
	recalled := false
	for {
		m := recv()
		if m["method"] == "session/update" {
			if raw, _ := json.Marshal(m); strings.Contains(string(raw), "RECALLED_CODEWORD_42") {
				recalled = true
			}
		}
		if m["id"] != nil {
			break
		}
	}
	_ = in.Close()
	_ = cmd.Wait()
	if !recalled {
		t.Fatal("gty acp turn 2 did not receive turn 1 history (CODEWORD_42 not recalled)")
	}

	// 2. Stateful multi-turn `gty --screen-reader` + /quit exit.
	mu.Lock()
	bodies = nil
	mu.Unlock()
	work2, env2 := newEnv()
	srCmd := exec.Command(bin, "--screen-reader", "--backend", "api-key", "--permission", "auto")
	srCmd.Dir = work2
	srCmd.Env = env2
	srCmd.Stdin = strings.NewReader("remember CODEWORD_42\nwhat was the codeword?\n/quit\n")
	srOut, err := srCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("--screen-reader failed: %v\n%s", err, srOut)
	}
	if !strings.Contains(string(srOut), "RECALLED_CODEWORD_42") {
		t.Fatalf("--screen-reader turn 2 did not recall CODEWORD_42:\n%s", srOut)
	}
}
