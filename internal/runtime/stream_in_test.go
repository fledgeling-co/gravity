package runtime

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fledgeling-co/gravity/internal/errs"
	"github.com/fledgeling-co/gravity/internal/model"
	"github.com/fledgeling-co/gravity/internal/model/modeltest"
	"github.com/fledgeling-co/gravity/internal/outcome"
	"github.com/fledgeling-co/gravity/internal/protocol"
)

func parseStreamEvents(t *testing.T, raw string) []protocol.Event {
	t.Helper()
	var events []protocol.Event
	for _, ln := range strings.Split(strings.TrimSpace(raw), "\n") {
		if strings.TrimSpace(ln) == "" {
			continue
		}
		var ev protocol.Event
		if err := json.Unmarshal([]byte(ln), &ev); err != nil {
			t.Fatalf("invalid stream-json line %q: %v", ln, err)
		}
		if ev.Schema != protocol.SchemaVersion {
			t.Errorf("event schema = %d, want %d (line %q)", ev.Schema, protocol.SchemaVersion, ln)
		}
		events = append(events, ev)
	}
	return events
}

func TestRunStreamJSONInputMultiTurnPreservesHistory(t *testing.T) {
	script := &modeltest.Scripted{
		Turns: []modeltest.Turn{
			modeltest.Text("first answer"),
			modeltest.Text("second answer remembering first"),
		},
	}
	l, _ := newLoop(t, nil)
	l.Transport = script

	in := strings.Join([]string{
		`{"type":"user","content":"remember alpha"}`,
		``,
		`{"type":"user","content":"what did I say?"}`,
	}, "\n") + "\n"

	var out bytes.Buffer
	code := RunStreamJSONInput(context.Background(), l, strings.NewReader(in), &out, StreamInputOptions{})
	if code != outcome.ExitDone {
		t.Fatalf("exit=%d, want 0\noutput:\n%s", code, out.String())
	}

	if len(script.Seen) != 2 {
		t.Fatalf("model calls = %d, want 2", len(script.Seen))
	}
	// Turn 2's request must carry turn 1's user + model messages plus turn 2's user message.
	if len(script.Seen[1].Contents) < 3 {
		t.Fatalf("turn 2 did not inherit history: len(Contents)=%d", len(script.Seen[1].Contents))
	}
	var sawAlpha bool
	for _, c := range script.Seen[1].Contents {
		for _, p := range c.Parts {
			if strings.Contains(p.Text, "remember alpha") {
				sawAlpha = true
			}
		}
	}
	if !sawAlpha {
		t.Error("turn 2 request missing turn 1 prompt from stateful History")
	}

	events := parseStreamEvents(t, out.String())
	var turnStarts []int
	var outcomes []protocol.Event
	for _, ev := range events {
		switch ev.Type {
		case protocol.TurnStart:
			turnStarts = append(turnStarts, ev.Turn)
		case protocol.Outcome:
			outcomes = append(outcomes, ev)
		}
	}
	if len(turnStarts) != 2 || turnStarts[0] != 1 || turnStarts[1] != 2 {
		t.Errorf("turn_start turns = %v, want [1 2]", turnStarts)
	}
	if len(outcomes) != 2 {
		t.Fatalf("outcomes = %d, want 2", len(outcomes))
	}
}

// cancelableTransport blocks on the first call until ctx is cancelled, then
// serves a normal reply on subsequent calls.
type cancelableTransport struct {
	mu      sync.Mutex
	calls   int
	started chan struct{}
}

func (c *cancelableTransport) Stream(ctx context.Context, _ model.Request) (<-chan model.StreamEvent, error) {
	c.mu.Lock()
	c.calls++
	n := c.calls
	c.mu.Unlock()

	out := make(chan model.StreamEvent, 1)
	if n == 1 {
		close(c.started)
		go func() {
			defer close(out)
			<-ctx.Done()
			out <- model.StreamEvent{Err: ctx.Err()}
		}()
		return out, nil
	}
	go func() {
		defer close(out)
		out <- model.StreamEvent{
			Parts:        []model.Part{{Text: "recovered reply"}},
			FinishReason: "STOP",
		}
	}()
	return out, nil
}

