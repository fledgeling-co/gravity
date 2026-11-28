package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/fledgeling-co/gravity/internal/theme"
)

// fakeSessionMgr is a deterministic SessionManager for ResumePicker unit tests.
type fakeSessionMgr struct {
	sessions  []SessionSummary
	lastCWD   bool
	lastQuery string
	listCalls int
}

func (f *fakeSessionMgr) CurrentID() string                     { return "cur-1" }
func (f *fakeSessionMgr) Title() string                         { return "Current" }
func (f *fakeSessionMgr) Rename(string) error                   { return nil }
func (f *fakeSessionMgr) Clear() error                          { return nil }
func (f *fakeSessionMgr) Resume(string) (string, error)         { return "resumed", nil }
func (f *fakeSessionMgr) Fork(int, string) (string, error)      { return "forked", nil }
func (f *fakeSessionMgr) Export(string, string) (string, error) { return "out.md", nil }
func (f *fakeSessionMgr) ContextBreakdown() ContextStats        { return ContextStats{} }

func (f *fakeSessionMgr) List(cwdOnly bool, query string) ([]SessionSummary, error) {
	f.listCalls++
	f.lastCWD = cwdOnly
	f.lastQuery = query
	q := strings.ToLower(strings.TrimSpace(query))
	var out []SessionSummary
	for _, s := range f.sessions {
		if cwdOnly && s.WorkDir != "/repo/alpha" {
			continue
		}
		if q != "" {
			hay := strings.ToLower(s.ID + " " + s.Title + " " + s.Branch + " " + s.WorkDir + " " + s.Outcome)
			if !strings.Contains(hay, q) {
				continue
			}
		}
		out = append(out, s)
	}
	return out, nil
}

func samplePickerSessions(now time.Time) []SessionSummary {
	return []SessionSummary{
		{
			ID:        "sess-alpha-1",
			Title:     "Fix OAuth PKCE flow",
			WorkDir:   "/repo/alpha",
			Branch:    "feat/oauth",
			Turns:     6,
			Outcome:   "done",
			UpdatedAt: now.Add(-5 * time.Minute),
		},
		{
			ID:        "sess-alpha-2",
			Title:     "Refactor SQLite query planner",
			WorkDir:   "/repo/alpha",
			Branch:    "main",
			Turns:     2,
			Outcome:   "error",
			UpdatedAt: now.Add(-2 * time.Hour),
		},
		{
			ID:        "sess-beta-1",
			Title:     "Build Kubernetes helm chart",
			WorkDir:   "/repo/beta",
			Branch:    "chore/helm",
			Turns:     11,
			Outcome:   "done",
			UpdatedAt: now.Add(-1 * time.Minute), // newer than alpha-1, but different workspace!
		},
	}
}

func updPicker(p ResumePicker, msg tea.Msg) (ResumePicker, tea.Cmd) {
	m, cmd := p.Update(msg)
	return m.(ResumePicker), cmd
}

func updForkPicker(p ForkTurnPicker, msg tea.Msg) (ForkTurnPicker, tea.Cmd) {
	m, cmd := p.Update(msg)
	return m.(ForkTurnPicker), cmd
}

