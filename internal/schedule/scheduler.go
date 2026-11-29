package schedule

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fledgeling-co/gravity/internal/errs"
	"github.com/fledgeling-co/gravity/internal/redact"
)

// DefaultMaxIterations matches the `schedule.max_iterations` config default.
const DefaultMaxIterations = 10

// RunResult is returned by a Runner after executing one scheduled turn.
type RunResult struct {
	Output  string
	CostUSD float64
}

// Runner executes one iteration of a scheduled task prompt.
type Runner func(ctx context.Context, task Task) (RunResult, error)

// Options configures a Scheduler.
type Options struct {
	// SessionDir enables crash-safe 0600 persistence at <SessionDir>/schedules.json.
	SessionDir string
	// MaxIterations is the hard ceiling on iterations per task (from
	// schedule.max_iterations; defaults to DefaultMaxIterations).
	MaxIterations int
	// DefaultMaxSpendUSD sets a default cumulative USD spend cap per task
	// (0 means unlimited unless specified on AddOptions). When > 0, individual
	// tasks may lower this cap but never exceed it.
	DefaultMaxSpendUSD float64
	// Runner executes each firing iteration. When nil, tasks are stored and
	// managed without spawning background goroutines.
	Runner Runner
	// Redactor scrubs secrets from prompts, outputs, and errors before logging
	// or persisting to disk (SEC-2).
	Redactor *redact.Redactor
	// Clock supplies the current time (defaults to time.Now).
	Clock func() time.Time
	// OnEvent is optionally notified (outside lock) after each run iteration.
	OnEvent func(task Task, rec RunRecord)
}

// AddOptions describes a new scheduled task to register.
type AddOptions struct {
	Spec          string
	Prompt        string
	MaxIterations int
	MaxSpendUSD   float64
}

// Scheduler manages bounded recurring tasks with crash-safe 0600 persistence,
// iteration and spend caps, and leak-free shutdown under -race.
type Scheduler struct {
	storeFile          string
	maxIterations      int
	defaultMaxSpendUSD float64
	runner             Runner
	redactor           *redact.Redactor
	clock              func() time.Time
	onEvent            func(task Task, rec RunRecord)

	ctx    context.Context
	cancel context.CancelFunc
	wake   chan struct{}
	wg     sync.WaitGroup

	mu          sync.Mutex
	tasks       map[string]*Task
	specs       map[string]Spec
	inFlight    map[string]context.CancelFunc
	nextID      int
	loopStarted bool
	closed      bool
}

