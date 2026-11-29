package tui

import (
	"context"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/fledgeling-co/gravity/internal/theme"
)

type stubDashStore struct {
	items        []AgentSessionItem
	settledCalls map[string]bool
	snoozeCalls  map[string]time.Time
	stoppedIDs   []string
	threadsByID  map[string][]SubagentThread
}

func newStubDashStore(items []AgentSessionItem) *stubDashStore {
	return &stubDashStore{
		items:        append([]AgentSessionItem(nil), items...),
		settledCalls: map[string]bool{},
		snoozeCalls:  map[string]time.Time{},
		threadsByID:  map[string][]SubagentThread{},
	}
}

func (s *stubDashStore) List(_ context.Context) ([]AgentSessionItem, error) {
	out := make([]AgentSessionItem, len(s.items))
	copy(out, s.items)
	return out, nil
}

func (s *stubDashStore) SetSettled(_ context.Context, id string, settled bool) error {
	s.settledCalls[id] = settled
	for i := range s.items {
		if s.items[i].ID == id {
			s.items[i].Settled = settled
		}
	}
	return nil
}

func (s *stubDashStore) SetSnoozed(_ context.Context, id string, until time.Time) error {
	s.snoozeCalls[id] = until
	for i := range s.items {
		if s.items[i].ID == id {
			s.items[i].SnoozedUntil = until
		}
	}
	return nil
}

func (s *stubDashStore) Stop(_ context.Context, id string) error {
	s.stoppedIDs = append(s.stoppedIDs, id)
	for i := range s.items {
		if s.items[i].ID == id {
			s.items[i].Status = "stopped"
			s.items[i].PID = 0
		}
	}
	return nil
}

func (s *stubDashStore) SubagentThreads(_ context.Context, id string) ([]SubagentThread, error) {
	return append([]SubagentThread(nil), s.threadsByID[id]...), nil
}

func dashSendKey(d AgentsDash, msg tea.KeyMsg) (AgentsDash, tea.Cmd) {
	m, cmd := d.Update(msg)
	return m.(AgentsDash), cmd
}

// dashSendKeyAsync dispatches a key and feeds back one async completion cmd.
func dashSendKeyAsync(d AgentsDash, msg tea.KeyMsg) (AgentsDash, tea.Cmd) {
	d, cmd := dashSendKey(d, msg)
	if cmd != nil {
		m, next := d.Update(cmd())
		return m.(AgentsDash), next
	}
	return d, nil
}