func TestRunStreamJSONInputMidTurnCancelAndContinue(t *testing.T) {
	tr := &cancelableTransport{started: make(chan struct{})}
	l, _ := newLoop(t, nil)
	l.Transport = tr

	pr, pw := io.Pipe()
	var outBuf bytes.Buffer
	done := make(chan int, 1)

	go func() {
		done <- RunStreamJSONInput(context.Background(), l, pr, &outBuf, StreamInputOptions{})
	}()

	// Turn 1 starts and blocks inside transport.
	if _, err := io.WriteString(pw, `{"type":"user","content":"long task"}`+"\n"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-tr.started:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for turn 1 to start")
	}

	// Send cancel frame mid-turn, then follow up with a second user turn and EOF.
	if _, err := io.WriteString(pw, `{"type":"cancel"}`+"\n"); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(pw, `{"type":"user","content":"quick follow-up"}`+"\n"); err != nil {
		t.Fatal(err)
	}
	_ = pw.Close()

	var code int
	select {
	case code = <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for RunStreamJSONInput to finish")
	}
	if code != outcome.ExitDone {
		t.Fatalf("exit=%d, want 0 after cancel+recovery\noutput:\n%s", code, outBuf.String())
	}

	// History should contain cleanly alternating user/model entries from turn 2 (unanswered turn 1 rolled back).
	if len(l.History) != 2 || l.History[0].Role != model.RoleUser || l.History[1].Role != model.RoleModel {
		t.Errorf("unexpected post-cancel history roles: len=%d history=%+v", len(l.History), l.History)
	}

	events := parseStreamEvents(t, outBuf.String())
	var outcomes []string
	for _, ev := range events {
		if ev.Type == protocol.Outcome {
			s, _ := ev.Data["outcome"].(string)
			outcomes = append(outcomes, s)
		}
	}
	if len(outcomes) != 2 || outcomes[0] != "error" || outcomes[1] != "done" {
		t.Errorf("outcomes = %v, want [error done]", outcomes)
	}
}

// multiStepCancelTransport executes a tool call on step 1, then blocks on step 2
// until ctx cancels, then serves a normal reply on step 3.
type multiStepCancelTransport struct {
	mu           sync.Mutex
	calls        int
	step2Started chan struct{}
	seen         []model.Request
}

func (m *multiStepCancelTransport) Stream(ctx context.Context, req model.Request) (<-chan model.StreamEvent, error) {
	m.mu.Lock()
	m.calls++
	n := m.calls
	m.seen = append(m.seen, req)
	m.mu.Unlock()

	out := make(chan model.StreamEvent, 1)
	switch n {
	case 1:
		go func() {
			defer close(out)
			out <- model.StreamEvent{
				Parts: []model.Part{{
					FunctionCall:     &model.FunctionCall{Name: "view_file", Args: map[string]any{"path": "note.txt"}},
					ThoughtSignature: "sig-view",
				}},
			}
		}()
	case 2:
		close(m.step2Started)
		go func() {
			defer close(out)
			<-ctx.Done()
			out <- model.StreamEvent{Err: ctx.Err()}
		}()
	default:
		go func() {
			defer close(out)
			out <- model.StreamEvent{
				Parts:        []model.Part{{Text: "turn 2 clean"}},
				FinishReason: "STOP",
			}
		}()
	}
	return out, nil
}