// New creates a Scheduler, loading any persisted tasks from SessionDir.
// No background goroutine is started unless an active task exists and Runner
// is non-nil (PERF-3).
func New(opts Options) (*Scheduler, error) {
	maxIter := opts.MaxIterations
	if maxIter <= 0 {
		maxIter = DefaultMaxIterations
	}
	if opts.DefaultMaxSpendUSD < 0 || math.IsNaN(opts.DefaultMaxSpendUSD) || math.IsInf(opts.DefaultMaxSpendUSD, 0) {
		return nil, fmt.Errorf("default max spend USD must be non-negative and finite")
	}
	red := opts.Redactor
	if red == nil {
		red = redact.New()
	}
	clk := opts.Clock
	if clk == nil {
		clk = time.Now
	}

	sf := storePath(opts.SessionDir)
	st, err := loadPersistedStore(sf)
	if err != nil {
		return nil, err
	}

	ctx, cancel := context.WithCancel(context.Background())
	s := &Scheduler{
		storeFile:          sf,
		maxIterations:      maxIter,
		defaultMaxSpendUSD: opts.DefaultMaxSpendUSD,
		runner:             opts.Runner,
		redactor:           red,
		clock:              clk,
		onEvent:            opts.OnEvent,
		ctx:                ctx,
		cancel:             cancel,
		wake:               make(chan struct{}, 1),
		tasks:              make(map[string]*Task, len(st.Tasks)),
		specs:              make(map[string]Spec, len(st.Tasks)),
		inFlight:           make(map[string]context.CancelFunc),
		nextID:             st.NextID,
	}

	hasActive := false
	now := s.clock()
	for _, loaded := range st.Tasks {
		t := cloneTask(loaded)
		t.ID = strings.TrimSpace(t.ID)
		if t.ID == "" {
			continue // ignore corrupted nameless task entries
		}
		sp, perr := ParseSpec(t.Spec)
		if perr != nil {
			t.Status = StatusFailed
			t.LastError = s.redactor.Redact(perr.Error())
		} else {
			s.specs[t.ID] = sp
		}
		if !isKnownStatus(t.Status) {
			t.Status = StatusFailed
			t.LastError = "unknown status in schedule store"
		}
		// Sanitize persisted counters/spend so a tampered schedules.json cannot
		// inflate iteration or spend caps (fail closed on corrupt values).
		if t.Iterations < 0 {
			t.Iterations = 0
			t.Status = StatusFailed
			t.LastError = "corrupted negative iteration count in schedule store"
		}
		if math.IsNaN(t.SpendUSD) || math.IsInf(t.SpendUSD, 0) || t.SpendUSD < 0 {
			t.SpendUSD = 0
			t.Status = StatusFailed
			t.LastError = "corrupted spend_usd in schedule store"
		}
		if math.IsNaN(t.MaxSpendUSD) || math.IsInf(t.MaxSpendUSD, 0) || t.MaxSpendUSD < 0 {
			t.MaxSpendUSD = s.defaultMaxSpendUSD
			t.Status = StatusFailed
			t.LastError = "corrupted max_spend_usd in schedule store"
		}
		// Enforce tightened config ceiling on reload.
		if t.MaxIterations <= 0 || t.MaxIterations > s.maxIterations {
			t.MaxIterations = s.maxIterations
		}
		if s.defaultMaxSpendUSD > 0 && (t.MaxSpendUSD <= 0 || t.MaxSpendUSD > s.defaultMaxSpendUSD) {
			t.MaxSpendUSD = s.defaultMaxSpendUSD
		}
		if t.Status == StatusActive {
			if t.Iterations >= t.MaxIterations {
				t.Status = StatusCompleted
				t.LastReason = string(errs.ReasonScheduleLimitExceeded)
				t.LastError = fmt.Sprintf("reached max iterations (%d/%d)", t.Iterations, t.MaxIterations)
			} else if t.MaxSpendUSD > 0 && t.SpendUSD >= t.MaxSpendUSD {
				t.Status = StatusStopped
				t.LastReason = string(errs.ReasonBudgetExhausted)
				t.LastError = fmt.Sprintf("cumulative spend $%.4f reached cap $%.4f", t.SpendUSD, t.MaxSpendUSD)
			} else {
				if t.NextRunAt.IsZero() && perr == nil {
					if next, nerr := sp.Next(now); nerr == nil {
						t.NextRunAt = next
					}
				}
				hasActive = true
			}
		}
		s.tasks[t.ID] = &t
		if strings.HasPrefix(t.ID, "sched-") {
			if n, err := strconv.Atoi(strings.TrimPrefix(t.ID, "sched-")); err == nil && n > s.nextID {
				s.nextID = n
			}
		}
	}
	if s.nextID < len(s.tasks) {
		s.nextID = len(s.tasks)
	}

	if hasActive && s.runner != nil {
		s.mu.Lock()
		s.ensureLoopLocked()
		s.mu.Unlock()
	}
	return s, nil
}

