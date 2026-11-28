package tui

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/fledgeling-co/gravity/internal/theme"
)

var straySGRFragment = regexp.MustCompile(`\[[0-9;]+m`)

type contextOnlySessionMgr struct {
	stats ContextStats
	title string
}

func (s *contextOnlySessionMgr) CurrentID() string                           { return "sess-ctx" }
func (s *contextOnlySessionMgr) Title() string                               { return s.title }
func (s *contextOnlySessionMgr) Rename(title string) error                   { s.title = title; return nil }
func (s *contextOnlySessionMgr) Clear() error                                { return nil }
func (s *contextOnlySessionMgr) List(bool, string) ([]SessionSummary, error) { return nil, nil }
func (s *contextOnlySessionMgr) Resume(string) (string, error)               { return "", nil }
func (s *contextOnlySessionMgr) Fork(int, string) (string, error)            { return "", nil }
func (s *contextOnlySessionMgr) Export(string, string) (string, error)       { return "", nil }
func (s *contextOnlySessionMgr) ContextBreakdown() ContextStats              { return s.stats }

// Bug #1: /context must render clean terminal styling (zero literal [0m or
// [1;38;2;...m escape fragments in color OR NO_COLOR modes) and reconcile
// fill percentage with the live statusline's measured API InputTokens.
func TestContextBreakdownNoBrokenANSIAndMatchesStatusline(t *testing.T) {
	baseStats := ContextStats{
		SystemTokens:        715,
		CoreToolTokens:      2100,
		MCPToolTokens:       400,
		SkillTokens:         269,
		InstructionTokens:   300,
		HistoryTokens:       900,
		TotalTokens:         4684,
		BudgetTokens:        128000,
		CachedPct:           0,
		AutoCompact:         true,
		CompactThresholdPct: 80,
	}

	for _, tc := range []struct {
		name string
		caps theme.Caps
		mode theme.Mode
	}{
		{"dark-truecolor", theme.Caps{TrueColor: true}, theme.ModeDark},
		{"light-truecolor", theme.Caps{TrueColor: true}, theme.ModeLight},
		{"nocolor", theme.Caps{NoColor: true}, theme.ModeDark},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sm := &contextOnlySessionMgr{stats: baseStats}
			m := New(true,
				WithContext("gemini-4-argon", "ask", "/repo"),
				WithSessionManager(sm),
			)
			m.caps = tc.caps
			m.themeMode = tc.mode
			m.st = theme.NewStylesForMode(tc.caps, tc.mode)
			m = upd(m, tea.WindowSizeMsg{Width: 120, Height: 36})

			// Simulate a real API usage event matching 28% of 128,000 (= 35,840 tok, 50% cached).
			m = upd(m, EvUsage{
				Tokens:            37200,
				InputTokens:       35840,
				CachedInputTokens: 17920,
				ContextPct:        28,
				Cost:              0.05,
				Priced:            true,
			})

			m = typeStr(m, "/context")
			m, _ = updC(m, tea.KeyMsg{Type: tea.KeyEnter})

			rawLines := m.renderEntries(m.entries, nil, 120)
			raw := strings.Join(rawLines, "\n")

			if tc.caps.NoColor && strings.ContainsRune(raw, '\x1b') {
				t.Fatalf("NO_COLOR /context emitted ESC byte: %q", raw)
			}

			// Strip valid ANSI SGR sequences; NO stray "[0m" or "[1;38;2;...m" fragments may remain.
			plain := ansiStrip.ReplaceAllString(raw, "")
			if loc := straySGRFragment.FindString(plain); loc != "" {
				t.Fatalf("stray literal SGR fragment %q in /context output:\n%s", loc, plain)
			}

			// Statusline and /context must agree on 28% fill and show measured + local estimate.
			status := m.bottomShelf(false)
			if !strings.Contains(status, "28% context") {
				t.Fatalf("statusline = %q, want '28%% context'", status)
			}
			for _, want := range []string{
				"context breakdown · 35,840 / 128,000 tokens (28%)",
				"28%  ·  cached 50%",
				"measured: 35,840 tok (last request) · local estimate: 4,684 tok",
				"auto-compact: on at 80%",
				"system prompt",
				"core tools",
				"conversation",
			} {
				if !strings.Contains(plain, want) {
					t.Errorf("/context missing %q:\n%s", want, plain)
				}
			}
		})
	}
}

