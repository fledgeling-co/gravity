package runtime

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/fledgeling-co/gravity/internal/errs"
	"github.com/fledgeling-co/gravity/internal/model"
	"github.com/fledgeling-co/gravity/internal/outcome"
)

// Mid-turn steering and FIFO follow-up prompt queueing (PRD v2 TUI-25).
//
// While a turn is running:
//   - PromptQueue holds follow-up prompts queued by Enter in FIFO order, with
//     edit and cancel operations so the user can revise or drop queued chips
//     before auto-dispatch on turn completion.
//   - SteerController + SteeringTransport inject mid-turn redirections cleanly
//     after the current in-flight tool batch finishes, strictly preserving
//     matched functionCall/functionResponse history (MODEL-2) and the immutable
//     system prefix (CTX-1).

// QueuedPrompt is one pending follow-up prompt in PromptQueue.
type QueuedPrompt struct {
	ID         int
	Text       string
	EnqueuedAt time.Time
}

// PromptQueue is a concurrency-safe FIFO queue of follow-up user prompts
// scheduled to dispatch automatically when the active turn ends (TUI-25).
type PromptQueue struct {
	mu     sync.Mutex
	nextID int
	items  []QueuedPrompt
}

// NewPromptQueue constructs an empty follow-up prompt queue.
func NewPromptQueue() *PromptQueue {
	return &PromptQueue{nextID: 1}
}

// Enqueue appends prompt to the tail of the queue and returns its stable ID.
// Blank or whitespace-only prompts are rejected.
func (q *PromptQueue) Enqueue(prompt string) (int, error) {
	text := strings.TrimSpace(prompt)
	if text == "" {
		return 0, errors.New("cannot queue an empty prompt")
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.nextID <= 0 {
		q.nextID = 1
	}
	id := q.nextID
	q.nextID++
	q.items = append(q.items, QueuedPrompt{
		ID:         id,
		Text:       text,
		EnqueuedAt: time.Now(),
	})
	return id, nil
}

// Pop removes and returns the oldest queued prompt in FIFO order.
func (q *PromptQueue) Pop() (QueuedPrompt, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.items) == 0 {
		return QueuedPrompt{}, false
	}
	head := q.items[0]
	copy(q.items, q.items[1:])
	q.items[len(q.items)-1] = QueuedPrompt{}
	q.items = q.items[:len(q.items)-1]
	return head, true
}

// Peek returns the oldest queued prompt without removing it.
func (q *PromptQueue) Peek() (QueuedPrompt, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.items) == 0 {
		return QueuedPrompt{}, false
	}
	return q.items[0], true
}

// List returns a snapshot of all queued prompts in dispatch order.
func (q *PromptQueue) List() []QueuedPrompt {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.items) == 0 {
		return nil
	}
	out := make([]QueuedPrompt, len(q.items))
	copy(out, q.items)
	return out
}

// Edit replaces the text of the queued prompt identified by id.
func (q *PromptQueue) Edit(id int, newText string) error {
	text := strings.TrimSpace(newText)
	if text == "" {
		return errors.New("queued prompt text cannot be empty")
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	for i := range q.items {
		if q.items[i].ID == id {
			q.items[i].Text = text
			return nil
		}
	}
	return fmt.Errorf("queued prompt %d not found", id)
}

// Cancel removes the queued prompt identified by id, reporting whether it existed.
func (q *PromptQueue) Cancel(id int) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	for i := range q.items {
		if q.items[i].ID == id {
			copy(q.items[i:], q.items[i+1:])
			q.items[len(q.items)-1] = QueuedPrompt{}
			q.items = q.items[:len(q.items)-1]
			return true
		}
	}
	return false
}

// CancelLast removes and returns the most recently queued prompt (used by Esc).
func (q *PromptQueue) CancelLast() (QueuedPrompt, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	n := len(q.items)
	if n == 0 {
		return QueuedPrompt{}, false
	}
	last := q.items[n-1]
	q.items[n-1] = QueuedPrompt{}
	q.items = q.items[:n-1]
	return last, true
}

// Clear drops every queued prompt and returns how many were removed.
func (q *PromptQueue) Clear() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	n := len(q.items)
	q.items = nil
	return n
}

// Len returns the current number of queued prompts.
func (q *PromptQueue) Len() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.items)
}

// SteerController coordinates mid-turn steering injections for an active turn.
type SteerController struct {
	mu      sync.Mutex
	active  bool
	pending []string
}