// Add validates and registers a new bounded recurring task, persisting it
// atomically with 0600 permissions and redacting any secrets from the prompt.
func (s *Scheduler) Add(opts AddOptions) (Task, error) {
	spec, err := ParseSpec(opts.Spec)
	if err != nil {
		return Task{}, err
	}
	prompt := strings.TrimSpace(opts.Prompt)
	if prompt == "" {
		return Task{}, fmt.Errorf("scheduled task prompt must not be empty")
	}
	if opts.MaxIterations < 0 {
		return Task{}, fmt.Errorf("max iterations must be positive")
	}
	maxIter := opts.MaxIterations
	if maxIter == 0 {
		maxIter = s.maxIterations
	}
	if maxIter > s.maxIterations {
		return Task{}, errs.New(errs.ReasonScheduleLimitExceeded,
			fmt.Sprintf("requested max_iterations %d exceeds configured limit %d", maxIter, s.maxIterations),
			map[string]string{"requested": fmt.Sprintf("%d", maxIter), "limit": fmt.Sprintf("%d", s.maxIterations)})
	}
	if opts.MaxSpendUSD < 0 || math.IsNaN(opts.MaxSpendUSD) || math.IsInf(opts.MaxSpendUSD, 0) {
		return Task{}, fmt.Errorf("max spend USD must be non-negative and finite")
	}
	maxSpend := opts.MaxSpendUSD
	if maxSpend == 0 {
		maxSpend = s.defaultMaxSpendUSD
	}
	if s.defaultMaxSpendUSD > 0 && maxSpend > s.defaultMaxSpendUSD {
		return Task{}, errs.New(errs.ReasonBudgetExhausted,
			fmt.Sprintf("requested max spend $%.4f exceeds configured cap $%.4f", maxSpend, s.defaultMaxSpendUSD),
			nil)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.closed {
		return Task{}, fmt.Errorf("scheduler is closed")
	}

	now := s.clock()
	nextRun, err := spec.Next(now)
	if err != nil {
		return Task{}, err
	}

	s.nextID++
	id := fmt.Sprintf("sched-%d", s.nextID)
	for _, exists := s.tasks[id]; exists; _, exists = s.tasks[id] {
		s.nextID++
		id = fmt.Sprintf("sched-%d", s.nextID)
	}

	cleanPrompt := s.redactor.Redact(prompt)
	task := &Task{
		ID:            id,
		Spec:          spec.Raw,
		Prompt:        cleanPrompt,
		Status:        StatusActive,
		MaxIterations: maxIter,
		MaxSpendUSD:   maxSpend,
		CreatedAt:     now,
		UpdatedAt:     now,
		NextRunAt:     nextRun,
	}
	s.tasks[id] = task
	s.specs[id] = spec

	if err := s.persistLocked(); err != nil {
		delete(s.tasks, id)
		delete(s.specs, id)
		return Task{}, err
	}

	if s.runner != nil {
		s.ensureLoopLocked()
		s.signalWake()
	}
	return cloneTask(*task), nil
}

// List returns deep copies of all scheduled tasks ordered by creation time and ID.
func (s *Scheduler) List() []Task {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sortedTasksLocked()
}

// Get returns a deep copy of the task identified by id.
func (s *Scheduler) Get(id string) (Task, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.tasks[id]
	if !ok {
		return Task{}, false
	}
	return cloneTask(*t), true
}

// Pause transitions an active task to paused so it stops firing until resumed.
func (s *Scheduler) Pause(id string) (Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.closed {
		return Task{}, fmt.Errorf("scheduler is closed")
	}
	t, ok := s.tasks[id]
	if !ok {
		return Task{}, fmt.Errorf("schedule %q not found", id)
	}
	switch t.Status {
	case StatusPaused:
		return cloneTask(*t), nil
	case StatusActive:
		prevStatus := t.Status
		prevUpdated := t.UpdatedAt
		t.Status = StatusPaused
		t.UpdatedAt = s.clock()
		if err := s.persistLocked(); err != nil {
			t.Status = prevStatus
			t.UpdatedAt = prevUpdated
			return Task{}, err
		}
		s.signalWake()
		return cloneTask(*t), nil
	default:
		return Task{}, fmt.Errorf("cannot pause schedule %q in status %s", id, t.Status)
	}
}

// Resume transitions a paused task back to active, refusing tasks that have
// already hit their iteration limit (SCHEDULE_LIMIT_EXCEEDED) or spend cap.
func (s *Scheduler) Resume(id string) (Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.closed {
		return Task{}, fmt.Errorf("scheduler is closed")
	}
	t, ok := s.tasks[id]
	if !ok {
		return Task{}, fmt.Errorf("schedule %q not found", id)
	}
	if t.Iterations >= t.MaxIterations {
		return Task{}, errs.New(errs.ReasonScheduleLimitExceeded,
			fmt.Sprintf("schedule %q already reached max iterations (%d/%d)", id, t.Iterations, t.MaxIterations),
			map[string]string{"id": id})
	}
	if t.MaxSpendUSD > 0 && t.SpendUSD >= t.MaxSpendUSD {
		return Task{}, errs.New(errs.ReasonBudgetExhausted,
			fmt.Sprintf("schedule %q already reached spend cap ($%.4f/$%.4f)", id, t.SpendUSD, t.MaxSpendUSD),
			map[string]string{"id": id})
	}
	if t.Status != StatusPaused && t.Status != StatusActive {
		return Task{}, fmt.Errorf("cannot resume schedule %q in status %s", id, t.Status)
	}
	sp, ok := s.specs[id]
	if !ok {
		parsed, err := ParseSpec(t.Spec)
		if err != nil {
			return Task{}, err
		}
		sp = parsed
		s.specs[id] = sp
	}
	now := s.clock()
	nextRun, err := sp.Next(now)
	if err != nil {
		return Task{}, err
	}
	prevStatus := t.Status
	prevNextRun := t.NextRunAt
	prevUpdated := t.UpdatedAt
	t.Status = StatusActive
	t.NextRunAt = nextRun
	t.UpdatedAt = now
	if err := s.persistLocked(); err != nil {
		t.Status = prevStatus
		t.NextRunAt = prevNextRun
		t.UpdatedAt = prevUpdated
		return Task{}, err
	}
	if s.runner != nil {
		s.ensureLoopLocked()
		s.signalWake()
	}
	return cloneTask(*t), nil
}

// Stop permanently stops a scheduled task and cancels any in-flight run for it.
func (s *Scheduler) Stop(id string) (Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.closed {
		return Task{}, fmt.Errorf("scheduler is closed")
	}
	t, ok := s.tasks[id]
	if !ok {
		return Task{}, fmt.Errorf("schedule %q not found", id)
	}
	prevStatus := t.Status
	prevUpdated := t.UpdatedAt
	t.Status = StatusStopped
	t.UpdatedAt = s.clock()
	if err := s.persistLocked(); err != nil {
		t.Status = prevStatus
		t.UpdatedAt = prevUpdated
		return Task{}, err
	}
	if cancel, running := s.inFlight[id]; running {
		cancel()
	}
	s.signalWake()
	return cloneTask(*t), nil
}

// RunOnce immediately executes one bounded iteration of task id, enforcing
// max_iterations (SCHEDULE_LIMIT_EXCEEDED) and cumulative USD spend cap.
func (s *Scheduler) RunOnce(ctx context.Context, id string) (RunRecord, error) {
	if s.runner == nil {
		return RunRecord{}, fmt.Errorf("scheduler has no runner configured")
	}
	return s.executeTask(ctx, id)
}

// Close stops the background loop, cancels every in-flight task execution, and
// blocks until all goroutines owned by the Scheduler have exited cleanly.
func (s *Scheduler) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.cancel()
	for _, cancel := range s.inFlight {
		cancel()
	}
	s.mu.Unlock()

	s.wg.Wait()
	return nil
}

