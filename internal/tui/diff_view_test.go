package tui

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/fledgeling-co/gravity/internal/redact"
	"github.com/fledgeling-co/gravity/internal/theme"
)

func updDiff(d DiffView, msg tea.Msg) (DiffView, tea.Cmd) {
	m, cmd := d.Update(msg)
	return m.(DiffView), cmd
}

func initDiffTestRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not found")
	}
	dir := t.TempDir()
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Diff Test",
			"GIT_AUTHOR_EMAIL=diff@example.com",
			"GIT_COMMITTER_NAME=Diff Test",
			"GIT_COMMITTER_EMAIL=diff@example.com",
			"GIT_TERMINAL_PROMPT=0",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	run("init", "-b", "main")
	// Write a 30-line file so we can generate 2 distinct hunks in one file.
	var lines []string
	for i := 1; i <= 30; i++ {
		lines = append(lines, fmt.Sprintf("line %02d original", i))
	}
	_ = os.WriteFile(filepath.Join(dir, "app.go"), []byte(strings.Join(lines, "\n")+"\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "staged.go"), []byte("package staged\n\nconst v = 1\n"), 0o644)
	run("add", "app.go", "staged.go")
	run("commit", "-m", "initial")

	// 1. Staged edit in staged.go (including a secret key shape to verify redaction).
	_ = os.WriteFile(filepath.Join(dir, "staged.go"), []byte("package staged\n\nconst v = 2\nconst k = \"AIzaSyAbCdEfGhIjKlMnOpQrStUvWxYz0123456\"\n"), 0o644)
	run("add", "staged.go")

	// 2. Unstaged two-hunk edit in app.go (lines 2 and 28).
	lines[1] = "line 02 updated"
	lines[27] = "line 28 updated"
	_ = os.WriteFile(filepath.Join(dir, "app.go"), []byte(strings.Join(lines, "\n")+"\n"), 0o644)

	// 3. Untracked file.
	_ = os.WriteFile(filepath.Join(dir, "notes.md"), []byte("new untracked file\n"), 0o644)

	return dir
}

// GIT-6, GIT-1: LoadGitDiff loads staged + unstaged + untracked changes with
// secret redaction, supports fold/scroll/hunk navigation, and `c` drafts a
// commit summary without ever running `git commit`.
func TestDiffViewLiveRepoNavigationFoldAndDraftNoCommit(t *testing.T) {
	ctx := context.Background()
	repo := initDiffTestRepo(t)

	headBefore, err := runReadOnlyGit(ctx, repo, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}

	dv, err := NewDiffViewFromRepo(ctx, repo,
		WithDiffTheme(theme.Caps{NoColor: true}, theme.ModeDark),
		WithDiffSize(100, 24),
	)
	if err != nil {
		t.Fatalf("NewDiffViewFromRepo: %v", err)
	}
	snap := dv.Snapshot()
	if len(snap.Files) != 3 || snap.StagedCount != 1 || snap.UnstagedCount != 1 || snap.UntrackedCount != 1 {
		t.Fatalf("unexpected diff snapshot counts: %+v", snap)
	}
	if snap.TotalAdded == 0 || snap.TotalRemoved == 0 {
		t.Fatalf("expected positive added/removed counts: +%d -%d", snap.TotalAdded, snap.TotalRemoved)
	}

	// Verify secret inside staged.go diff was redacted.
	view := dv.View()
	if strings.Contains(view, "AIzaSy") {
		t.Fatalf("secret leaked into DiffView:\n%s", view)
	}
	if !strings.Contains(view, "[redacted]") {
		t.Fatalf("expected [redacted] marker in DiffView:\n%s", view)
	}

	// Per-file collapse/expand via Enter.
	rowsExpanded := dv.RowCount()
	dv, _ = updDiff(dv, tea.KeyMsg{Type: tea.KeyEnter})
	if !dv.FileCollapsed(0) || dv.RowCount() >= rowsExpanded {
		t.Fatalf("Enter should collapse file 0: collapsed=%v rows=%d (was %d)", dv.FileCollapsed(0), dv.RowCount(), rowsExpanded)
	}
	dv, _ = updDiff(dv, tea.KeyMsg{Type: tea.KeyEnter})
	if dv.FileCollapsed(0) || dv.RowCount() != rowsExpanded {
		t.Fatalf("second Enter should re-expand file 0: collapsed=%v rows=%d", dv.FileCollapsed(0), dv.RowCount())
	}

	// Scrolling with j/k/PgDn/PgUp.
	dv, _ = updDiff(dv, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("j")})
	if dv.Cursor() != 1 {
		t.Fatalf("j moved cursor to %d, want 1", dv.Cursor())
	}
	dv, _ = updDiff(dv, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("k")})
	if dv.Cursor() != 0 {
		t.Fatalf("k moved cursor to %d, want 0", dv.Cursor())
	}

	// Hunk navigation `n` and `p` cycles through distinct hunks.
	dv, _ = updDiff(dv, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("n")})
	hunk1 := dv.Cursor()
	dv, _ = updDiff(dv, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("n")})
	hunk2 := dv.Cursor()
	if hunk2 <= hunk1 {
		t.Fatalf("second 'n' should advance to a later hunk: hunk1=%d hunk2=%d", hunk1, hunk2)
	}
	dv, _ = updDiff(dv, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("p")})
	if dv.Cursor() != hunk1 {
		t.Fatalf("'p' moved cursor to %d, want %d", dv.Cursor(), hunk1)
	}

	// Pressing `c` emits DiffCommitDraftMsg and NEVER commits (GIT-1).
	dv, draftCmd := updDiff(dv, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("c")})
	if draftCmd == nil {
		t.Fatal("pressing 'c' should emit DiffCommitDraftMsg command")
	}
	draftMsg, ok := draftCmd().(DiffCommitDraftMsg)
	if !ok || !strings.Contains(draftMsg.Prompt, "staged.go") || !strings.Contains(draftMsg.Prompt, "do NOT run git commit") {
		t.Fatalf("unexpected DiffCommitDraftMsg: %#v", draftMsg)
	}
	headAfter, _ := runReadOnlyGit(ctx, repo, "rev-parse", "HEAD")
	if headAfter != headBefore {
		t.Fatalf("GIT-1 VIOLATION: HEAD changed after pressing 'c': before=%s after=%s", headBefore, headAfter)
	}

	// Esc closes DiffView and emits DiffClosedMsg.
	dv, closeCmd := updDiff(dv, tea.KeyMsg{Type: tea.KeyEsc})
	if !dv.Closed() || closeCmd == nil {
		t.Fatal("Esc should close DiffView")
	}
	if _, ok := closeCmd().(DiffClosedMsg); !ok {
		t.Fatal("Esc cmd did not emit DiffClosedMsg")
	}
}