// Bug #2: flushing multiple overflowing transcript entries in a single update
// must emit ONE strictly ordered print command (never a tea.Batch of multiple
// concurrent tea.Println calls that scramble scrollback).
func TestFlushCommitsMultipleEntriesStrictlyInOrder(t *testing.T) {
	m := New(true, WithContext("gemini-4-argon", "ask", "/repo"))
	m = upd(m, tea.WindowSizeMsg{Width: 80, Height: 14})

	for i := 1; i <= 18; i++ {
		m.note(fmt.Sprintf("chronological-entry-%02d", i))
	}

	m2, cmd := m.flush(nil)
	if cmd == nil {
		t.Fatal("expected flush to emit a commit command for overflowing entries")
	}
	if m2.committed < 5 {
		t.Fatalf("expected multiple entries committed in one flush, got committed=%d", m2.committed)
	}

	msg := cmd()
	if _, isBatch := msg.(tea.BatchMsg); isBatch {
		t.Fatalf("flush emitted tea.BatchMsg instead of a single ordered tea.Println: %#v", msg)
	}
	printed := ansiStrip.ReplaceAllString(fmt.Sprint(msg), "")
	prevIdx := -1
	for i := 1; i <= m2.committed; i++ {
		needle := fmt.Sprintf("chronological-entry-%02d", i)
		idx := strings.Index(printed, needle)
		if idx < 0 {
			t.Fatalf("committed scrollback missing %q:\n%s", needle, printed)
		}
		if idx <= prevIdx {
			t.Fatalf("scrollback out of order: %q at %d after previous %d:\n%s", needle, idx, prevIdx, printed)
		}
		prevIdx = idx
	}

	// Resizing width + shrinking height together must sequence reflow before flush (never Batch).
	for i := 19; i <= 26; i++ {
		m2.note(fmt.Sprintf("chronological-entry-%02d", i))
	}
	m3, resizeCmd := updC(m2, tea.WindowSizeMsg{Width: 60, Height: 10})
	if resizeCmd == nil {
		t.Fatal("expected resize command when width changed and height shrunk")
	}
	if m3.committed <= m2.committed {
		t.Fatalf("expected additional entries committed on height shrink: before=%d after=%d", m2.committed, m3.committed)
	}
	if _, isBatch := resizeCmd().(tea.BatchMsg); isBatch {
		t.Fatal("resize reflow + flush must be sequenced, never tea.BatchMsg")
	}
}

// Bug #5: /rewind must be refused while a turn is actively running without
// invoking the rewind callback or mutating state.
func TestRewindRefusedWhileTurnRunning(t *testing.T) {
	ch := make(chan SessionEvent, 4)
	runner := func(ctx context.Context, prompt string) <-chan SessionEvent {
		return ch
	}
	rewindCalls := 0
	rewindFn := func() (string, error) {
		rewindCalls++
		return "rewound the last turn — files and conversation restored", nil
	}

	m := New(true,
		WithContext("gemini-4-argon", "ask", "/repo"),
		WithRunner(runner),
		WithRewind(rewindFn),
	)
	m = upd(m, tea.WindowSizeMsg{Width: 100, Height: 30})

	// Start a turn; channel stays open so m.running == true.
	m = typeStr(m, "refactor math.go")
	m, _ = updC(m, tea.KeyMsg{Type: tea.KeyEnter})
	if !m.running {
		t.Fatal("expected turn to be running")
	}

	// Run /rewind mid-turn.
	m = typeStr(m, "/rewind")
	m, _ = updC(m, tea.KeyMsg{Type: tea.KeyEnter})
	if rewindCalls != 0 {
		t.Fatalf("rewind callback called %d times while running, want 0", rewindCalls)
	}
	if !m.running {
		t.Fatal("refused /rewind must leave active turn running")
	}
	txt := m.transcriptText()
	if !strings.Contains(txt, "cannot rewind while a turn is running") {
		t.Fatalf("expected refusal note in transcript:\n%s", txt)
	}
	if strings.Contains(txt, "rewound the last turn") {
		t.Fatalf("must not claim rewound while running:\n%s", txt)
	}

	// Finish the turn; /rewind now succeeds.
	m = upd(m, EvDone{Outcome: "done"})
	if m.running {
		t.Fatal("expected turn to be finished after EvDone")
	}
	m = typeStr(m, "/rewind")
	m, _ = updC(m, tea.KeyMsg{Type: tea.KeyEnter})
	if rewindCalls != 1 {
		t.Fatalf("rewind callback called %d times after turn finished, want 1", rewindCalls)
	}
	if !strings.Contains(m.transcriptText(), "rewound the last turn") {
		t.Fatalf("expected rewind confirmation after turn finished:\n%s", m.transcriptText())
	}
}