func TestRunStreamJSONInputMultiStepCancelRollsBackToolTurn(t *testing.T) {
	tr := &multiStepCancelTransport{step2Started: make(chan struct{})}
	l, dir := newLoop(t, nil)
	if err := os.WriteFile(filepath.Join(dir, "note.txt"), []byte("hello\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	l.Transport = tr

	pr, pw := io.Pipe()
	var outBuf bytes.Buffer
	done := make(chan int, 1)

	go func() {
		done <- RunStreamJSONInput(context.Background(), l, pr, &outBuf, StreamInputOptions{})
	}()

	if _, err := io.WriteString(pw, `{"type":"user","content":"inspect note.txt"}`+"\n"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-tr.step2Started:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for step 2 after tool call")
	}

	// Cancel on step 2 (after [User, Model(FunctionCall), User(FunctionResponse)] was appended).
	if _, err := io.WriteString(pw, `{"type":"cancel"}`+"\n"); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(pw, `{"type":"user","content":"fresh turn"}`+"\n"); err != nil {
		t.Fatal(err)
	}
	_ = pw.Close()

	var code int
	select {
	case code = <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for RunStreamJSONInput to finish")
	}
	if code != outcome.ExitDone {
		t.Fatalf("exit=%d, want 0 after multi-step cancel + recovery\noutput:\n%s", code, outBuf.String())
	}

	// Turn 2's request (call #3) must start with a single clean RoleUser message (no dangling RoleUser from turn 1).
	tr.mu.Lock()
	seen := append([]model.Request(nil), tr.seen...)
	tr.mu.Unlock()
	if len(seen) != 3 {
		t.Fatalf("expected 3 model calls, got %d", len(seen))
	}
	if len(seen[2].Contents) != 1 || seen[2].Contents[0].Role != model.RoleUser {
		t.Errorf("turn 2 saw broken history after multi-step cancel: %+v", seen[2].Contents)
	}
	if len(l.History) != 2 || l.History[0].Role != model.RoleUser || l.History[1].Role != model.RoleModel {
		t.Errorf("post-recovery History must be alternating [user, model], got len=%d: %+v", len(l.History), l.History)
	}
}

func TestRunStreamJSONInputWithSchemaValidation(t *testing.T) {
	schema, err := LoadJSONSchema(`{"type":"object","required":["n"],"properties":{"n":{"type":"integer"}}}`)
	if err != nil {
		t.Fatal(err)
	}
	l, _ := newLoop(t, []modeltest.Turn{
		modeltest.Text(`{"n":7}`),
		modeltest.Text(`{"n":"wrong"}`),
	})
	in := `{"type":"user","content":"turn1"}` + "\n" + `{"type":"user","content":"turn2"}` + "\n"
	var out bytes.Buffer
	code := RunStreamJSONInput(context.Background(), l, strings.NewReader(in), &out, StreamInputOptions{Schema: schema})
	if code != outcome.ExitError {
		t.Fatalf("exit=%d, want %d\n%s", code, outcome.ExitError, out.String())
	}
	if !strings.Contains(out.String(), string(errs.ReasonJSONSchemaMismatch)) {
		t.Errorf("expected JSON_SCHEMA_MISMATCH in stream output:\n%s", out.String())
	}
}

func TestRunStreamJSONInputAdversarialFramesAndLimits(t *testing.T) {
	t.Run("malformed, unknown, empty, and oversized frames emit error outcomes without crashing", func(t *testing.T) {
		l, _ := newLoop(t, []modeltest.Turn{modeltest.Text("still alive")})
		oversized := `{"type":"user","content":"` + strings.Repeat("x", 256) + `"}`
		in := strings.Join([]string{
			`not-json`,
			`{"type":"bogus"}`,
			`{"type":"user","content":"   "}`,
			oversized,
			`{"type":"user","content":"valid"}`,
		}, "\n") + "\n"

		var out bytes.Buffer
		code := RunStreamJSONInput(context.Background(), l, strings.NewReader(in), &out, StreamInputOptions{MaxLineBytes: 128})
		if code == outcome.ExitDone {
			t.Fatalf("expected non-zero exit code when stream contained invalid frames; got 0\n%s", out.String())
		}
		events := parseStreamEvents(t, out.String())
		var sawValidDelta, sawOversizeErr bool
		for _, ev := range events {
			if ev.Type == protocol.ModelDelta {
				if txt, _ := ev.Data["text"].(string); strings.Contains(txt, "still alive") {
					sawValidDelta = true
				}
			}
			if ev.Type == protocol.Outcome {
				if reason, _ := ev.Data["reason"].(string); strings.Contains(reason, "exceeds limit") {
					sawOversizeErr = true
				}
			}
		}
		if !sawOversizeErr {
			t.Errorf("expected oversized line error outcome:\n%s", out.String())
		}
		if !sawValidDelta {
			t.Errorf("expected stream framing to recover and execute subsequent valid frame:\n%s", out.String())
		}
	})

	t.Run("empty EOF exits 0 and nil loop exits error", func(t *testing.T) {
		l, _ := newLoop(t, nil)
		var out bytes.Buffer
		if code := RunStreamJSONInput(context.Background(), l, strings.NewReader(""), &out, StreamInputOptions{}); code != outcome.ExitDone {
			t.Errorf("empty EOF exit=%d, want 0", code)
		}
		if code := RunStreamJSONInput(context.Background(), nil, strings.NewReader(""), &out, StreamInputOptions{}); code != outcome.ExitError {
			t.Errorf("nil loop exit=%d, want %d", code, outcome.ExitError)
		}
	})

	t.Run("parent context cancel exits cleanly", func(t *testing.T) {
		l, _ := newLoop(t, nil)
		pr, pw := io.Pipe()
		defer pw.Close()
		ctx, cancel := context.WithCancel(context.Background())
		var out bytes.Buffer
		done := make(chan int, 1)
		go func() {
			done <- RunStreamJSONInput(ctx, l, pr, &out, StreamInputOptions{})
		}()
		cancel()
		select {
		case code := <-done:
			if code != outcome.ExitError {
				t.Errorf("parent cancel exit=%d, want %d", code, outcome.ExitError)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("RunStreamJSONInput did not exit on parent context cancel")
		}
	})
}