func (s *Scheduler) ensureLoopLocked() {
	if s.loopStarted || s.closed || s.runner == nil {
		return
	}
	s.loopStarted = true
	s.wg.Add(1)
	go s.loop()
}

func (s *Scheduler) signalWake() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *Scheduler) loop() {
	defer s.wg.Done()
	for {
		dueIDs, delay, hasTimer := s.nextDue()
		for _, id := range dueIDs {
			s.launchBackgroundRun(id)
		}

		if !hasTimer {
			select {
			case <-s.ctx.Done():
				return
			case <-s.wake:
				continue
			}
		}

		if delay <= 0 {
			// Guard against tight spin if a due task is already in-flight.
			select {
			case <-s.ctx.Done():
				return
			case <-s.wake:
				continue
			case <-time.After(10 * time.Millisecond):
				continue
			}
		}

		timer := time.NewTimer(delay)
		select {
		case <-s.ctx.Done():
			timer.Stop()
			return
		case <-s.wake:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
		case <-timer.C:
		}
	}
}

func (s *Scheduler) nextDue() (dueIDs []string, delay time.Duration, hasTimer bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := s.clock()
	var earliest time.Time
	for id, t := range s.tasks {
		if t.Status != StatusActive {
			continue
		}
		if _, running := s.inFlight[id]; running {
			continue
		}
		if !t.NextRunAt.After(now) {
			dueIDs = append(dueIDs, id)
			continue
		}
		if !hasTimer || t.NextRunAt.Before(earliest) {
			earliest = t.NextRunAt
			hasTimer = true
		}
	}
	sort.Strings(dueIDs)
	if hasTimer {
		delay = earliest.Sub(now)
	}
	return dueIDs, delay, hasTimer
}

