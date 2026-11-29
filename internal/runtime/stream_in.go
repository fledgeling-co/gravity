package runtime

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/fledgeling-co/gravity/internal/model"
	"github.com/fledgeling-co/gravity/internal/outcome"
	"github.com/fledgeling-co/gravity/internal/protocol"
)

// Multi-turn `--input-format stream-json` NDJSON stdin driver (CLI-9).
//
// Reads bounded newline-delimited JSON frames from stdin:
//   - {"type":"user","content":"..."}   run a turn preserving stateful History
//   - {"type":"cancel"}                 cancel the currently active turn without closing the session
//
// Emits versioned `protocol.Event` stream-json lines (CLI-6) for every turn
// and handles EOF, malformed frames, and parent cancellation cleanly with zero
// leaked goroutines.

// MaxStreamInputLineBytes caps a single NDJSON stdin frame to prevent OOM on
// unbounded piped input.
const MaxStreamInputLineBytes = 4 << 20 // 4 MiB

var errStreamLineTooLong = errors.New("stream-json input line exceeds limit")

// StreamInputFrame is one NDJSON control or prompt frame read from stdin.
type StreamInputFrame struct {
	Type    string `json:"type"`
	Content string `json:"content,omitempty"`
	ID      string `json:"id,omitempty"`
}

// StreamInputOptions configures RunStreamJSONInput.
type StreamInputOptions struct {
	Schema       *JSONSchema // optional --json-schema enforced on every user turn
	MaxLineBytes int         // <= 0 uses MaxStreamInputLineBytes
}

type parsedStreamMsg struct {
	frame StreamInputFrame
	err   error
	eof   bool
}

// RunStreamJSONInput drives multi-turn headless sessions from NDJSON stdin r
// and writes versioned stream-json events to w (CLI-6, CLI-9). Conversation
// history on l is preserved across user turns; `{"type":"cancel"}` interrupts
// an in-flight turn without terminating the stream.
func RunStreamJSONInput(ctx context.Context, l *Loop, r io.Reader, w io.Writer, opts StreamInputOptions) int {
	if l == nil {
		pw := protocol.NewWriter(w)
		_ = pw.Outcome(0, string(outcome.Error), outcome.ExitError, "loop is nil")
		return outcome.ExitError
	}
	if r == nil {
		return outcome.ExitDone
	}
	maxBytes := opts.MaxLineBytes
	if maxBytes <= 0 {
		maxBytes = MaxStreamInputLineBytes
	}

	pw := protocol.NewWriter(w)
	frames := make(chan parsedStreamMsg, 16)

	var activeMu sync.Mutex
	var activeCancel context.CancelFunc
	var turnCanceled bool
	cancelActive := func() {
		activeMu.Lock()
		fn := activeCancel
		if fn != nil {
			turnCanceled = true
		}
		activeMu.Unlock()
		if fn != nil {
			fn()
		}
	}
	setActiveCancel := func(fn context.CancelFunc) {
		activeMu.Lock()
		activeCancel = fn
		if fn != nil {
			turnCanceled = false
		}
		activeMu.Unlock()
	}
	wasTurnCanceled := func() bool {
		activeMu.Lock()
		defer activeMu.Unlock()
		return turnCanceled
	}

	readerDone := make(chan struct{})
	go func() {
		defer close(readerDone)
		defer close(frames)
		br := bufio.NewReaderSize(r, 64<<10)
		for {
			line, err := readBoundedLine(br, maxBytes)
			if err != nil {
				if errors.Is(err, io.EOF) {
					if strings.TrimSpace(line) != "" {
						dispatchReadLine(ctx, line, frames, cancelActive)
					}
					select {
					case frames <- parsedStreamMsg{eof: true}:
					case <-ctx.Done():
					}
					return
				}
				select {
				case frames <- parsedStreamMsg{err: err}:
				case <-ctx.Done():
					return
				}
				if errors.Is(err, errStreamLineTooLong) {
					continue
				}
				return
			}
			if strings.TrimSpace(line) == "" {
				continue
			}
			if !dispatchReadLine(ctx, line, frames, cancelActive) {
				return
			}
		}
	}()

	turnBase := 0
	exitCode := outcome.ExitDone
	hadFatalErr := false

	for {
		select {
		case <-ctx.Done():
			cancelActive()
			return outcome.ExitError
		case msg, ok := <-frames:
			if !ok || msg.eof {
				<-readerDone
				return exitCode
			}
			if msg.err != nil {
				_ = pw.Outcome(turnBase, string(outcome.Error), outcome.ExitError, msg.err.Error())
				exitCode = outcome.ExitError
				hadFatalErr = true
				continue
			}

			frame := msg.frame
			switch strings.ToLower(strings.TrimSpace(frame.Type)) {
			case "cancel":
				// Already triggered cancelActive() synchronously in reader goroutine;
				// ignore if received while idle.
				continue
			case "user":
				content := strings.TrimSpace(frame.Content)
				if content == "" {
					_ = pw.Outcome(turnBase, string(outcome.Error), outcome.ExitUsage, "stream-json user frame has empty content")
					exitCode = outcome.ExitUsage
					hadFatalErr = true
					continue
				}
				promptText := content
				if opts.Schema != nil {
					promptText = PromptInstruction(opts.Schema) + "\n\n" + content
				}
				// Snapshot the history verbatim (deep copy): compaction or masking in
				// an interrupted turn may shrink or rewrite l.History, so a length
				// comparison alone cannot detect what needs rolling back.
				prevHist := CloneHistory(l.History)
				turnCtx, turnCancel := context.WithCancel(ctx)
				setActiveCancel(turnCancel)
				res, runErr := runLoopStreamJSON(turnCtx, l, promptText, w, turnBase, opts.Schema)
				canceledByFrame := wasTurnCanceled()
				setActiveCancel(nil)
				turnCancel()

				// Roll back interrupted or failed turns that would leave History ending on a
				// RoleUser turn or unanswered FunctionCall so subsequent user frames preserve
				// valid alternating user/model turns.
				if canceledByFrame {
					l.History = prevHist
				} else if (runErr != nil || res.Outcome == outcome.Error) && !historyEndsCleanly(l.History) {
					l.History = prevHist
				}

				if res.Turns > 0 {
					turnBase += res.Turns
				} else {
					turnBase++
				}
				if canceledByFrame {
					if !hadFatalErr {
						exitCode = outcome.ExitError
					}
				} else if runErr != nil {
					exitCode = outcome.ExitError
					hadFatalErr = true
				} else if code := res.Outcome.ExitCode(); code != outcome.ExitDone {
					exitCode = code
					hadFatalErr = true
				} else if !hadFatalErr {
					exitCode = outcome.ExitDone
				}
			default:
				_ = pw.Outcome(turnBase, string(outcome.Error), outcome.ExitUsage,
					fmt.Sprintf("unknown stream-json input frame type %q", frame.Type))
				exitCode = outcome.ExitUsage
				hadFatalErr = true
			}
		}
	}
}