func dashType(d AgentsDash, s string) AgentsDash {
	for _, r := range s {
		if r == ' ' {
			d, _ = dashSendKey(d, tea.KeyMsg{Type: tea.KeySpace})
		} else {
			d, _ = dashSendKey(d, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
		}
	}
	return d
}

func sampleDashItems(now time.Time) []AgentSessionItem {
	return []AgentSessionItem{
		{
			ID:            "bg-1",
			Title:         "Refactor auth middleware",
			WorkDir:       "/work/gravity",
			Branch:        "feat/auth",
			Status:        "running",
			Detached:      true,
			PID:           4242,
			StartedAt:     now.Add(-12 * time.Minute),
			UpdatedAt:     now.Add(-2 * time.Minute),
			LastLine:      "running go test ./internal/auth/...",
			NeedsApproval: true,
			Subagents: []SubagentThread{
				{
					ID:        "sub-1",
					Kind:      "explore",
					Prompt:    "Survey auth handlers and token refresh paths",
					Status:    "done",
					StartedAt: now.Add(-10 * time.Minute),
					UpdatedAt: now.Add(-9 * time.Minute),
					Steps: []SubagentStep{
						{Seq: 1, Tool: "read_file", Summary: "internal/auth/refresh.go", Output: "found singleflight lock"},
						{Seq: 2, Tool: "grep", Summary: "ValidateToken", Output: "3 call sites verified"},
					},
					Output: "Auth refresh is protected; 3 call sites audited.",
				},
				{
					ID:        "sub-2",
					Kind:      "worker",
					Prompt:    "Add unit tests for expired JWT rejection",
					Status:    "running",
					StartedAt: now.Add(-3 * time.Minute),
					UpdatedAt: now.Add(-1 * time.Minute),
					Steps: []SubagentStep{
						{Seq: 1, Tool: "edit_file", Summary: "internal/auth/jwt_test.go", Output: "+42 -0 lines"},
					},
					Output: "diff --git a/internal/auth/jwt_test.go b/internal/auth/jwt_test.go",
				},
			},
		},
		{
			ID:        "sess-2",
			Title:     "Fix billing webhook retry",
			WorkDir:   "/work/payments",
			Branch:    "fix/webhooks",
			Status:    "idle",
			Unread:    true,
			StartedAt: now.Add(-30 * time.Minute),
			UpdatedAt: now.Add(-5 * time.Minute),
			LastLine:  "waiting for follow-up prompt",
		},
		{
			ID:        "sess-3",
			Title:     "Archive old migrations",
			WorkDir:   "/work/gravity",
			Branch:    "chore/migrations",
			Status:    "completed",
			StartedAt: now.Add(-3 * time.Hour),
			UpdatedAt: now.Add(-2 * time.Hour),
		},
		{
			ID:           "sess-4",
			Title:        "Review Q3 telemetry schema",
			WorkDir:      "/work/analytics",
			Branch:       "feat/telemetry",
			Status:       "open",
			SnoozedUntil: now.Add(45 * time.Minute),
			StartedAt:    now.Add(-4 * time.Hour),
			UpdatedAt:    now.Add(-1 * time.Hour),
		},
	}
}

func TestAgentsDashActiveCardsAndCollapsedSettled(t *testing.T) {
	now := time.Date(2026, 11, 29, 14, 0, 0, 0, time.UTC)
	items := sampleDashItems(now)
	d := NewAgentsDash(nil,
		WithDashItems(items),
		WithDashTheme(theme.Caps{NoColor: true}, theme.ModeDark),
		WithDashSize(120, 28),
		WithDashNow(func() time.Time { return now }),
	)

	if d.ActiveCount() != 2 || d.SettledCount() != 2 {
		t.Fatalf("expected 2 active / 2 settled, got %d / %d", d.ActiveCount(), d.SettledCount())
	}

	view := d.View()
	// Active cards must show title, repo@branch, status badge, approval/unread/bg markers, preview.
	for _, want := range []string{
		"Refactor auth middleware",
		"gravity@feat/auth",
		"[WAIT]",
		"[APPROVAL]",
		"[bg]",
		"[2 sub]",
		"running go test ./internal/auth/...",
		"Fix billing webhook retry",
		"payments@fix/webhooks",
		"[unread]",
		"Settled (2)",
	} {
		if !strings.Contains(view, want) {
			t.Errorf("dashboard missing %q in:\n%s", want, view)
		}
	}
	// Settled items must be collapsed by default.
	if strings.Contains(view, "Archive old migrations") || strings.Contains(view, "Review Q3 telemetry schema") {
		t.Fatalf("expected settled sessions to be collapsed initially:\n%s", view)
	}

	// Tab expands Settled section.
	d, _ = dashSendKey(d, tea.KeyMsg{Type: tea.KeyTab})
	expanded := d.View()
	if !strings.Contains(expanded, "Archive old migrations") || !strings.Contains(expanded, "Review Q3 telemetry schema") {
		t.Fatalf("expected settled sessions visible after Tab expand:\n%s", expanded)
	}
	if !strings.Contains(expanded, "[SNOOZE") {
		t.Fatalf("expected snooze badge on snoozed session:\n%s", expanded)
	}
}

func TestAgentsDashSettleUnsettleAndSnoozeAutoResurface(t *testing.T) {
	// Test deterministic snooze math across presets, including Monday -> +7d.
	mon := time.Date(2026, 11, 30, 14, 30, 0, 0, time.UTC) // Monday
	if got := ComputeSnoozeTime(mon, Snooze1Hour); !got.Equal(mon.Add(time.Hour)) {
		t.Fatalf("Snooze1Hour = %v", got)
	}
	if got := ComputeSnoozeTime(mon, SnoozeTomorrow9AM); !got.Equal(time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)) {
		t.Fatalf("SnoozeTomorrow9AM = %v", got)
	}
	if got := ComputeSnoozeTime(mon, SnoozeNextMonday); !got.Equal(time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)) {
		t.Fatalf("SnoozeNextMonday on Monday = %v", got)
	}
	if got := ComputeSnoozeTime(mon, SnoozeClear); !got.IsZero() {
		t.Fatalf("SnoozeClear = %v", got)
	}

	curNow := time.Date(2026, 11, 29, 14, 0, 0, 0, time.UTC) // Sunday
	store := newStubDashStore(sampleDashItems(curNow))
	d := NewAgentsDash(store,
		WithDashTheme(theme.Caps{NoColor: true}, theme.ModeDark),
		WithDashSize(100, 26),
		WithDashNow(func() time.Time { return curNow }),
	)

	// Press 's' to settle the first active item (bg-1).
	sel, ok := d.Selected()
	if !ok || sel.ID != "bg-1" {
		t.Fatalf("expected initial selection bg-1, got %+v ok=%v", sel, ok)
	}
	d, _ = dashSendKeyAsync(d, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'s'}})
	if !store.settledCalls["bg-1"] {
		t.Fatal("expected store.SetSettled(bg-1, true)")
	}
	if d.ActiveCount() != 1 || d.SettledCount() != 3 {
		t.Fatalf("after settle: active=%d settled=%d", d.ActiveCount(), d.SettledCount())
	}

	// Press 'z' on sess-2, select '2' (Tomorrow 9am).
	d, _ = dashSendKey(d, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'z'}})
	if !d.InSnoozePicker() {
		t.Fatal("expected snooze picker open after 'z'")
	}
	if !strings.Contains(d.View(), "Tomorrow 9:00 AM") || !strings.Contains(d.View(), "Next Monday 9:00 AM") {
		t.Fatalf("snooze picker missing presets:\n%s", d.View())
	}
	d, _ = dashSendKeyAsync(d, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'2'}})
	if d.InSnoozePicker() {
		t.Fatal("expected snooze picker closed after pressing '2'")
	}
	wantTomorrow := time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)
	if !store.snoozeCalls["sess-2"].Equal(wantTomorrow) {
		t.Fatalf("store.SetSnoozed = %v, want %v", store.snoozeCalls["sess-2"], wantTomorrow)
	}
	if d.ActiveCount() != 0 || d.SettledCount() != 4 {
		t.Fatalf("after snooze: active=%d settled=%d", d.ActiveCount(), d.SettledCount())
	}

	// Expand Settled, move to bg-1, and press 's' to unsettle back to Active.
	d, _ = dashSendKey(d, tea.KeyMsg{Type: tea.KeyTab})
	d, _ = dashSendKey(d, tea.KeyMsg{Type: tea.KeyDown}) // first settled row
	sel, ok = d.Selected()
	if !ok {
		t.Fatal("expected selected settled row")
	}
	unsettledID := sel.ID
	d, _ = dashSendKeyAsync(d, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'s'}})
	if store.settledCalls[unsettledID] {
		t.Fatalf("expected store.SetSettled(%s, false)", unsettledID)
	}
	if d.ActiveCount() != 1 {
		t.Fatalf("expected unsettled item back in Active, active=%d", d.ActiveCount())
	}

	// Advance clock past tomorrow 9am and refresh: snoozed sessions auto-resurface!
	curNow = wantTomorrow.Add(5 * time.Minute)
	d, _ = dashSendKeyAsync(d, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'r'}})
	if d.ActiveCount() < 2 {
		t.Fatalf("expected snoozed sessions to auto-resurface after deadline, active=%d", d.ActiveCount())
	}
}