func (s *Scheduler) launchBackgroundRun(id string) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	if _, running := s.inFlight[id]; running {
		s.mu.Unlock()
		return
	}
	t, ok := s.tasks[id]
	if !ok || t.Status != StatusActive {
		s.mu.Unlock()
		return
	}
	// Reserve the in-flight slot before releasing lock so two ticks never double-fire.
	runCtx, cancel := context.WithCancel(s.ctx)
	s.inFlight[id] = cancel
	s.wg.Add(1)
	s.mu.Unlock()

	go func() {
		defer s.wg.Done()
		defer cancel()
		_, _ = s.executeReservedTask(runCtx, id, cancel)
		s.signalWake()
	}()
}

func (s *Scheduler) executeTask(parent context.Context, id string) (RunRecord, error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return RunRecord{}, fmt.Errorf("scheduler is closed")
	}
	if _, ok := s.tasks[id]; !ok {
		s.mu.Unlock()
		return RunRecord{}, fmt.Errorf("schedule %q not found", id)
	}
	if _, running := s.inFlight[id]; running {
		s.mu.Unlock()
		return RunRecord{}, fmt.Errorf("schedule %q already has an iteration in flight", id)
	}
	runCtx, cancel := context.WithCancel(parent)
	s.inFlight[id] = cancel
	s.wg.Add(1)
	s.mu.Unlock()

	defer s.wg.Done()
	defer cancel()
	rec, err := s.executeReservedTask(runCtx, id, cancel)
	s.signalWake()
	return rec, err
}