func historyEndsCleanly(h []model.Content) bool {
	if len(h) == 0 {
		return true
	}
	last := h[len(h)-1]
	if last.Role != model.RoleModel {
		return false
	}
	for _, p := range last.Parts {
		if p.FunctionCall != nil {
			return false
		}
	}
	return true
}

func dispatchReadLine(ctx context.Context, line string, out chan<- parsedStreamMsg, cancelActive func()) bool {
	var f StreamInputFrame
	if err := json.Unmarshal([]byte(line), &f); err != nil {
		select {
		case out <- parsedStreamMsg{err: fmt.Errorf("invalid stream-json input frame: %w", err)}:
			return true
		case <-ctx.Done():
			return false
		}
	}
	if strings.EqualFold(strings.TrimSpace(f.Type), "cancel") {
		// Fire cancellation immediately even if the main loop is busy inside l.Run.
		cancelActive()
		return true
	}
	select {
	case out <- parsedStreamMsg{frame: f}:
		return true
	case <-ctx.Done():
		return false
	}
}

// readBoundedLine reads one '\n'-delimited line up to maxBytes without allowing
// unbounded allocations on a malicious single line.
func readBoundedLine(br *bufio.Reader, maxBytes int) (string, error) {
	var b strings.Builder
	for {
		chunk, isPrefix, err := br.ReadLine()
		if len(chunk) > 0 {
			if b.Len()+len(chunk) > maxBytes {
				// Drain remainder of oversized line so stream framing stays aligned.
				for isPrefix && err == nil {
					_, isPrefix, err = br.ReadLine()
				}
				return "", fmt.Errorf("%w (%d bytes)", errStreamLineTooLong, maxBytes)
			}
			b.Write(chunk)
		}
		if err != nil {
			return b.String(), err
		}
		if !isPrefix {
			return b.String(), nil
		}
	}
}

// runLoopStreamJSON runs one turn on l while emitting versioned protocol events
// offset by turnBase, optionally validating the final output against schema.
func runLoopStreamJSON(ctx context.Context, l *Loop, prompt string, w io.Writer, turnBase int, schema *JSONSchema) (Result, error) {
	pw := protocol.NewWriter(w)
	var mu sync.Mutex
	turn := turnBase
	cur := func() int { mu.Lock(); defer mu.Unlock(); return turn }

	l.OnTurnStart = func(t int) {
		mu.Lock()
		turn = turnBase + t
		actual := turn
		mu.Unlock()
		_ = pw.TurnStart(actual)
	}
	l.OnText = func(s string) { _ = pw.ModelDelta(cur(), s) }
	l.OnToolCall = func(c model.FunctionCall) { _ = pw.ToolCall(cur(), c.Name, c.Args) }
	l.OnToolResult = func(c model.FunctionCall, r ToolResult, _ time.Duration) {
		t := cur()
		_ = pw.ToolResult(t, c.Name, !r.IsError, len(r.Output), r.Artifact)
		if r.IsError {
			return
		}
		switch c.Name {
		case "update_plan":
			var items []map[string]any
			if l.Exec != nil && l.Exec.Plan != nil {
				for _, it := range l.Exec.Plan.Snapshot() {
					items = append(items, map[string]any{"id": it.ID, "text": it.Text, "status": string(it.Status)})
				}
			}
			_ = pw.PlanUpdate(t, items)
		case "update_topic":
			title, _ := c.Args["title"].(string)
			summary, _ := c.Args["summary"].(string)
			_ = pw.TopicUpdate(t, title, summary)
		}
	}
	l.OnUsage = func(u model.Usage) {
		dollars, _ := l.usageCost(u)
		_ = pw.Usage(cur(), u.InputTokens, u.CachedInputTokens, u.OutputTokens, u.ThoughtTokens, dollars)
	}

	res, runErr := l.Run(ctx, prompt)
	o, reason := res.Outcome, res.Reason
	if runErr != nil {
		o, reason = outcome.Error, runErr.Error()
		res.Outcome = o
		res.Reason = reason
	} else if schema != nil && (res.Outcome == outcome.Done || res.Outcome == outcome.DoneUnverified) {
		if _, serr := ValidateStructuredOutput(schema, res.Text); serr != nil {
			o, reason = outcome.Error, serr.Error()
			res.Outcome = o
			res.Reason = reason
			runErr = serr
		}
	}
	_ = pw.Outcome(cur(), string(o), o.ExitCode(), reason)
	return res, runErr
}