func TestAgentsDashUnifiedFilterAndCommandPalette(t *testing.T) {
	now := time.Date(2026, 11, 29, 14, 0, 0, 0, time.UTC)
	d := NewAgentsDash(nil,
		WithDashItems(sampleDashItems(now)),
		WithDashTheme(theme.Caps{NoColor: true}, theme.ModeDark),
		WithDashSize(100, 26),
		WithDashNow(func() time.Time { return now }),
	)

	// Open unified filter with Ctrl+K and search by branch (matches settled item too!).
	d, _ = dashSendKey(d, tea.KeyMsg{Type: tea.KeyCtrlK})
	if !d.InFilterMode() {
		t.Fatal("expected filter mode active on Ctrl+K")
	}
	d = dashType(d, "telemetry")
	view := d.View()
	if !strings.Contains(view, "Review Q3 telemetry schema") {
		t.Fatalf("expected unified filter to surface matching settled session:\n%s", view)
	}
	if strings.Contains(view, "Refactor auth middleware") {
		t.Fatalf("non-matching session should be filtered out:\n%s", view)
	}

	// Esc clears filter and returns to list mode.
	d, _ = dashSendKey(d, tea.KeyMsg{Type: tea.KeyEsc})
	if d.InFilterMode() {
		t.Fatal("Esc should exit filter mode")
	}

	// Open with '/' and invoke a palette command `:threads`.
	d, _ = dashSendKey(d, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'/'}})
	d = dashType(d, ":threads")
	if !strings.Contains(d.View(), ":threads") {
		t.Fatalf("expected :threads command in palette:\n%s", d.View())
	}
	d, _ = dashSendKey(d, tea.KeyMsg{Type: tea.KeyEnter})
	if !d.InThreadInspector() {
		t.Fatal("executing :threads command should open nested subagent inspector")
	}
	d, _ = dashSendKey(d, tea.KeyMsg{Type: tea.KeyEsc})

	// Move to second active item (sess-2), press Ctrl+K, run `:settle` and verify
	// it settles sess-2 (not row 0 bg-1!).
	d, _ = dashSendKey(d, tea.KeyMsg{Type: tea.KeyDown})
	d, _ = dashSendKey(d, tea.KeyMsg{Type: tea.KeyCtrlK})
	d = dashType(d, ":settle")
	d, _ = dashSendKey(d, tea.KeyMsg{Type: tea.KeyEnter})
	if d.ActiveCount() != 1 || d.SettledCount() != 3 {
		t.Fatalf("expected 1 active / 3 settled after :settle on sess-2, got %d / %d", d.ActiveCount(), d.SettledCount())
	}
	vAfter := d.View()
	if !strings.Contains(vAfter, "Refactor auth middleware") || !strings.Contains(vAfter, "settled Fix billing webhook retry") || !strings.Contains(vAfter, "Settled (3)") {
		t.Fatalf("expected bg-1 active and sess-2 settled:\n%s", vAfter)
	}
}