func (s *Scheduler) executeReservedTask(runCtx context.Context, id string, cancel context.CancelFunc) (RunRecord, error) {
	defer func() {
		s.mu.Lock()
		delete(s.inFlight, id)
		s.mu.Unlock()
	}()

	s.mu.Lock()
	t, ok := s.tasks[id]
	if !ok {
		s.mu.Unlock()
		return RunRecord{}, fmt.Errorf("schedule %q not found", id)
	}
	if t.Iterations >= t.MaxIterations {
		t.Status = StatusCompleted
		t.LastReason = string(errs.ReasonScheduleLimitExceeded)
		t.LastError = fmt.Sprintf("reached max iterations (%d/%d)", t.Iterations, t.MaxIterations)
		t.UpdatedAt = s.clock()
		_ = s.persistLocked()
		s.mu.Unlock()
		return RunRecord{}, errs.New(errs.ReasonScheduleLimitExceeded,
			t.LastError, map[string]string{"id": id})
	}
	if t.MaxSpendUSD > 0 && t.SpendUSD >= t.MaxSpendUSD {
		t.Status = StatusStopped
		t.LastReason = string(errs.ReasonBudgetExhausted)
		t.LastError = fmt.Sprintf("cumulative spend $%.4f reached cap $%.4f", t.SpendUSD, t.MaxSpendUSD)
		t.UpdatedAt = s.clock()
		_ = s.persistLocked()
		s.mu.Unlock()
		return RunRecord{}, errs.New(errs.ReasonBudgetExhausted,
			t.LastError, map[string]string{"id": id})
	}
	if t.Status != StatusActive && t.Status != StatusPaused {
		status := t.Status
		s.mu.Unlock()
		return RunRecord{}, fmt.Errorf("schedule %q is %s and cannot run", id, status)
	}
	snap := cloneTask(*t)
	started := s.clock()
	// Also propagate scheduler shutdown cancellation into RunOnce contexts.
	stopWatch := context.AfterFunc(s.ctx, cancel)
	s.mu.Unlock()

	res, runErr := s.runner(runCtx, snap)
	stopWatch()
	finished := s.clock()

	cost := res.CostUSD
	if math.IsNaN(cost) || math.IsInf(cost, 0) || cost < 0 {
		cost = 0
	}

	rec := RunRecord{
		Iteration:  snap.Iterations + 1,
		StartedAt:  started,
		FinishedAt: finished,
		CostUSD:    cost,
		Output:     truncateText(s.redactor.Redact(res.Output), maxRunOutputBytes),
	}
	if runErr != nil {
		rec.Error = truncateText(s.redactor.Redact(runErr.Error()), maxRunOutputBytes)
		var ge *errs.Error
		if errors.As(runErr, &ge) {
			rec.Reason = string(ge.Reason)
		}
	}

	s.mu.Lock()
	var taskAfter Task
	if cur, exists := s.tasks[id]; exists {
		cur.Iterations++
		cur.SpendUSD += cost
		cur.LastRunAt = finished
		cur.UpdatedAt = finished
		cur.LastError = rec.Error
		cur.LastReason = rec.Reason
		cur.History = append(cur.History, rec)
		if len(cur.History) > maxHistoryEntries {
			cur.History = cur.History[len(cur.History)-maxHistoryEntries:]
		}

		if cur.Status == StatusActive || cur.Status == StatusPaused {
			if cur.MaxSpendUSD > 0 && cur.SpendUSD >= cur.MaxSpendUSD {
				cur.Status = StatusStopped
				cur.LastReason = string(errs.ReasonBudgetExhausted)
				cur.LastError = fmt.Sprintf("cumulative spend $%.4f reached cap $%.4f", cur.SpendUSD, cur.MaxSpendUSD)
			} else if cur.Iterations >= cur.MaxIterations {
				cur.Status = StatusCompleted
				cur.LastReason = string(errs.ReasonScheduleLimitExceeded)
				cur.LastError = fmt.Sprintf("reached max iterations (%d/%d)", cur.Iterations, cur.MaxIterations)
			} else if cur.Status == StatusActive {
				if sp, ok := s.specs[id]; ok {
					if next, nerr := sp.Next(finished); nerr != nil {
						cur.Status = StatusFailed
						cur.LastError = s.redactor.Redact(nerr.Error())
					} else {
						cur.NextRunAt = next
					}
				}
			}
		}
		_ = s.persistLocked()
		taskAfter = cloneTask(*cur)
	}
	cb := s.onEvent
	s.mu.Unlock()

	if cb != nil {
		cb(taskAfter, rec)
	}
	return rec, runErr
}

func (s *Scheduler) sortedTasksLocked() []Task {
	out := make([]Task, 0, len(s.tasks))
	for _, t := range s.tasks {
		out = append(out, cloneTask(*t))
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func (s *Scheduler) persistLocked() error {
	if s.storeFile == "" {
		return nil
	}
	return savePersistedStore(s.storeFile, s.nextID, s.sortedTasksLocked(), s.redactor)
}