// NewSteerController constructs an idle SteerController.
func NewSteerController() *SteerController {
	return &SteerController{}
}

// SetActive marks whether a turn is currently running and accepting mid-turn steers.
func (s *SteerController) SetActive(active bool) {
	s.mu.Lock()
	s.active = active
	s.mu.Unlock()
}

// Active reports whether a turn is currently running.
func (s *SteerController) Active() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.active
}

// Steer queues a mid-turn redirection message to be injected after the current
// tool batch completes (TUI-25). Returns an error if msg is blank or no turn is active.
func (s *SteerController) Steer(msg string) error {
	text := strings.TrimSpace(msg)
	if text == "" {
		return errors.New("steering message cannot be empty")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.active {
		return errors.New("no active turn to steer")
	}
	s.pending = append(s.pending, text)
	return nil
}

// Drain atomically removes and returns all pending steering messages in FIFO order.
func (s *SteerController) Drain() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.pending) == 0 {
		return nil
	}
	out := s.pending
	s.pending = nil
	return out
}

// DrainOrDeactivate atomically drains pending steering messages if any exist;
// when none are pending, it marks the controller inactive under the same lock
// so no concurrent Steer call can slip in between turn completion and exit.
func (s *SteerController) DrainOrDeactivate() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.pending) == 0 {
		s.active = false
		return nil
	}
	out := s.pending
	s.pending = nil
	return out
}

// Pending returns how many steering messages are waiting to be injected.
func (s *SteerController) Pending() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.pending)
}

// Reset clears active state and discards any unconsumed steering messages.
func (s *SteerController) Reset() {
	s.mu.Lock()
	s.active = false
	s.pending = nil
	s.mu.Unlock()
}

// FormatSteeringMessage formats one or more user steering messages for user-turn
// injection without modifying the immutable system instruction (CTX-1).
func FormatSteeringMessage(msgs []string) string {
	cleaned := make([]string, 0, len(msgs))
	for _, m := range msgs {
		if t := strings.TrimSpace(m); t != "" {
			cleaned = append(cleaned, t)
		}
	}
	if len(cleaned) == 0 {
		return ""
	}
	return "<user_steering>\n" + strings.Join(cleaned, "\n\n") + "\n</user_steering>"
}

// ValidateToolPairing checks that contents satisfies MODEL-2 tool call/response
// pairing: every RoleModel turn containing FunctionCall parts is immediately
// followed by a RoleUser turn whose leading FunctionResponse parts match every
// call in count, order, name, and (when present) call ID, with no interleaved
// calls/results or orphaned responses.
func ValidateToolPairing(contents []model.Content) error {
	for i := 0; i < len(contents); i++ {
		turn := contents[i]
		var calls []model.FunctionCall
		hasResp := false
		for _, p := range turn.Parts {
			if p.IsCall() {
				calls = append(calls, *p.FunctionCall)
			}
			if p.IsResult() {
				hasResp = true
			}
		}
		if len(calls) > 0 && hasResp {
			return errs.New(errs.ReasonToolCallsInterleaved,
				fmt.Sprintf("turn %d interleaves function calls and responses", i), nil)
		}
		if turn.Role == model.RoleModel {
			if hasResp {
				return errs.New(errs.ReasonToolCallsInterleaved,
					fmt.Sprintf("model turn %d contains function responses", i), nil)
			}
			if len(calls) == 0 {
				continue
			}
			if i+1 >= len(contents) || contents[i+1].Role != model.RoleUser {
				return errs.New(errs.ReasonToolCallsInterleaved,
					fmt.Sprintf("model turn %d has %d unanswered function call(s)", i, len(calls)), nil)
			}
			next := contents[i+1]
			var resps []model.FunctionResponse
			seenNonResult := false
			for _, p := range next.Parts {
				if p.IsCall() {
					return errs.New(errs.ReasonToolCallsInterleaved,
						fmt.Sprintf("user turn %d contains a function call", i+1), nil)
				}
				if p.IsResult() {
					if seenNonResult {
						return errs.New(errs.ReasonToolCallsInterleaved,
							fmt.Sprintf("user turn %d interleaves text before function responses", i+1), nil)
					}
					resps = append(resps, *p.FunctionResponse)
				} else {
					seenNonResult = true
				}
			}
			if len(resps) != len(calls) {
				return errs.New(errs.ReasonToolCallsInterleaved,
					fmt.Sprintf("turn %d issued %d call(s) but turn %d returned %d response(s)", i, len(calls), i+1, len(resps)), nil)
			}
			for j := range calls {
				if resps[j].Name != calls[j].Name {
					return errs.New(errs.ReasonToolCallsInterleaved,
						fmt.Sprintf("turn %d response %d is for %q, expected %q", i+1, j, resps[j].Name, calls[j].Name), nil)
				}
				if calls[j].ID != "" && resps[j].ID != "" && calls[j].ID != resps[j].ID {
					return errs.New(errs.ReasonToolCallsInterleaved,
						fmt.Sprintf("turn %d response %d has id %q, expected %q", i+1, j, resps[j].ID, calls[j].ID), nil)
				}
			}
			i++ // consumed paired user response turn
			continue
		}
		// Standalone user turn (not immediately following a model call turn).
		if len(calls) > 0 || hasResp {
			return errs.New(errs.ReasonToolCallsInterleaved,
				fmt.Sprintf("user turn %d has unexpected function call or orphaned response", i), nil)
		}
	}
	return nil
}