func TestAgentsDashOpenAndStopDetached(t *testing.T) {
	now := time.Date(2026, 11, 29, 14, 0, 0, 0, time.UTC)
	store := newStubDashStore(sampleDashItems(now))
	d := NewAgentsDash(store,
		WithDashTheme(theme.Caps{NoColor: true}, theme.ModeDark),
		WithDashSize(100, 26),
		WithDashNow(func() time.Time { return now }),
	)

	// Press 'x' on bg-1 (detached) -> stops it asynchronously via store, then emits AgentsDashStoppedMsg.
	d, cmd := dashSendKeyAsync(d, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'x'}})
	if len(store.stoppedIDs) != 1 || store.stoppedIDs[0] != "bg-1" {
		t.Fatalf("expected store.Stop(bg-1), got %v", store.stoppedIDs)
	}
	if cmd == nil {
		t.Fatal("expected AgentsDashStoppedMsg cmd")
	}
	if msg, ok := cmd().(AgentsDashStoppedMsg); !ok || msg.ID != "bg-1" || msg.Err != nil {
		t.Fatalf("unexpected stop msg: %#v", msg)
	}

	// Press Enter on remaining active item (sess-2) -> emits AgentsDashOpenMsg.
	d, cmd = dashSendKey(d, tea.KeyMsg{Type: tea.KeyEnter})
	opened, ok := d.Opened()
	if !ok || opened.ID != "sess-2" {
		t.Fatalf("expected Opened=sess-2, got %+v ok=%v", opened, ok)
	}
	if cmd == nil {
		t.Fatal("expected AgentsDashOpenMsg cmd")
	}
	if msg, ok := cmd().(AgentsDashOpenMsg); !ok || msg.Item.ID != "sess-2" {
		t.Fatalf("unexpected open msg: %#v", msg)
	}
}