// SESS-9, TUI-18: keyboard-only navigation, `a` workspace toggle, live search,
// current-workspace-first sorting, Enter select, and Esc cancel.
func TestResumePickerKeyboardToggleAndLiveSearch(t *testing.T) {
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	mgr := &fakeSessionMgr{sessions: samplePickerSessions(now)}

	p := NewResumePicker(mgr,
		WithPickerWorkspace("/repo/alpha"),
		WithPickerTheme(theme.Caps{NoColor: true}, theme.ModeDark),
		WithPickerSize(100, 24),
		WithPickerNow(func() time.Time { return now }),
	)

	// Starts in current workspace only (2 sessions).
	if p.AllWorkspaces() {
		t.Fatal("expected picker to default to current workspace only")
	}
	if got := len(p.Items()); got != 2 {
		t.Fatalf("initial items = %d, want 2", got)
	}

	// Pressing `a` toggles all workspaces and sorts current workspace first even though beta is newer!
	p, _ = updPicker(p, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("a")})
	if !p.AllWorkspaces() {
		t.Fatal("pressing 'a' should enable all workspaces")
	}
	items := p.Items()
	if len(items) != 3 {
		t.Fatalf("all-workspaces items = %d, want 3", len(items))
	}
	if items[0].WorkDir != "/repo/alpha" || items[1].WorkDir != "/repo/alpha" || items[2].WorkDir != "/repo/beta" {
		t.Fatalf("expected current workspace sessions first, got %+v", items)
	}

	// Press `/` to focus live search and type "helm" (including 'a' test separately!).
	p, _ = updPicker(p, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/")})
	if !p.SearchFocused() {
		t.Fatal("pressing '/' should focus live search")
	}
	for _, r := range "chart" {
		p, _ = updPicker(p, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	// Typing 'a' inside search ("chart") MUST NOT have toggled allWorkspaces off!
	if !p.AllWorkspaces() {
		t.Fatal("typing 'a' in search filter must not toggle workspace scope")
	}
	if got := len(p.Items()); got != 1 || p.Items()[0].ID != "sess-beta-1" {
		t.Fatalf("filtered items for 'chart' = %+v, want [sess-beta-1]", p.Items())
	}

	// Pressing Enter selects the filtered item immediately and emits ResumePickedMsg.
	p, cmd := updPicker(p, tea.KeyMsg{Type: tea.KeyEnter})
	sel, ok := p.Selected()
	if !ok || sel.ID != "sess-beta-1" || !p.Done() {
		t.Fatalf("Selected() = (%+v, %v), want sess-beta-1", sel, ok)
	}
	if cmd == nil {
		t.Fatal("expected ResumePickedMsg command on Enter")
	}
	if msg, ok := cmd().(ResumePickedMsg); !ok || msg.Session.ID != "sess-beta-1" {
		t.Fatalf("cmd() = %#v, want ResumePickedMsg{sess-beta-1}", msg)
	}

	// Esc cancels a fresh picker cleanly.
	p2 := NewResumePicker(mgr, WithPickerWorkspace("/repo/alpha"))
	p2, cancelCmd := updPicker(p2, tea.KeyMsg{Type: tea.KeyEsc})
	if !p2.Cancelled() || !p2.Done() {
		t.Fatal("Esc should cancel picker")
	}
	if cancelCmd == nil {
		t.Fatal("expected ResumeCancelledMsg command")
	}
	if _, ok := cancelCmd().(ResumeCancelledMsg); !ok {
		t.Fatalf("cancel cmd did not emit ResumeCancelledMsg")
	}
}

// SESS-9, TUI-3, TUI-17, TUI-18: deterministic width 80×24 and 160×40 layout
// verification across WCAG-AA Dark, WCAG-AA Light, NO_COLOR, and ASCII fallback.
func TestResumePickerResponsiveThemesAndNoColor(t *testing.T) {
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	sessions := samplePickerSessions(now)
	// Add extra rows to exercise viewport scrolling & pagination indicator.
	for i := 0; i < 12; i++ {
		sessions = append(sessions, SessionSummary{
			ID:        fmt.Sprintf("sess-extra-%02d", i),
			Title:     fmt.Sprintf("Extra workspace task number %d with a longer descriptive title", i),
			WorkDir:   "/repo/alpha",
			Branch:    fmt.Sprintf("feat/extra-%02d", i),
			Turns:     i + 1,
			Outcome:   "done",
			UpdatedAt: now.Add(-time.Duration(i+3) * time.Hour),
		})
	}

	themes := []struct {
		name  string
		caps  theme.Caps
		mode  theme.Mode
		ascii bool
	}{
		{"dark", theme.Caps{TrueColor: true}, theme.ModeDark, false},
		{"light", theme.Caps{TrueColor: true}, theme.ModeLight, false},
		{"no_color", theme.Caps{NoColor: true}, theme.ModeDark, false},
		{"no_color_ascii", theme.Caps{NoColor: true}, theme.ModeLight, true},
	}
	sizes := [][2]int{{80, 24}, {160, 40}}

	for _, th := range themes {
		for _, sz := range sizes {
			t.Run(fmt.Sprintf("%s_%dx%d", th.name, sz[0], sz[1]), func(t *testing.T) {
				p := NewResumePicker(nil,
					WithPickerSessions(sessions),
					WithPickerWorkspace("/repo/alpha"),
					WithPickerTheme(th.caps, th.mode),
					WithPickerSize(sz[0], sz[1]),
					WithPickerASCII(th.ascii),
					WithPickerNow(func() time.Time { return now }),
				)
				// Also toggle all workspaces so workspace column renders at 160x40.
				p.ToggleAllWorkspaces()
				view := p.View()
				if th.caps.NoColor && strings.ContainsRune(view, 0x1b) {
					t.Fatalf("NO_COLOR view must emit zero ANSI escape sequences:\n%q", view)
				}
				lines := strings.Split(view, "\n")
				if len(lines) > sz[1] {
					t.Fatalf("rendered %d lines, exceeds viewport height %d", len(lines), sz[1])
				}
				for i, line := range lines {
					if w := lipgloss.Width(line); w > sz[0] {
						t.Errorf("line %d width %d exceeds %d: %q", i, w, sz[0], line)
					}
				}
				plain := ansiRe.ReplaceAllString(view, "")
				for _, want := range []string{"resume session", "all workspaces", "Fix OAuth", "5m ago", "done"} {
					if !strings.Contains(plain, want) {
						t.Errorf("view missing %q:\n%s", want, plain)
					}
				}
				if th.ascii {
					if !strings.Contains(plain, "> ") || !strings.Contains(plain, "[ok]") {
						t.Errorf("ASCII mode missing fallback glyphs:\n%s", plain)
					}
				} else {
					if !strings.Contains(plain, "❯ ") {
						t.Errorf("Unicode mode missing selection glyph ❯:\n%s", plain)
					}
				}
			})
		}
	}
}

// SEC-3, SESS-8: hostile escape sequences in session metadata are neutralized.
func TestResumePickerSanitizesTerminalEscapes(t *testing.T) {
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	evil := []SessionSummary{{
		ID:        "sess-evil",
		Title:     "safe\x1b]0;pwned\x07\x1b]52;c;YWJj\x1b\\title",
		WorkDir:   "/tmp/\x1b[31mred\x1b[0m",
		Branch:    "main\x07\x1b[2J",
		Turns:     3,
		Outcome:   "done\x1b]0;x\x07",
		UpdatedAt: now,
	}}
	p := NewResumePicker(nil,
		WithPickerSessions(evil),
		WithPickerTheme(theme.Caps{NoColor: true}, theme.ModeDark),
		WithPickerSize(100, 24),
		WithPickerNow(func() time.Time { return now }),
	)
	view := p.View()
	if strings.ContainsAny(view, "\x1b\x07") {
		t.Fatalf("escape or BEL byte survived in picker output: %q", view)
	}
	if strings.Contains(view, "pwned") || strings.Contains(view, "YWJj") {
		t.Fatalf("OSC payload text survived in picker output: %q", view)
	}
	if !strings.Contains(view, "safetitle") {
		t.Fatalf("printable title text lost: %q", view)
	}
}

// SESS-10: `/fork --pick` turn picker navigation, search, selection, and rendering.
func TestForkTurnPickerInteractionAndLayout(t *testing.T) {
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	turns := []ForkTurnItem{
		{Turn: 1, Prompt: "inspect internal/session architecture", ToolCalls: 2, Outcome: "done", Time: now.Add(-20 * time.Minute)},
		{Turn: 2, Prompt: "add schema v2 migration\x1b]0;evil\x07", ToolCalls: 4, Outcome: "done", Time: now.Add(-10 * time.Minute)},
		{Turn: 3, Prompt: "write zip-slip security tests", ToolCalls: 1, Outcome: "error", Time: now.Add(-2 * time.Minute)},
	}

	fp := NewForkTurnPicker(turns,
		WithPickerTheme(theme.Caps{NoColor: true}, theme.ModeLight),
		WithPickerSize(80, 24),
		WithPickerNow(func() time.Time { return now }),
	)

	// Verify 80x24 and 160x40 fit strictly within terminal dimensions and strip escapes.
	for _, sz := range [][2]int{{80, 24}, {160, 40}} {
		fp, _ = updForkPicker(fp, tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
		v := fp.View()
		if strings.ContainsAny(v, "\x1b\x07") || strings.Contains(v, "evil") {
			t.Fatalf("%dx%d fork picker leaked escape sequence: %q", sz[0], sz[1], v)
		}
		lines := strings.Split(v, "\n")
		if len(lines) > sz[1] {
			t.Fatalf("%dx%d fork picker height %d > %d", sz[0], sz[1], len(lines), sz[1])
		}
		for i, line := range lines {
			if w := lipgloss.Width(line); w > sz[0] {
				t.Errorf("%dx%d line %d width %d > %d", sz[0], sz[1], i, w, sz[0])
			}
		}
	}

	// Default cursor starts at latest turn (3); move up once to select turn 2.
	fp, _ = updForkPicker(fp, tea.KeyMsg{Type: tea.KeyUp})
	fp, cmd := updForkPicker(fp, tea.KeyMsg{Type: tea.KeyEnter})
	sel, ok := fp.Selected()
	if !ok || sel.Turn != 2 {
		t.Fatalf("Selected turn = (%+v, %v), want turn 2", sel, ok)
	}
	if cmd == nil {
		t.Fatal("expected ForkTurnPickedMsg command")
	}
	if msg, ok := cmd().(ForkTurnPickedMsg); !ok || msg.Turn.Turn != 2 {
		t.Fatalf("cmd() = %#v, want ForkTurnPickedMsg{Turn: 2}", msg)
	}

	// Live search filters to turn 1.
	fp2 := NewForkTurnPicker(turns, WithPickerTheme(theme.Caps{NoColor: true}, theme.ModeDark))
	fp2, _ = updForkPicker(fp2, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/")})
	for _, r := range "architecture" {
		fp2, _ = updForkPicker(fp2, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	if got := fp2.Items(); len(got) != 1 || got[0].Turn != 1 {
		t.Fatalf("filtered fork turns = %+v, want [turn 1]", got)
	}
}

func TestWindowTitleCmdToggle(t *testing.T) {
	if cmd := WindowTitleCmd(false, "hello", "gravity"); cmd != nil {
		t.Fatal("disabled WindowTitleCmd should return nil")
	}
	if cmd := ClearWindowTitleCmd(false); cmd != nil {
		t.Fatal("disabled ClearWindowTitleCmd should return nil")
	}
	if cmd := WindowTitleCmd(true, "auth\x1b]0;bad\x07", "gravity"); cmd == nil {
		t.Fatal("enabled WindowTitleCmd should return a tea.Cmd")
	}
	if cmd := ClearWindowTitleCmd(true); cmd == nil {
		t.Fatal("enabled ClearWindowTitleCmd should return a tea.Cmd")
	}
}

// SESS-9: symlinked workspace paths (e.g. macOS /tmp -> /private/tmp) match
// canonicalized session WorkDirs in both current-workspace filtering and
// all-workspaces current-first sorting.
func TestResumePickerMatchesSymlinkedWorkspace(t *testing.T) {
	base := t.TempDir()
	realDir := filepath.Join(base, "real-repo")
	linkDir := filepath.Join(base, "link-repo")
	otherDir := filepath.Join(base, "other-repo")
	if err := os.MkdirAll(realDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(otherDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realDir, linkDir); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	canonReal, err := filepath.EvalSymlinks(realDir)
	if err != nil {
		canonReal = realDir
	}

	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	sessions := []SessionSummary{
		{ID: "sess-real", Title: "Current repo work", WorkDir: canonReal, UpdatedAt: now.Add(-10 * time.Minute)},
		{ID: "sess-other", Title: "Other repo work", WorkDir: otherDir, UpdatedAt: now.Add(-1 * time.Minute)},
	}

	p := NewResumePicker(nil,
		WithPickerSessions(sessions),
		WithPickerWorkspace(linkDir),
		WithPickerTheme(theme.Caps{NoColor: true}, theme.ModeDark),
		WithPickerNow(func() time.Time { return now }),
	)

	// Default cwd-only view must match sess-real through linkDir.
	items := p.Items()
	if len(items) != 1 || items[0].ID != "sess-real" {
		t.Fatalf("cwd-only symlink match = %+v, want [sess-real]", items)
	}

	// All-workspaces view must sort sess-real first even though sess-other is newer.
	p.ToggleAllWorkspaces()
	all := p.Items()
	if len(all) != 2 || all[0].ID != "sess-real" || all[1].ID != "sess-other" {
		t.Fatalf("all-workspaces symlink sort = %+v, want [sess-real, sess-other]", all)
	}
}