// InjectSteering appends formatted steering messages to the trailing RoleUser
// turn of contents strictly AFTER any FunctionResponse parts, preserving matched
// MODEL-2 call/response pairing and never mutating the caller's slice.
func InjectSteering(contents []model.Content, msgs []string) ([]model.Content, error) {
	formatted := FormatSteeringMessage(msgs)
	if formatted == "" {
		return nil, errors.New("steering message cannot be empty")
	}
	if len(contents) == 0 {
		return nil, errors.New("cannot inject steering into empty conversation")
	}
	if err := ValidateToolPairing(contents); err != nil {
		return nil, err
	}
	lastIdx := len(contents) - 1
	if contents[lastIdx].Role != model.RoleUser {
		return nil, errs.New(errs.ReasonModelPrefillUnsupported,
			"cannot inject steering while trailing turn is a model turn", nil)
	}
	out := CloneHistory(contents)
	out[lastIdx].Parts = append(out[lastIdx].Parts, model.Part{Text: formatted})
	if err := ValidateToolPairing(out); err != nil {
		return nil, err
	}
	return out, nil
}

// SteeringTransport wraps a model.Transport to inject pending mid-turn steering
// messages at the exact boundary after a tool batch finishes (before the next
// model call) while replaying prior injected parts consistently across later
// steps of the same turn so the cached prefix stays byte-stable (CTX-1, MODEL-2).
type SteeringTransport struct {
	Base  model.Transport
	Steer *SteerController

	mu       sync.Mutex
	injected map[int][]model.Part // content turn index -> injected steering parts
	lastLen  int                  // previous req.Contents len; shrink indicates compaction
}

// Stream replays any steering parts already injected into earlier steps of this
// turn, drains newly arrived steering messages into the trailing RoleUser turn
// (strictly after all FunctionResponse parts), and delegates to Base.Stream.
func (t *SteeringTransport) Stream(ctx context.Context, req model.Request) (<-chan model.StreamEvent, error) {
	if t.Base == nil {
		return nil, errors.New("steering transport has nil base transport")
	}
	contents := CloneHistory(req.Contents)

	t.mu.Lock()
	// If compaction shrank req.Contents since the prior step, drop stale
	// pre-compaction indices so old steering parts are never replayed onto a
	// different RoleUser turn.
	if t.lastLen > 0 && len(contents) < t.lastLen {
		t.injected = nil
	}
	for idx, parts := range t.injected {
		if idx >= 0 && idx < len(contents) && contents[idx].Role == model.RoleUser {
			for _, p := range parts {
				if !hasPartText(contents[idx].Parts, p.Text) {
					contents[idx].Parts = append(contents[idx].Parts, p)
				}
			}
		}
	}
	t.lastLen = len(contents)
	t.mu.Unlock()

	if t.Steer != nil {
		if msgs := t.Steer.Drain(); len(msgs) > 0 {
			next, err := InjectSteering(contents, msgs)
			if err != nil {
				return nil, err
			}
			lastIdx := len(next) - 1
			added := next[lastIdx].Parts[len(contents[lastIdx].Parts):]
			t.mu.Lock()
			if t.injected == nil {
				t.injected = map[int][]model.Part{}
			}
			t.injected[lastIdx] = append(t.injected[lastIdx], cloneParts(added)...)
			t.mu.Unlock()
			contents = next
		}
	}
	req.Contents = contents
	return t.Base.Stream(ctx, req)
}