func TestAgentsDashNestedSubagentThreadInspector(t *testing.T) {
	now := time.Date(2026, 11, 29, 14, 0, 0, 0, time.UTC)
	items := sampleDashItems(now)
	store := newStubDashStore(items)
	store.threadsByID["bg-1"] = items[0].Subagents

	d := NewAgentsDash(store,
		WithDashTheme(theme.Caps{NoColor: true}, theme.ModeDark),
		WithDashSize(110, 26),
		WithDashNow(func() time.Time { return now }),
	)

	// Press 't' to open Nested Subagent Live Thread Inspector on bg-1.
	d, _ = dashSendKey(d, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'t'}})
	if !d.InThreadInspector() {
		t.Fatal("expected thread inspector open")
	}
	v1 := d.View()
	for _, want := range []string{
		"subagent threads",
		"1:explore(done)",
		"2:worker(running)",
		"Survey auth handlers",
		"#1 read_file",
		"found singleflight lock",
		"Auth refresh is protected",
	} {
		if !strings.Contains(v1, want) {
			t.Errorf("thread inspector #1 missing %q in:\n%s", want, v1)
		}
	}

	// Tab switches to thread #2 (worker).
	d, _ = dashSendKey(d, tea.KeyMsg{Type: tea.KeyTab})
	v2 := d.View()
	if !strings.Contains(v2, "Add unit tests for expired JWT rejection") || !strings.Contains(v2, "edit_file") {
		t.Fatalf("thread inspector #2 missing worker audit log:\n%s", v2)
	}

	// 'r' refreshes live threads asynchronously from store.
	store.threadsByID["bg-1"][1].Output = "updated live worker diff"
	d, _ = dashSendKeyAsync(d, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'r'}})
	if !strings.Contains(d.View(), "updated live worker diff") {
		t.Fatalf("thread refresh did not load updated output:\n%s", d.View())
	}

	// Esc returns to main dashboard.
	d, _ = dashSendKey(d, tea.KeyMsg{Type: tea.KeyEsc})
	if d.InThreadInspector() {
		t.Fatal("Esc should close thread inspector")
	}
}

func TestAgentsDashSanitizes7BitAnd8BitEscapes(t *testing.T) {
	now := time.Date(2026, 11, 29, 14, 0, 0, 0, time.UTC)
	poison := []AgentSessionItem{{
		ID:       "bg-poison",
		Title:    "safe\x1b[31mred\x1b]0;pwn\x07\x9b31mraw\x9d0;pwn\x9c\u009b32mutf8\u202ebidi",
		WorkDir:  "/work/\x1b[33mrepo",
		Branch:   "feat/\x9b1mbranch",
		Status:   "running",
		Detached: true,
		LastLine: "out \x1b]52;c;YWJj\x07 clean",
		Subagents: []SubagentThread{{
			ID:     "sub-poison",
			Kind:   "explore\x1b[31m",
			Prompt: "check \x9d0;evil\x9c files",
			Status: "done",
			Steps:  []SubagentStep{{Seq: 1, Tool: "grep\x1b[1m", Summary: "hit\x07", Output: "\x9b31msecret\u202e"}},
			Output: "done \x1b[32mok",
		}},
		UpdatedAt: now,
	}}

	d := NewAgentsDash(nil,
		WithDashItems(poison),
		WithDashTheme(theme.Caps{NoColor: true}, theme.ModeDark),
		WithDashSize(100, 24),
		WithDashNow(func() time.Time { return now }),
	)

	checkClean := func(label, s string) {
		t.Helper()
		if strings.ContainsRune(s, 0x1b) {
			t.Errorf("%s leaked ESC byte:\n%q", label, s)
		}
		if strings.Contains(s, "\x9b") || strings.Contains(s, "\x9d") || strings.ContainsRune(s, '\u009b') || strings.ContainsRune(s, '\u202e') {
			t.Errorf("%s leaked 8-bit C1 or bidi rune:\n%q", label, s)
		}
		if strings.Contains(s, "pwn") || strings.Contains(s, "YWJj") || strings.Contains(s, "evil") {
			t.Errorf("%s leaked OSC payload:\n%s", label, s)
		}
	}

	checkClean("dashboard", d.View())
	d, _ = dashSendKey(d, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'t'}})
	checkClean("threads", d.View())
}