// GIT-6, TUI-3, TUI-17, TUI-18: deterministic 80×24 and 160×40 rendering in
// WCAG-AA Dark, WCAG-AA Light, NO_COLOR, and ASCII fallback.
func TestDiffViewResponsiveThemesAndNoColor(t *testing.T) {
	snap := MergeDiffFiles(
		[]DiffFile{{
			Path: "internal/auth/oauth.go", Status: "modified", Staged: true, Added: 2, Removed: 1,
			Hunks: []DiffHunk{{
				Header: "@@ -10,4 +10,5 @@ func Exchange()",
				Staged: true,
				Lines: []DiffLine{
					{Kind: ' ', Old: 10, New: 10, Text: "\tif token == \"\" {"},
					{Kind: '-', Old: 11, Text: "\t\treturn nil"},
					{Kind: '+', New: 11, Text: "\t\treturn errMissingToken"},
					{Kind: '+', New: 12, Text: "\t\t// verified"},
				},
			}},
		}},
		nil,
		[]DiffFile{{Path: "docs/notes.md", Status: "untracked", Unstaged: true, SizeBytes: 42}},
	)

	modes := []struct {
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

	for _, tc := range modes {
		for _, sz := range sizes {
			t.Run(fmt.Sprintf("%s_%dx%d", tc.name, sz[0], sz[1]), func(t *testing.T) {
				dv := NewDiffView(snap,
					WithDiffTheme(tc.caps, tc.mode),
					WithDiffSize(sz[0], sz[1]),
					WithDiffASCII(tc.ascii),
				)
				view := dv.View()
				if tc.caps.NoColor && strings.ContainsRune(view, 0x1b) {
					t.Fatalf("NO_COLOR DiffView emitted ANSI escape:\n%q", view)
				}
				lines := strings.Split(view, "\n")
				if len(lines) > sz[1] {
					t.Fatalf("height %d > viewport %d", len(lines), sz[1])
				}
				for i, line := range lines {
					if w := lipgloss.Width(line); w > sz[0] {
						t.Errorf("line %d width %d > %d: %q", i, w, sz[0], line)
					}
				}
				plain := ansiRe.ReplaceAllString(view, "")
				for _, want := range []string{"diff", "+2 -1", "internal/auth/oauth.go", "errMissingToken", "[untracked]"} {
					if !strings.Contains(plain, want) {
						t.Errorf("DiffView missing %q:\n%s", want, plain)
					}
				}
			})
		}
	}
}

// SEC-3: hostile 7-bit and 8-bit ANSI/OSC sequences in filenames and diff code
// lines are neutralized while preserving indentation.
func TestDiffViewSanitizesTerminalEscapesAndPreservesIndent(t *testing.T) {
	snap := MergeDiffFiles(nil, []DiffFile{{
		Path:     "bad\x1b]0;pwned\x07file.go",
		Status:   "modified",
		Unstaged: true,
		Added:    1,
		Hunks: []DiffHunk{{
			Header: "@@ -1,1 +1,2 @@ func \x1b]52;c;YWJj\x1b\\main()",
			Lines: []DiffLine{
				{Kind: '+', New: 2, Text: "    fmt.Println(\"\x1b[31mhi\x9b31m\x9d0;injected\x9c\")"},
			},
		}},
	}}, nil)

	dv := NewDiffView(snap,
		WithDiffTheme(theme.Caps{NoColor: true}, theme.ModeDark),
		WithDiffSize(100, 24),
	)
	view := dv.View()
	if strings.ContainsAny(view, "\x1b\x07") {
		t.Fatalf("escape or BEL byte survived in DiffView: %q", view)
	}
	if strings.Contains(view, "pwned") || strings.Contains(view, "YWJj") || strings.Contains(view, "injected") {
		t.Fatalf("OSC payload survived in DiffView:\n%s", view)
	}
	if !strings.Contains(view, "badfile.go") || !strings.Contains(view, "+     fmt.Println(\"hi\")") {
		t.Fatalf("indentation or printable diff line mangled:\n%s", view)
	}
}

// SEC-2: LoadGitDiffWithRedactor and ParseUnifiedDiffWithRedactor scrub custom
// literal workspace secrets (e.g. .env values) in addition to default patterns.
func TestDiffViewCustomLiteralRedactor(t *testing.T) {
	secret := "MY_WORKSPACE_CUSTOM_LITERAL_SECRET_778899"
	red := redact.New()
	red.AddLiteral(secret)

	rawDiff := "diff --git a/cfg.go b/cfg.go\n--- a/cfg.go\n+++ b/cfg.go\n@@ -1,1 +1,2 @@ func init() // " + secret + "\n const a = 1\n+const tok = \"" + secret + "\"\n"
	files := ParseUnifiedDiffWithRedactor(rawDiff, false, red)
	if len(files) != 1 || len(files[0].Hunks) != 1 {
		t.Fatalf("unexpected parsed diff: %+v", files)
	}
	if strings.Contains(files[0].Hunks[0].Header, secret) || !strings.Contains(files[0].Hunks[0].Header, "[redacted]") {
		t.Fatalf("hunk header did not redact custom secret: %q", files[0].Hunks[0].Header)
	}
	if strings.Contains(files[0].Hunks[0].Lines[1].Text, secret) || !strings.Contains(files[0].Hunks[0].Lines[1].Text, "[redacted]") {
		t.Fatalf("diff line did not redact custom secret: %q", files[0].Hunks[0].Lines[1].Text)
	}

	// End-to-end live repo LoadGitDiffWithRedactor check.
	ctx := context.Background()
	repo := initDiffTestRepo(t)
	_ = os.WriteFile(filepath.Join(repo, "app.go"), []byte("package app\nconst secret = \""+secret+"\"\n"), 0o644)
	dv, err := NewDiffViewFromRepoWithRedactor(ctx, repo, red,
		WithDiffTheme(theme.Caps{NoColor: true}, theme.ModeDark),
		WithDiffSize(100, 24),
	)
	if err != nil {
		t.Fatalf("NewDiffViewFromRepoWithRedactor: %v", err)
	}
	view := dv.View()
	if strings.Contains(view, secret) {
		t.Fatalf("custom literal secret leaked into LoadGitDiffWithRedactor view:\n%s", view)
	}
	if !strings.Contains(view, "[redacted]") {
		t.Fatalf("expected [redacted] in LoadGitDiffWithRedactor view:\n%s", view)
	}
}

// Regression b6-012: runReadOnlyGit must disable core.fsmonitor and hooksPath,
// filter secret env vars (never inheriting GEMINI_API_KEY), and bound stdout
// and stderr buffering.
func TestRunReadOnlyGitHardeningEnvAndBounds(t *testing.T) {
	// 1. Hardened args include core.fsmonitor=false & core.hooksPath=/dev/null.
	args := readOnlyGitArgs("/tmp/repo", "status", "--porcelain=v1")
	joined := strings.Join(args, " ")
	for _, want := range []string{"-c core.fsmonitor=false", "-c core.hooksPath=/dev/null", "-C /tmp/repo"} {
		if !strings.Contains(joined, want) {
			t.Errorf("readOnlyGitArgs missing %q: %v", want, args)
		}
	}

	// 2. Secret env vars are filtered out while GIT_TERMINAL_PROMPT=0 is present.
	t.Setenv("GEMINI_API_KEY", "AIzaSySuperSecretKeyValue1234567890")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY")
	env := readOnlyGitEnv()
	hasNoPrompt := false
	for _, kv := range env {
		if strings.HasPrefix(kv, "GEMINI_API_KEY=") || strings.HasPrefix(kv, "AWS_SECRET_ACCESS_KEY=") {
			t.Fatalf("secret env var leaked into readOnlyGitEnv: %q", kv)
		}
		if kv == "GIT_TERMINAL_PROMPT=0" {
			hasNoPrompt = true
		}
	}
	if !hasNoPrompt {
		t.Fatalf("readOnlyGitEnv missing GIT_TERMINAL_PROMPT=0: %v", env)
	}

	// 3. Malicious core.fsmonitor in .git/config must NEVER execute on LoadGitDiff.
	ctx := context.Background()
	repo := initDiffTestRepo(t)
	marker := filepath.Join(t.TempDir(), "fsmonitor-ran")
	cfgCmd := exec.Command("git", "-C", repo, "config", "core.fsmonitor", "sh -c 'touch "+marker+"'")
	if out, err := cfgCmd.CombinedOutput(); err != nil {
		t.Fatalf("git config core.fsmonitor failed: %v\n%s", err, out)
	}
	if _, err := LoadGitDiff(ctx, repo); err != nil {
		t.Fatalf("LoadGitDiff with malicious core.fsmonitor failed: %v", err)
	}
	if _, statErr := os.Stat(marker); statErr == nil {
		t.Fatal("malicious core.fsmonitor executed during LoadGitDiff!")
	}

	// 4. Bounded stdout/stderr prevents unbounded memory growth on large diffs.
	large := strings.Repeat("line of diff output 0123456789abcdef\n", 4000)
	if err := os.WriteFile(filepath.Join(repo, "app.go"), []byte(large), 0o644); err != nil {
		t.Fatal(err)
	}
	capped, err := runReadOnlyGitWithLimit(ctx, repo, 1024, 256, "diff", "--no-color", "--no-ext-diff", "--no-textconv")
	if err != nil {
		t.Fatalf("runReadOnlyGitWithLimit failed: %v", err)
	}
	if len(capped) > 1024 {
		t.Fatalf("bounded git diff exceeded 1024-byte cap: got %d bytes", len(capped))
	}
	if len(capped) != 1024 {
		t.Fatalf("expected truncated diff to hit 1024-byte cap, got %d bytes", len(capped))
	}
}