// Bug #6: /cost must report $0.00 (consistent with the statusline) for priced
// registry models at 0 tokens before any EvUsage arrives, and stay in sync
// across /clear, /model, and /fast switches while still reporting "price
// unknown" for genuinely unpriced models.
func TestCostPricedAndUnpricedAtZeroTokens(t *testing.T) {
	// 1. Built-in priced models start with m.priced == true and print $0.00.
	for _, id := range []string{"gemini-4-hydrogen", "gemini-4-argon"} {
		m := New(true,
			WithContext(id, "ask", "/repo"),
			WithModelControl([]ModelChoice{{ID: id}}, func(string) {}),
		)
		m = upd(m, tea.WindowSizeMsg{Width: 100, Height: 30})
		if !m.priced {
			t.Fatalf("model %s should initialize m.priced=true", id)
		}
		m = typeStr(m, "/cost")
		m, _ = updC(m, tea.KeyMsg{Type: tea.KeyEnter})
		txt := m.transcriptText()
		if !strings.Contains(txt, "0 tokens · $0.00") {
			t.Fatalf("/cost for priced %s at 0 tokens = %q, want '0 tokens · $0.00'", id, txt)
		}
		if strings.Contains(txt, "price unknown") {
			t.Fatalf("/cost for priced %s must not say price unknown:\n%s", id, txt)
		}

		// After /clear, priced model stays priced.
		m = typeStr(m, "/clear")
		m, _ = updC(m, tea.KeyMsg{Type: tea.KeyEnter})
		if !m.priced {
			t.Fatalf("/clear reset m.priced to false for priced model %s", id)
		}
	}

	// 2. Unpriced model starts with m.priced == false and prints "price unknown".
	fastState := false
	infoFn := func(name, arg string) (string, bool) {
		if name == "/fast" {
			fastState = arg != "off"
			if fastState {
				return "fast routing: on (tier: gemini-4-hydrogen, thinking: low)", true
			}
			return "fast routing: off", true
		}
		return "", false
	}
	m := New(true,
		WithContext("gemini-2.5-pro", "ask", "/repo"),
		WithModelControl([]ModelChoice{{ID: "gemini-4-argon"}, {ID: "gemini-2.5-flash"}, {ID: "gemini-2.5-pro"}}, func(string) {}),
		WithCommandInfo(infoFn),
	)
	m = upd(m, tea.WindowSizeMsg{Width: 100, Height: 30})
	if m.priced {
		t.Fatal("unpriced model gemini-2.5-pro should initialize m.priced=false")
	}
	m = typeStr(m, "/cost")
	m, _ = updC(m, tea.KeyMsg{Type: tea.KeyEnter})
	if !strings.Contains(m.transcriptText(), "price unknown for gemini-2.5-pro") {
		t.Fatalf("expected 'price unknown for gemini-2.5-pro':\n%s", m.transcriptText())
	}

	// 3. /fast on switches non-fast unpriced model to priced gemini-4-hydrogen -> $0.00.
	m = typeStr(m, "/fast on")
	m, _ = updC(m, tea.KeyMsg{Type: tea.KeyEnter})
	if !m.priced {
		t.Fatal("/fast on should mark effective fast tier gemini-4-hydrogen as priced")
	}
	m = typeStr(m, "/cost")
	m, _ = updC(m, tea.KeyMsg{Type: tea.KeyEnter})
	if !strings.Contains(m.transcriptText(), "0 tokens · $0.00") {
		t.Fatalf("/cost with /fast on should print $0.00:\n%s", m.transcriptText())
	}
	m = typeStr(m, "/fast off")
	m, _ = updC(m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.priced {
		t.Fatal("/fast off on unpriced model should restore m.priced=false")
	}

	// 4. /model switches update m.priced immediately (including unpriced fast-named model).
	m = typeStr(m, "/model gemini-4-argon")
	m, _ = updC(m, tea.KeyMsg{Type: tea.KeyEnter})
	if !m.priced {
		t.Fatal("/model gemini-4-argon should set m.priced=true")
	}
	m = typeStr(m, "/model gemini-2.5-flash")
	m, _ = updC(m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.priced {
		t.Fatal("/model gemini-2.5-flash should set m.priced=false")
	}
	m = typeStr(m, "/cost")
	m, _ = updC(m, tea.KeyMsg{Type: tea.KeyEnter})
	if !strings.Contains(m.transcriptText(), "price unknown for gemini-2.5-flash") {
		t.Fatalf("expected 'price unknown for gemini-2.5-flash':\n%s", m.transcriptText())
	}
}

// Bug #7: sub-50ms retry delays must never format as "0s", and m.step must
// cleanly transition from "waiting to retry" back to "thinking" once the delay
// elapses while ignoring stale timers from superseded retries or ended turns.
func TestRetryDelayFormattingAndStepResetSafety(t *testing.T) {
	delayCases := []struct {
		in   time.Duration
		want string
	}{
		{0, "<1ms"},
		{250 * time.Microsecond, "<1ms"},
		{1 * time.Millisecond, "1ms"},
		{23 * time.Millisecond, "23ms"},
		{49 * time.Millisecond, "49ms"},
		{99 * time.Millisecond, "99ms"},
		{100 * time.Millisecond, "100ms"},
		{600 * time.Millisecond, "600ms"},
		{1520 * time.Millisecond, "1.5s"},
	}
	for _, tc := range delayCases {
		got := formatRetryDelay(tc.in)
		if got != tc.want {
			t.Errorf("formatRetryDelay(%v) = %q, want %q", tc.in, got, tc.want)
		}
		if got == "0s" {
			t.Errorf("formatRetryDelay(%v) must never return '0s'", tc.in)
		}
	}

	ch := make(chan SessionEvent, 4)
	m := New(true,
		WithContext("gemini-4-argon", "ask", "/repo"),
		WithRunner(func(context.Context, string) <-chan SessionEvent { return ch }),
	)
	m = upd(m, tea.WindowSizeMsg{Width: 100, Height: 30})
	m = typeStr(m, "hello")
	m, _ = updC(m, tea.KeyMsg{Type: tea.KeyEnter})

	// Retry 1 with sub-50ms delay (25ms).
	m, retryCmd := updC(m, EvRetry{Attempt: 1, Max: 4, Status: 503, Delay: 25 * time.Millisecond})
	if m.step != "waiting to retry" {
		t.Fatalf("step after EvRetry = %q, want 'waiting to retry'", m.step)
	}
	txt := m.transcriptText()
	if !strings.Contains(txt, "retry 1 of 4 in 25ms") {
		t.Fatalf("retry note = %q, want 'retry 1 of 4 in 25ms'", txt)
	}
	if strings.Contains(txt, "in 0s") {
		t.Fatalf("retry note must never contain 'in 0s':\n%s", txt)
	}
	seq1 := m.retrySeq
	if retryCmd == nil {
		t.Fatal("expected EvRetry with positive delay to schedule retryWaitCmd")
	}

	// Verify the scheduled timer command actually yields retryWaitDoneMsg{seq: seq1}.
	batchMsg, ok := retryCmd().(tea.BatchMsg)
	if !ok {
		t.Fatalf("expected BatchMsg(waitForEvent, retryWaitCmd), got %T", retryCmd())
	}
	var gotWaitDone *retryWaitDoneMsg
	for _, sub := range batchMsg {
		if msg := runCmd(sub, 150*time.Millisecond); msg != nil {
			if rwd, ok := msg.(retryWaitDoneMsg); ok {
				gotWaitDone = &rwd
			}
		}
	}
	if gotWaitDone == nil || gotWaitDone.seq != seq1 {
		t.Fatalf("retry timer msg = %+v, want retryWaitDoneMsg{seq:%d}", gotWaitDone, seq1)
	}

	// Stale timer safety 1: Retry 2 supersedes Retry 1; stale seq1 must NOT reset step.
	m, _ = updC(m, EvRetry{Attempt: 2, Max: 4, Status: 503, Delay: 500 * time.Millisecond})
	seq2 := m.retrySeq
	m = upd(m, retryWaitDoneMsg{seq: seq1})
	if m.step != "waiting to retry" {
		t.Fatalf("stale seq %d clobbered step to %q (active seq %d)", seq1, m.step, seq2)
	}

	// Current seq2 transitions cleanly back to "thinking".
	m = upd(m, retryWaitDoneMsg{seq: seq2})
	if m.step != "thinking" {
		t.Fatalf("step after retryWaitDoneMsg{seq:%d} = %q, want 'thinking'", seq2, m.step)
	}

	// Stale timer safety 2: if text arrives before timer fires, step stays "writing".
	m, _ = updC(m, EvRetry{Attempt: 3, Max: 4, Status: 503, Delay: 500 * time.Millisecond})
	seq3 := m.retrySeq
	m = upd(m, EvText{Text: "streaming"})
	if m.step != "writing" {
		t.Fatalf("step after EvText = %q, want 'writing'", m.step)
	}
	m = upd(m, retryWaitDoneMsg{seq: seq3})
	if m.step != "writing" {
		t.Fatalf("timer overwrote active 'writing' step to %q", m.step)
	}

	// Stale timer safety 3: ending a turn invalidates prior retrySeq.
	m, _ = updC(m, EvRetry{Attempt: 4, Max: 4, Status: 503, Delay: 500 * time.Millisecond})
	seq4 := m.retrySeq
	m = upd(m, EvDone{Outcome: "done"})
	m = upd(m, retryWaitDoneMsg{seq: seq4})
	if m.step != "" || m.running {
		t.Fatalf("timer after EvDone clobbered state: running=%v step=%q", m.running, m.step)
	}
}

// Bug #8a (TUI layer): startup resumed session populates sessionTitle, emits
// the OSC window title in Init(), and renders the startup resumed notice.
func TestStartupResumedSessionTitleAndNotice(t *testing.T) {
	m := New(true,
		WithContext("gemini-4-argon", "ask", "/work/demo-repo"),
		WithWindowTitle(true, "demo-repo"),
		WithSessionTitle("resume-target"),
		WithResume(`resumed "resume-target" (sess-42) — 2 turns restored`),
	)
	m = upd(m, tea.WindowSizeMsg{Width: 120, Height: 30})

	if got := m.currentSessionTitle(); got != "resume-target" {
		t.Fatalf("currentSessionTitle() = %q, want 'resume-target'", got)
	}
	view := ansiStrip.ReplaceAllString(m.View(), "")
	if !strings.Contains(view, `resumed "resume-target" (sess-42) — 2 turns restored`) {
		t.Fatalf("startup view missing resumed notice:\n%s", view)
	}
	if !strings.Contains(m.bottomLeftShelf(false), "resume-target") {
		t.Fatalf("bottom-left statusline missing resumed title: %q", m.bottomLeftShelf(false))
	}

	initCmd := m.Init()
	if initCmd == nil {
		t.Fatal("Init() returned nil; expected WindowTitleCmd")
	}
	foundTitle := false
	var inspect func(tea.Cmd)
	inspect = func(c tea.Cmd) {
		if c == nil {
			return
		}
		msg := c()
		if b, ok := msg.(tea.BatchMsg); ok {
			for _, sub := range b {
				inspect(sub)
			}
			return
		}
		if strings.Contains(fmt.Sprint(msg), "gty — resume-target · demo-repo") {
			foundTitle = true
		}
	}
	inspect(initCmd)
	if !foundTitle {
		t.Fatal("Init() did not emit OSC window title for resumed session 'resume-target'")
	}
}