// ApplyToHistory copies any steering parts injected during the turn into
// history so persisted history reflects every message the model saw.
func (t *SteeringTransport) ApplyToHistory(history []model.Content) []model.Content {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.injected) == 0 || len(history) == 0 {
		return history
	}
	out := CloneHistory(history)
	for idx, parts := range t.injected {
		if idx >= 0 && idx < len(out) && out[idx].Role == model.RoleUser {
			for _, p := range parts {
				if !hasPartText(out[idx].Parts, p.Text) {
					out[idx].Parts = append(out[idx].Parts, p)
				}
			}
		}
	}
	return out
}

func hasPartText(parts []model.Part, text string) bool {
	for _, p := range parts {
		if p.Text == text {
			return true
		}
	}
	return false
}

const maxPostTurnSteerHops = 8

// RunWithSteer executes a loop turn with live mid-turn steering support (TUI-25).
// Steering messages submitted while tools are executing are injected immediately
// after that tool batch completes via SteeringTransport; steering messages that
// arrive during a final text-only reply trigger an immediate continuation step
// on the same loop before returning.
func RunWithSteer(ctx context.Context, l *Loop, prompt string, steer *SteerController) (Result, error) {
	if l == nil {
		return Result{}, errors.New("nil loop")
	}
	if steer == nil {
		return l.Run(ctx, prompt)
	}
	// base is the account transport the steering wrapper delegates to. A
	// failover inside l.Run (AUTH-11) replaces l.Transport with the next
	// account's transport; that replacement must survive the steer hops and the
	// final restore rather than being clobbered back to the exhausted account.
	base := l.Transport
	st := &SteeringTransport{Base: base, Steer: steer}
	l.Transport = st
	steer.SetActive(true)
	defer func() {
		// Reset drops any unconsumed steering messages on cancel/error so stale
		// redirections never leak into a subsequent unrelated turn.
		steer.Reset()
		l.Transport = base
	}()
	adoptFailover := func(wrapper *SteeringTransport) {
		if l.Transport != model.Transport(wrapper) && l.Transport != nil {
			base = unwrapSteering(l.Transport)
		}
	}

	res, err := l.Run(ctx, prompt)
	adoptFailover(st)
	l.History = st.ApplyToHistory(l.History)
	if err != nil || res.Err != nil || ctx.Err() != nil || !steerContinuable(res) {
		return res, err
	}

	// If the user steered while the final text reply was streaming (no subsequent
	// tool call occurred to trigger SteeringTransport), dispatch the pending steer
	// as an immediate continuation step before finishing the turn. Each l.Run
	// reports only its own usage (Run resets the accumulator), so the hops sum
	// exactly once.
	totalUsage := res.Usage
	totalTurns := res.Turns
	for hops := 0; hops < maxPostTurnSteerHops && ctx.Err() == nil; hops++ {
		msgs := steer.DrainOrDeactivate()
		if len(msgs) == 0 {
			break
		}
		hopTransport := &SteeringTransport{Base: base, Steer: steer}
		l.Transport = hopTransport
		nextRes, nextErr := l.Run(ctx, FormatSteeringMessage(msgs))
		adoptFailover(hopTransport)
		l.History = hopTransport.ApplyToHistory(l.History)
		totalUsage = totalUsage.Add(nextRes.Usage)
		totalTurns += nextRes.Turns
		nextRes.Usage = totalUsage
		nextRes.Turns = totalTurns
		res, err = nextRes, nextErr
		// A terminal outcome (needs approval, budget, blocked, stalled, error)
		// ends the turn: re-entering Run would discard it and reset the budget.
		if err != nil || res.Err != nil || !steerContinuable(res) {
			break
		}
	}
	return res, err
}

// steerContinuable reports whether a run finished cleanly enough for a pending
// steer to continue it: only a done (verified or not) outcome may continue.
func steerContinuable(res Result) bool {
	return res.Outcome == outcome.Done || res.Outcome == outcome.DoneUnverified
}

// unwrapSteering returns the account transport beneath any steering wrappers.
func unwrapSteering(t model.Transport) model.Transport {
	for {
		st, ok := t.(*SteeringTransport)
		if !ok || st.Base == nil {
			return t
		}
		t = st.Base
	}
}