func TestAgentsDashLayoutAndThemes_80x24_160x40(t *testing.T) {
	now := time.Date(2026, 11, 29, 14, 0, 0, 0, time.UTC)
	items := sampleDashItems(now)
	sizes := [][2]int{{80, 24}, {160, 40}}
	configs := []struct {
		name  string
		caps  theme.Caps
		mode  theme.Mode
		ascii bool
	}{
		{"dark", theme.Caps{TrueColor: true}, theme.ModeDark, false},
		{"light", theme.Caps{TrueColor: true}, theme.ModeLight, false},
		{"nocolor", theme.Caps{NoColor: true}, theme.ModeDark, false},
		{"ascii", theme.Caps{NoColor: true}, theme.ModeDark, true},
	}

	for _, sz := range sizes {
		for _, cfg := range configs {
			t.Run(cfg.name, func(t *testing.T) {
				d := NewAgentsDash(nil,
					WithDashItems(items),
					WithDashTheme(cfg.caps, cfg.mode),
					WithDashSize(sz[0], sz[1]),
					WithDashASCII(cfg.ascii),
					WithDashNow(func() time.Time { return now }),
				)
				checkView := func(modeName, v string) {
					t.Helper()
					lines := strings.Split(v, "\n")
					if len(lines) > sz[1] {
						t.Errorf("%s %dx%d: height=%d exceeds %d", modeName, sz[0], sz[1], len(lines), sz[1])
					}
					for i, ln := range lines {
						if w := lipgloss.Width(ln); w > sz[0] {
							t.Errorf("%s %dx%d line %d width=%d exceeds %d: %q", modeName, sz[0], sz[1], i, w, sz[0], ln)
						}
					}
					if cfg.caps.NoColor && strings.ContainsRune(v, '\x1b') {
						t.Errorf("%s NO_COLOR leaked ANSI escape", modeName)
					}
					if cfg.ascii {
						for _, r := range v {
							if r > 0x7e && r != '\n' {
								t.Errorf("%s ASCII mode leaked non-ASCII rune %U", modeName, r)
								break
							}
						}
					}
				}

				checkView("list", d.View())

				// Expanded settled view.
				d, _ = dashSendKey(d, tea.KeyMsg{Type: tea.KeyTab})
				checkView("expanded", d.View())

				// Filter mode.
				d, _ = dashSendKey(d, tea.KeyMsg{Type: tea.KeyCtrlK})
				d = dashType(d, ":")
				checkView("filter", d.View())
				d, _ = dashSendKey(d, tea.KeyMsg{Type: tea.KeyEsc})

				// Snooze modal.
				d, _ = dashSendKey(d, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'z'}})
				checkView("snooze", d.View())
				d, _ = dashSendKey(d, tea.KeyMsg{Type: tea.KeyEsc})

				// Subagent thread inspector.
				d, _ = dashSendKey(d, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'t'}})
				checkView("threads", d.View())
			})
		}
	}
}
