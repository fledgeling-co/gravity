package session

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fledgeling-co/gravity/internal/errs"
)

// ---------------------------------------------------------------------------
// SESS-8: Schema v2 metadata, v1->v2 migration, v3+ refusal, mutators, titles
// ---------------------------------------------------------------------------

func TestSchemaV2CreateAndMutators(t *testing.T) {
	root := t.TempDir()
	s, err := Create(root, "v2-meta")
	if err != nil {
		t.Fatal(err)
	}
	if s.Meta().Schema != 2 {
		t.Fatalf("new session schema = %d, want 2", s.Meta().Schema)
	}

	snooze := time.Date(2026, 12, 1, 9, 30, 0, 0, time.UTC)
	if err := s.Rename("Fix \x1b]0;pwn\x07auth AIzaSyAbCdEfGhIjKlMnOpQrStUvWxYz0123456"); err != nil {
		t.Fatalf("Rename: %v", err)
	}
	if err := s.SetGitBranch("feat/auth\x1b[31m"); err != nil {
		t.Fatalf("SetGitBranch: %v", err)
	}
	if err := s.SetArchived(true); err != nil {
		t.Fatalf("SetArchived: %v", err)
	}
	if err := s.SetSettled(true); err != nil {
		t.Fatalf("SetSettled: %v", err)
	}
	if err := s.SetSnoozed(snooze); err != nil {
		t.Fatalf("SetSnoozed: %v", err)
	}

	if strings.Contains(s.Title(), "AIzaSy") {
		t.Fatalf("secret leaked into session title: %q", s.Title())
	}
	if strings.ContainsAny(s.Title(), "\x1b\x07") || strings.Contains(s.Title(), "pwn") {
		t.Fatalf("escape sequence survived in title: %q", s.Title())
	}
	if s.GitBranch() != "feat/auth" {
		t.Fatalf("branch = %q, want feat/auth", s.GitBranch())
	}

	// Read-only second opener refuses every metadata mutator (SESS-5).
	ro, err := Open(root, "v2-meta")
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	if !ro.ReadOnly {
		t.Fatal("expected second open to be ReadOnly")
	}
	for name, merr := range map[string]error{
		"SetTitle":     ro.SetTitle("nope"),
		"Rename":       ro.Rename("nope"),
		"SetGitBranch": ro.SetGitBranch("main"),
		"SetArchived":  ro.SetArchived(false),
		"SetSettled":   ro.SetSettled(false),
		"SetSnoozed":   ro.SetSnoozed(time.Now()),
	} {
		var ge *errs.Error
		if !errors.As(merr, &ge) || ge.Reason != errs.ReasonSessionReadOnly {
			t.Errorf("%s on read-only = %v, want SESSION_READ_ONLY", name, merr)
		}
	}

	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	// Verify meta.json permissions (0600) and round-trip after reopen.
	fi, err := os.Stat(filepath.Join(root, "v2-meta", metaName))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("meta.json mode = %v (err %v), want 0600", fi.Mode().Perm(), err)
	}
	reopened, err := Open(root, "v2-meta")
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	m := reopened.Meta()
	if m.Schema != 2 || !m.Archived || !m.Settled || !m.SnoozedUntil.Equal(snooze) || m.GitBranch != "feat/auth" {
		t.Fatalf("reopened meta mismatch: %+v", m)
	}
	if !strings.Contains(m.Title, "Fix auth") || !strings.Contains(m.Title, "[redacted]") {
		t.Fatalf("reopened title = %q, want Fix auth with redacted secret", m.Title)
	}

	// Clearing snooze sets zero time and omits snoozed_until in JSON.
	if err := reopened.SetSnoozed(time.Time{}); err != nil {
		t.Fatal(err)
	}
	rawMeta, _ := os.ReadFile(filepath.Join(root, "v2-meta", metaName))
	if strings.Contains(string(rawMeta), "snoozed_until") {
		t.Fatalf("zero snoozed_until should be omitted from meta.json: %s", rawMeta)
	}
}

func TestMigrateV1ToV2AndRefuseV3(t *testing.T) {
	root := t.TempDir()
	v1Repo := t.TempDir()
	_ = os.MkdirAll(filepath.Join(v1Repo, ".git"), 0o755)
	_ = os.WriteFile(filepath.Join(v1Repo, ".git", "HEAD"), []byte("ref: refs/heads/legacy-branch\n"), 0o644)

	v1Dir := filepath.Join(root, "legacy-v1")
	if err := os.MkdirAll(v1Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(v1Dir, workdirName), []byte(v1Repo), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(v1Dir, metaName), []byte(`{"id":"legacy-v1","schema":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	v1Events := `{"seq":1,"type":"session_start","turn":0,"ts":"2026-11-01T00:00:00Z","data":{"schema":1}}` + "\n" +
		`{"seq":2,"type":"user_turn","turn":1,"ts":"2026-11-01T00:00:01Z","data":{"text":"Refactor auth with key AIzaSyAbCdEfGhIjKlMnOpQrStUvWxYz0123456\u001b]0;evil\u0007"}}` + "\n"
	if err := os.WriteFile(filepath.Join(v1Dir, logName), []byte(v1Events), 0o600); err != nil {
		t.Fatal(err)
	}

	s, err := Open(root, "legacy-v1")
	if err != nil {
		t.Fatalf("Open v1 session failed: %v", err)
	}
	defer s.Close()

	if s.Meta().Schema != 2 {
		t.Fatalf("migrated schema = %d, want 2", s.Meta().Schema)
	}
	if s.GitBranch() != "legacy-branch" {
		t.Fatalf("migrated git_branch = %q, want legacy-branch", s.GitBranch())
	}
	if strings.Contains(s.Title(), "AIzaSy") || strings.ContainsAny(s.Title(), "\x1b\x07") || strings.Contains(s.Title(), "evil") {
		t.Fatalf("migrated auto-title leaked secret or escape: %q", s.Title())
	}
	if !strings.Contains(s.Title(), "Refactor auth") {
		t.Fatalf("migrated title = %q, want auto-derived from first user turn", s.Title())
	}

	evs, err := s.Events()
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 3 || evs[2].Type != EventMigration || evs[2].Seq != 3 {
		t.Fatalf("expected contiguous EventMigration as event 3, got %+v", evs)
	}

	// Schema v3+ MUST be refused with SCHEMA_TOO_NEW (SESS-6).
	v3Dir := filepath.Join(root, "future-v3")
	if err := os.MkdirAll(v3Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(v3Dir, metaName), []byte(`{"id":"future-v3","schema":3}`), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = Open(root, "future-v3")
	var ge *errs.Error
	if !errors.As(err, &ge) || ge.Reason != errs.ReasonSchemaTooNew {
		t.Fatalf("Open v3 = %v, want SCHEMA_TOO_NEW", err)
	}

	// Read-only open of a locked v1 session must NOT mutate meta.json on disk.
	v1LockedDir := filepath.Join(root, "v1-locked")
	if err := os.MkdirAll(v1LockedDir, 0o700); err != nil {
		t.Fatal(err)
	}
	origMeta := `{"id":"v1-locked","schema":1}`
	if err := os.WriteFile(filepath.Join(v1LockedDir, metaName), []byte(origMeta), 0o600); err != nil {
		t.Fatal(err)
	}
	holder := &Session{ID: "v1-locked", Dir: v1LockedDir}
	if locked, lerr := holder.acquireLock(); lerr != nil || !locked {
		t.Fatalf("acquireLock: locked=%v err=%v", locked, lerr)
	}
	defer holder.Close()
	roV1, err := Open(root, "v1-locked")
	if err != nil {
		t.Fatalf("read-only Open of locked v1 failed: %v", err)
	}
	defer roV1.Close()
	if !roV1.ReadOnly || roV1.Meta().Schema != 1 {
		t.Fatalf("locked v1 open: ro=%v schema=%d, want ro=true schema=1", roV1.ReadOnly, roV1.Meta().Schema)
	}
	if diskMeta, _ := os.ReadFile(filepath.Join(v1LockedDir, metaName)); string(diskMeta) != origMeta {
		t.Fatalf("read-only open mutated v1 meta.json: %s", diskMeta)
	}
}

func TestSanitizeAndFormatWindowTitle(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"plain", "fix auth middleware", "fix auth middleware"},
		{"osc_bel", "hello\x1b]0;pwned\x07world", "helloworld"},
		{"osc_52_st", "copy\x1b]52;c;ZGF0YQ==\x1b\\done", "copydone"},
		{"osc_unterminated", "safe\x1b]0;injected", "safe"},
		{"csi_color", "fix \x1b[31mred\x1b[0m bug", "fix red bug"},
		{"c1_8bit", "a\x9b31mb\x9d0;evil\x9cc", "abc"},
		{"c1_utf8", "a\u009b31mb\u009d0;evil\u009cc", "abc"},
		{"unicode_kept", "Fix café — 日本語 ✓", "Fix café — 日本語 ✓"},
		{"dcs_seq", "ok\x1bP1$r0m\x1b\\end", "okend"},
		{"controls_ws", "line1\r\n\tline2\x00\x07\x7f", "line1 line2"},
		{"bidi_override", "abc\u202edef\u2066ghi\ufeff", "abcdefghi"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := SanitizeWindowTitle(tc.in)
			if got != tc.want {
				t.Errorf("SanitizeWindowTitle(%q) = %q, want %q", tc.in, got, tc.want)
			}
			for _, r := range got {
				if r < 0x20 || (r >= 0x7f && r <= 0x9f) {
					t.Errorf("control rune 0x%x remained in %q", r, got)
				}
			}
		})
	}

	if got := FormatWindowTitle("", "gravity"); got != "gty — gravity" {
		t.Errorf("FormatWindowTitle('', 'gravity') = %q", got)
	}
	if got := FormatWindowTitle("auth fix", ""); got != "gty — auth fix" {
		t.Errorf("FormatWindowTitle('auth fix', '') = %q", got)
	}
	if got := FormatWindowTitle("auth fix", "gravity"); got != "gty — auth fix · gravity" {
		t.Errorf("FormatWindowTitle('auth fix', 'gravity') = %q", got)
	}
	if got := FormatWindowTitle("", ""); got != "gty" {
		t.Errorf("FormatWindowTitle('', '') = %q", got)
	}
	if got := FormatWindowTitle("x\x1b]0;bad\x07", "repo\x07"); strings.ContainsAny(got, "\x1b\x07") || strings.Contains(got, "bad") {
		t.Errorf("FormatWindowTitle failed to sanitize: %q", got)
	}
}

func TestSanitizePathLongSpacesAndEscapeDefense(t *testing.T) {
	// Bug #3: paths > 150 chars with legitimate (including consecutive) spaces
	// must NOT be truncated or space-collapsed.
	longPath := "/private/var/folders/b3/hwz3nk4d1kz8x6mzk7qrbpsc0000gn/T/gty-live-p1-6-full-bv_ijaaa/My  Workspaces/nested-project-dir/state/gravity/worktrees/repo-live-wt-extra-long-suffix"
	if len([]rune(longPath)) <= 150 {
		t.Fatalf("test setup path too short: %d", len([]rune(longPath)))
	}
	if got := SanitizePath(longPath); got != longPath {
		t.Fatalf("SanitizePath truncated or altered long path:\ngot:  %q (len=%d)\nwant: %q (len=%d)", got, len(got), longPath, len(longPath))
	}

	// Hostile escape sequences, C0/C1 controls, tabs/newlines, and bidi overrides must be stripped.
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"osc_bel", "/tmp/dir\x1b]0;pwned\x07/sub", "/tmp/dir/sub"},
		{"osc_52_st", "/tmp/\x1b]52;c;ZGF0YQ==\x1b\\repo", "/tmp/repo"},
		{"csi_sgr", "/tmp/\x1b[31mred\x1b[0m/file", "/tmp/red/file"},
		{"c1_8bit_and_utf8", "/tmp/a\x9b2Jb\u009d0;evil\u009cc", "/tmp/abc"},
		{"c0_controls_and_tab_nl", "/tmp/ok\r\n\t\x00\x07\x7fdir", "/tmp/okdir"},
		{"bidi_and_line_sep", "/tmp/my  dir/\u202eevil\u2028\u2029\ufeffname", "/tmp/my  dir/evilname"},
		{"preserves_spaces", "/Users/alice/My  Projects/worktree 1", "/Users/alice/My  Projects/worktree 1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := SanitizePath(tc.in)
			if got != tc.want {
				t.Errorf("SanitizePath(%q) = %q, want %q", tc.in, got, tc.want)
			}
			for _, r := range got {
				if r < 0x20 || (r >= 0x7f && r <= 0x9f) || r == 0x2028 || r == 0x2029 {
					t.Errorf("control rune 0x%x remained in %q", r, got)
				}
			}
		})
	}
}

func TestDetectGitBranch(t *testing.T) {
	// Standard repo with .git/HEAD
	repo := t.TempDir()
	sub := filepath.Join(repo, "pkg", "sub")
	_ = os.MkdirAll(filepath.Join(repo, ".git"), 0o755)
	_ = os.MkdirAll(sub, 0o755)
	_ = os.WriteFile(filepath.Join(repo, ".git", "HEAD"), []byte("ref: refs/heads/feat/prd-v2-1a\n"), 0o644)
	if got := DetectGitBranch(sub); got != "feat/prd-v2-1a" {
		t.Fatalf("DetectGitBranch(sub) = %q, want feat/prd-v2-1a", got)
	}

	// Worktree with .git file pointing to gitdir
	wt := t.TempDir()
	gd := filepath.Join(t.TempDir(), "wt-gitdir")
	_ = os.MkdirAll(gd, 0o755)
	_ = os.WriteFile(filepath.Join(gd, "HEAD"), []byte("ref: refs/heads/worktree-branch\n"), 0o644)
	_ = os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: "+gd+"\n"), 0o644)
	if got := DetectGitBranch(wt); got != "worktree-branch" {
		t.Fatalf("DetectGitBranch(wt) = %q, want worktree-branch", got)
	}

	// Detached HEAD
	_ = os.WriteFile(filepath.Join(gd, "HEAD"), []byte("abcdef1234567890abcdef1234567890abcdef12\n"), 0o644)
	if got := DetectGitBranch(wt); got != "abcdef1" {
		t.Fatalf("DetectGitBranch(detached) = %q, want abcdef1", got)
	}
}

func TestDeleteSecurityAndLockGuard(t *testing.T) {
	root := t.TempDir()
	// Live locked session cannot be deleted.
	s, err := Create(root, "active-sess")
	if err != nil {
		t.Fatal(err)
	}
	err = Delete(root, "active-sess")
	var ge *errs.Error
	if !errors.As(err, &ge) || ge.Reason != errs.ReasonSessionLocked {
		t.Fatalf("Delete on locked session = %v, want SESSION_LOCKED", err)
	}
	_ = s.Close()
	if err := Delete(root, "active-sess"); err != nil {
		t.Fatalf("Delete after close failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "active-sess")); !os.IsNotExist(err) {
		t.Fatalf("session directory still exists after Delete")
	}

	// Traversal IDs and symlinked session dirs are refused.
	for _, bad := range []string{"", ".", "..", "../outside", "a/b", "a\\b", ".hidden"} {
		if err := Delete(root, bad); err == nil {
			t.Errorf("Delete(%q) succeeded, want error", bad)
		}
	}
	outside := t.TempDir()
	link := filepath.Join(root, "sym-sess")
	if err := os.Symlink(outside, link); err == nil {
		if err := Delete(root, "sym-sess"); err == nil {
			t.Fatal("Delete followed symlink, want refusal")
		}
		if _, err := os.Stat(outside); err != nil {
			t.Fatal("symlink target was deleted")
		}
	}
}

// ---------------------------------------------------------------------------
// SESS-9: Query, List, FTS SearchAll, ResolveSession, TurnSummary, Fork
// ---------------------------------------------------------------------------

func TestQueryListSearchAndResolve(t *testing.T) {
	root := t.TempDir()
	wsA := t.TempDir()
	wsB := t.TempDir()

	mk := func(id, wd, title, branch, prompt, outcomeStr string, archived bool, hist []byte) {
		t.Helper()
		s, err := Create(root, id)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.RecordWorkDir(wd); err != nil {
			t.Fatal(err)
		}
		if title != "" {
			_ = s.SetTitle(title)
		}
		if branch != "" {
			_ = s.SetGitBranch(branch)
		}
		_ = s.Append(Event{Type: EventUserTurn, Turn: 1, Data: map[string]any{"text": prompt}})
		_ = s.Append(Event{Type: EventToolCall, Turn: 1, Data: map[string]any{"name": "view_file", "args": map[string]any{"path": "main.go"}}})
		if outcomeStr != "" {
			_ = s.Append(Event{Type: EventOutcome, Turn: 1, Data: map[string]any{"outcome": outcomeStr}})
		}
		if len(hist) > 0 {
			_ = s.SaveHistory(hist)
		}
		if archived {
			_ = s.SetArchived(true)
		}
		_ = s.Close()
		time.Sleep(10 * time.Millisecond)
	}

	mk("20261128-aaa1", wsA, "Auth refactor", "feat/auth", "implement OAuth PKCE rate limiter", "done", false, nil)
	mk("20261128-aaa2", wsB, "Database pool", "main", "tune postgres connection pool", "done", false, nil)
	mk("20261128-bbb1", wsA, "Archived experiment", "exp/old", "old sandbox prototype", "interrupted", true, nil)

	// Default List excludes archived.
	active, err := List(root, Query{})
	if err != nil {
		t.Fatal(err)
	}
	if len(active) != 2 {
		t.Fatalf("active list len = %d, want 2", len(active))
	}
	// Default sort is UpdatedAt descending (aaa2 newest).
	if active[0].ID != "20261128-aaa2" {
		t.Fatalf("newest first = %q, want 20261128-aaa2", active[0].ID)
	}

	// Filter by WorkDir.
	onlyA, err := List(root, Query{WorkDir: wsA})
	if err != nil || len(onlyA) != 1 || onlyA[0].ID != "20261128-aaa1" {
		t.Fatalf("List(WorkDir=wsA) = %+v, err=%v", onlyA, err)
	}

	// OnlyArchived.
	arch, err := List(root, Query{OnlyArchived: true})
	if err != nil || len(arch) != 1 || arch[0].ID != "20261128-bbb1" {
		t.Fatalf("List(OnlyArchived) = %+v, err=%v", arch, err)
	}

	// Branch filter & title sort.
	br, err := List(root, Query{Branch: "FEAT/AUTH"})
	if err != nil || len(br) != 1 || br[0].ID != "20261128-aaa1" {
		t.Fatalf("List(Branch) = %+v, err=%v", br, err)
	}
	byTitle, err := List(root, Query{IncludeArchived: true, SortBy: SortTitle})
	if err != nil || len(byTitle) != 3 || byTitle[0].Title != "Archived experiment" {
		t.Fatalf("List(SortTitle) = %+v, err=%v", byTitle, err)
	}

	// FTS SearchAll with quoted phrase + multi-term AND.
	hits, err := SearchAll(root, Query{Text: `"rate limiter" oauth`})
	if err != nil || len(hits) != 1 || hits[0].Summary.ID != "20261128-aaa1" {
		t.Fatalf("SearchAll phrase+AND = %+v, err=%v", hits, err)
	}

	// ResolveSession: exact ID, prefix disambiguated by cwd, ambiguous prefix, exact title, substring title.
	if sum, err := ResolveSession(root, wsA, "20261128-aaa2"); err != nil || sum.ID != "20261128-aaa2" {
		t.Fatalf("ResolveSession exact ID = (%+v, %v)", sum, err)
	}
	// Prefix "20261128-aaa" matches aaa1 (wsA) and aaa2 (wsB): cwd=wsA disambiguates to aaa1!
	if sum, err := ResolveSession(root, wsA, "20261128-aaa"); err != nil || sum.ID != "20261128-aaa1" {
		t.Fatalf("ResolveSession prefix disambiguated by cwd = (%+v, %v)", sum, err)
	}
	// Without cwd, prefix "20261128-aaa" is ambiguous.
	if _, err := ResolveSession(root, "", "20261128-aaa"); err == nil {
		t.Fatal("expected ambiguous prefix error when cwd is empty")
	}
	// Exact title (case-insensitive).
	if sum, err := ResolveSession(root, wsA, "database pool"); err != nil || sum.ID != "20261128-aaa2" {
		t.Fatalf("ResolveSession exact title = (%+v, %v)", sum, err)
	}
	// Unique substring title.
	if sum, err := ResolveSession(root, wsA, "refactor"); err != nil || sum.ID != "20261128-aaa1" {
		t.Fatalf("ResolveSession substring title = (%+v, %v)", sum, err)
	}

	// Archived session is NOT offered by FindResumeCandidate.
	if err := SetArchived(root, "20261128-aaa1", true); err != nil {
		t.Fatal(err)
	}
	if cand, ok := FindResumeCandidate(root, wsA); ok {
		t.Fatalf("archived sessions must not be offered by FindResumeCandidate, got %+v", cand)
	}
}

func TestForkAtTurnPreservesHistoryAndMetadata(t *testing.T) {
	root := t.TempDir()
	ws := t.TempDir()
	s, err := Create(root, "fork-src")
	if err != nil {
		t.Fatal(err)
	}
	_ = s.RecordWorkDir(ws)
	_ = s.SetTitle("Multi-turn session")
	_ = s.SetGitBranch("feat/fork")
	_ = s.Append(Event{Type: EventUserTurn, Turn: 1, Data: map[string]any{"text": "first prompt"}})
	_ = s.Append(Event{Type: EventToolCall, Turn: 1, Data: map[string]any{"name": "view_file"}})
	_ = s.Append(Event{Type: EventOutcome, Turn: 1, Data: map[string]any{"outcome": "done"}})
	_ = s.Append(Event{Type: EventUserTurn, Turn: 2, Data: map[string]any{"text": "second prompt"}})
	_ = s.Append(Event{Type: EventOutcome, Turn: 2, Data: map[string]any{"outcome": "done"}})

	// Two turns in history.json, where turn 1 includes a tool call/response pair.
	hist := `[
		{"role":"user","parts":[{"text":"first prompt"}]},
		{"role":"model","parts":[{"functionCall":{"name":"view_file","args":{"path":"a.go"}}}]},
		{"role":"user","parts":[{"functionResponse":{"name":"view_file","response":{"output":"ok"}}}]},
		{"role":"model","parts":[{"text":"turn 1 answer"}]},
		{"role":"user","parts":[{"text":"second prompt"}]},
		{"role":"model","parts":[{"text":"turn 2 answer"}]}
	]`
	if err := s.SaveHistory([]byte(hist)); err != nil {
		t.Fatal(err)
	}

	turns, err := s.Turns()
	if err != nil || len(turns) != 2 || turns[0].ToolCalls != 1 || turns[1].Prompt != "second prompt" {
		t.Fatalf("Turns() = %+v, err=%v", turns, err)
	}
	_ = s.Close()

	// Fork at turn 1 keeps turn 1 + its balanced tool call/response, drops turn 2.
	forked, err := Fork(root, "fork-src", "fork-t1", 1)
	if err != nil {
		t.Fatal(err)
	}
	defer forked.Close()
	if forked.GitBranch() != "feat/fork" {
		t.Errorf("forked branch = %q, want feat/fork", forked.GitBranch())
	}
	if !strings.Contains(forked.Title(), "Multi-turn session") {
		t.Errorf("forked title = %q", forked.Title())
	}
	hBytes, ok := HistoryBytes(root, "fork-t1")
	if !ok {
		t.Fatal("forked session missing history.json")
	}
	var items []json.RawMessage
	if err := json.Unmarshal(hBytes, &items); err != nil {
		t.Fatal(err)
	}
	if len(items) != 4 {
		t.Fatalf("fork at turn 1 history items = %d, want 4 (balanced turn 1 with tool pair)", len(items))
	}
	if strings.Contains(string(hBytes), "second prompt") {
		t.Fatalf("turn 2 leaked into turn-1 fork history: %s", hBytes)
	}

	// Fork with atTurn=0 copies all turns.
	forkAll, err := Fork(root, "fork-src", "fork-all", 0)
	if err != nil {
		t.Fatal(err)
	}
	defer forkAll.Close()
	allTurns, _ := forkAll.Turns()
	if len(allTurns) != 2 {
		t.Fatalf("fork(atTurn=0) turns = %d, want 2", len(allTurns))
	}
}

// MODEL-2 / Wave 1C steering compatibility: a tool-response user turn that also
// carries trailing steering/context text ([FunctionResponse, Text("<user_steering>")])
// must NOT be treated as a new top-level user turn when counting turns or slicing
// history on Fork(atTurn), so FunctionCall/FunctionResponse pairing stays intact.
func TestForkAtTurnPreservesSteeringToolResponsePair(t *testing.T) {
	root := t.TempDir()
	s, err := Create(root, "steer-src")
	if err != nil {
		t.Fatal(err)
	}
	hist := `[
		{"role":"user","parts":[{"text":"turn one request"}]},
		{"role":"model","parts":[{"functionCall":{"name":"view_file","args":{"path":"a.go"}}}]},
		{"role":"user","parts":[
			{"functionResponse":{"name":"view_file","response":{"output":"package a"}}},
			{"text":"<user_steering>focus on error handling</user_steering>"}
		]},
		{"role":"model","parts":[{"text":"turn one answer with steering"}]},
		{"role":"user","parts":[{"text":"turn two request"}]},
		{"role":"model","parts":[{"text":"turn two answer"}]}
	]`
	if err := s.SaveHistory([]byte(hist)); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()

	// Both List() and ListTurns() must count 2 turns (not 3).
	sum, err := Inspect(root, "steer-src")
	if err != nil {
		t.Fatal(err)
	}
	if sum.Turns != 2 {
		t.Fatalf("Inspect turns = %d, want 2 (steering tool-response must not count as extra turn)", sum.Turns)
	}
	turns, err := ListTurns(root, "steer-src")
	if err != nil || len(turns) != 2 {
		t.Fatalf("ListTurns = %+v (err=%v), want 2 turns", turns, err)
	}

	// Fork at turn 1 must keep all 4 entries of turn 1 (including [FunctionResponse, Text]).
	forked, err := Fork(root, "steer-src", "steer-fork-t1", 1)
	if err != nil {
		t.Fatal(err)
	}
	defer forked.Close()
	hBytes, ok := HistoryBytes(root, "steer-fork-t1")
	if !ok {
		t.Fatal("forked session missing history.json")
	}
	var items []json.RawMessage
	if err := json.Unmarshal(hBytes, &items); err != nil {
		t.Fatal(err)
	}
	if len(items) != 4 {
		t.Fatalf("fork(atTurn=1) kept %d history items, want 4 (must not split FunctionCall/FunctionResponse+steering): %s", len(items), hBytes)
	}
	if !strings.Contains(string(hBytes), "focus on error handling") || strings.Contains(string(hBytes), "turn two request") {
		t.Fatalf("unexpected forked history: %s", hBytes)
	}
}

// ---------------------------------------------------------------------------
// SESS-10: Redacted Markdown & Zip Export + Zip-Slip Hardened Import
// ---------------------------------------------------------------------------

func TestExportMarkdownAndZipRedactsAllSecretsAndRoundTrips(t *testing.T) {
	root := t.TempDir()
	s, err := Create(root, "export-src")
	if err != nil {
		t.Fatal(err)
	}
	customSecret := "CUSTOM_SUPER_SECRET_TOKEN_987654"
	googleKey := "AIzaSyAbCdEfGhIjKlMnOpQrStUvWxYz0123456"
	ghToken := "ghp_1234567890abcdefghijklmnopqrstuv"

	_ = s.SetTitle("Deploy review " + customSecret)
	_ = s.SetGitBranch("release/v2")
	_ = s.RecordWorkDir(t.TempDir())
	_ = s.Append(Event{Type: EventUserTurn, Turn: 1, Data: map[string]any{"text": "check " + googleKey + " and " + customSecret}})
	_ = s.Append(Event{Type: EventToolCall, Turn: 1, Data: map[string]any{"name": "run_command", "args": map[string]any{"command": "echo " + ghToken}}})
	_ = s.Append(Event{Type: EventModelDelta, Turn: 1, Data: map[string]any{"text": "verified token " + customSecret}})
	_ = s.Append(Event{Type: EventOutcome, Turn: 1, Data: map[string]any{"outcome": "done"}})
	_ = s.SaveHistory([]byte(`[{"role":"user","parts":[{"text":"key ` + googleKey + ` and ` + customSecret + `"}]}]`))

	// Add an artifact file with a secret + a symlink inside artifacts/ (symlink must be skipped).
	artDir := filepath.Join(s.Dir, artifactsName)
	_ = os.MkdirAll(artDir, 0o700)
	_ = os.WriteFile(filepath.Join(artDir, "test.log"), []byte("log line "+ghToken+" "+customSecret+"\n"), 0o600)
	_ = os.Symlink("/etc/hosts", filepath.Join(artDir, "escape-link"))

	// Keep session open while exporting to prove live active session export works!
	defer s.Close()

	red := literalRedactor{v: customSecret}

	// 1. Markdown export
	mdPath := filepath.Join(t.TempDir(), "out.md")
	written, err := ExportMarkdownFile(root, "export-src", mdPath, red)
	if err != nil {
		t.Fatalf("ExportMarkdownFile: %v", err)
	}
	mdBytes, err := os.ReadFile(written)
	if err != nil {
		t.Fatal(err)
	}
	md := string(mdBytes)
	for _, secret := range []string{customSecret, googleKey, ghToken} {
		if strings.Contains(md, secret) {
			t.Fatalf("secret %q leaked into Markdown export:\n%s", secret, md)
		}
	}
	if !strings.Contains(md, "[redacted]") || !strings.Contains(md, "## Turn 1") || !strings.Contains(md, "release/v2") {
		t.Fatalf("Markdown export missing expected structure:\n%s", md)
	}
	if fi, err := os.Stat(written); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("Markdown export mode = %v, want 0600", fi.Mode().Perm())
	}

	// 2. Zip export
	zipPath := filepath.Join(t.TempDir(), "session.zip")
	writtenZip, err := ExportZipFile(root, "export-src", zipPath, red)
	if err != nil {
		t.Fatalf("ExportZipFile: %v", err)
	}

	// Verify zip entries contain zero secrets, zero lock file, zero symlink.
	zr, err := zip.OpenReader(writtenZip)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range zr.File {
		if f.Name == lockName || strings.Contains(f.Name, "escape-link") {
			t.Fatalf("zip must not include %q", f.Name)
		}
		rc, _ := f.Open()
		var buf bytes.Buffer
		_, _ = buf.ReadFrom(rc)
		_ = rc.Close()
		body := buf.String()
		for _, secret := range []string{customSecret, googleKey, ghToken} {
			if strings.Contains(body, secret) {
				t.Fatalf("secret %q leaked into zip entry %q:\n%s", secret, f.Name, body)
			}
		}
	}
	_ = zr.Close()

	// 3. Round-trip import into a clean root.
	importRoot := t.TempDir()
	sum, err := ImportZip(importRoot, writtenZip, ImportOptions{TargetID: "imported-1"})
	if err != nil {
		t.Fatalf("ImportZip: %v", err)
	}
	if sum.ID != "imported-1" || sum.GitBranch != "release/v2" || sum.Turns != 1 || sum.Outcome != "done" {
		t.Fatalf("imported summary mismatch: %+v", sum)
	}
	// Verify 0700 dir / 0600 files on imported session.
	importedDir := filepath.Join(importRoot, "imported-1")
	if fi, err := os.Stat(importedDir); err != nil || fi.Mode().Perm()&0o077 != 0 {
		t.Fatalf("imported dir perms = %o (err %v), want 0700", fi.Mode().Perm(), err)
	}
	artData, err := os.ReadFile(filepath.Join(importedDir, artifactsName, "test.log"))
	if err != nil {
		t.Fatalf("imported artifact missing: %v", err)
	}
	if strings.Contains(string(artData), ghToken) || !strings.Contains(string(artData), "[redacted]") {
		t.Fatalf("imported artifact redaction failed: %q", artData)
	}
}

func TestImportZipRejectsUnsafeArchives(t *testing.T) {
	validMeta := []byte(`{"id":"ok-sess","schema":2,"title":"safe"}`)

	type zipEntry struct {
		name string
		body []byte
		mode fs.FileMode
	}
	buildZip := func(t *testing.T, entries []zipEntry) []byte {
		t.Helper()
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		for _, e := range entries {
			hdr := &zip.FileHeader{Name: e.name, Method: zip.Deflate}
			if e.mode != 0 {
				hdr.SetMode(e.mode)
			} else {
				hdr.SetMode(0o600)
			}
			w, err := zw.CreateHeader(hdr)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := w.Write(e.body); err != nil {
				t.Fatal(err)
			}
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}

	cases := []struct {
		name    string
		entries []zipEntry
		opts    ImportOptions
	}{
		{
			name: "zip_slip_dotdot",
			entries: []zipEntry{
				{name: "meta.json", body: validMeta},
				{name: "../escaped.txt", body: []byte("pwn")},
			},
		},
		{
			name: "zip_slip_nested_dotdot",
			entries: []zipEntry{
				{name: "meta.json", body: validMeta},
				{name: "artifacts/../../escaped.txt", body: []byte("pwn")},
			},
		},
		{
			name: "absolute_path",
			entries: []zipEntry{
				{name: "meta.json", body: validMeta},
				{name: "/etc/passwd", body: []byte("pwn")},
			},
		},
		{
			name: "backslash_traversal",
			entries: []zipEntry{
				{name: "meta.json", body: validMeta},
				{name: `artifacts\..\..\evil.txt`, body: []byte("pwn")},
			},
		},
		{
			name: "windows_drive_path",
			entries: []zipEntry{
				{name: "meta.json", body: validMeta},
				{name: "C:/evil.txt", body: []byte("pwn")},
			},
		},
		{
			name: "symlink_entry",
			entries: []zipEntry{
				{name: "meta.json", body: validMeta},
				{name: "artifacts/link", body: []byte("/etc/passwd"), mode: os.ModeSymlink | 0o777},
			},
		},
		{
			name: "fifo_special_mode",
			entries: []zipEntry{
				{name: "meta.json", body: validMeta},
				{name: "artifacts/pipe", body: nil, mode: os.ModeNamedPipe | 0o600},
			},
		},
		{
			name: "disallowed_entry_script",
			entries: []zipEntry{
				{name: "meta.json", body: validMeta},
				{name: "evil.sh", body: []byte("#!/bin/sh\necho pwn\n")},
			},
		},
		{
			name: "disallowed_lock_file",
			entries: []zipEntry{
				{name: "meta.json", body: validMeta},
				{name: "lock", body: nil},
			},
		},
		{
			name: "duplicate_entry",
			entries: []zipEntry{
				{name: "meta.json", body: validMeta},
				{name: "meta.json", body: validMeta},
			},
		},
		{
			name: "missing_meta",
			entries: []zipEntry{
				{name: "events.jsonl", body: []byte(`{"seq":1,"type":"session_start"}` + "\n")},
			},
		},
		{
			name: "unsafe_meta_id_traversal",
			entries: []zipEntry{
				{name: "meta.json", body: []byte(`{"id":"../../pwned","schema":2}`)},
			},
		},
		{
			name: "oversized_single_entry",
			entries: []zipEntry{
				{name: "meta.json", body: validMeta},
				{name: "artifacts/big.log", body: bytes.Repeat([]byte("A"), 2048)},
			},
			opts: ImportOptions{MaxFileBytes: 1024},
		},
		{
			name: "oversized_total_archive",
			entries: []zipEntry{
				{name: "meta.json", body: validMeta},
				{name: "artifacts/a.log", body: bytes.Repeat([]byte("A"), 900)},
				{name: "artifacts/b.log", body: bytes.Repeat([]byte("B"), 900)},
			},
			opts: ImportOptions{MaxFileBytes: 1024, MaxTotalBytes: 1500},
		},
		{
			name: "too_many_entries",
			entries: []zipEntry{
				{name: "meta.json", body: validMeta},
				{name: "artifacts/1.txt", body: []byte("1")},
				{name: "artifacts/2.txt", body: []byte("2")},
				{name: "artifacts/3.txt", body: []byte("3")},
			},
			opts: ImportOptions{MaxEntries: 3},
		},
		{
			name: "corrupt_history_json",
			entries: []zipEntry{
				{name: "meta.json", body: validMeta},
				{name: "history.json", body: []byte("{not-an-array")},
			},
		},
		{
			name: "corrupt_events_single_line",
			entries: []zipEntry{
				{name: "meta.json", body: validMeta},
				{name: "events.jsonl", body: []byte("{corrupt-single-line")},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			parent := t.TempDir()
			root := filepath.Join(parent, "sessions")
			raw := buildZip(t, tc.entries)
			_, err := ImportZipReader(root, bytes.NewReader(raw), int64(len(raw)), tc.opts)
			var ge *errs.Error
			if !errors.As(err, &ge) || ge.Reason != errs.ReasonSessionImportUnsafe {
				t.Fatalf("ImportZipReader(%s) = %v, want SESSION_IMPORT_UNSAFE", tc.name, err)
			}
			// Verify no stray files were written outside or left staged in root.
			if ents, rerr := os.ReadDir(root); rerr == nil && len(ents) != 0 {
				t.Fatalf("unsafe import left artifacts in root: %v", ents)
			}
			if _, serr := os.Stat(filepath.Join(parent, "escaped.txt")); !os.IsNotExist(serr) {
				t.Fatalf("zip-slip wrote escaped.txt outside sessions root!")
			}
		})
	}

	// Real 33 MiB decompression-bomb check against production default MaxImportFileBytes (32 MiB).
	t.Run("default_32mib_ceiling", func(t *testing.T) {
		raw := buildZip(t, []zipEntry{
			{name: "meta.json", body: validMeta},
			{name: "artifacts/bomb.log", body: make([]byte, MaxImportFileBytes+1024)},
		})
		root := filepath.Join(t.TempDir(), "sessions")
		_, err := ImportZipReader(root, bytes.NewReader(raw), int64(len(raw)), ImportOptions{})
		var ge *errs.Error
		if !errors.As(err, &ge) || ge.Reason != errs.ReasonSessionImportUnsafe {
			t.Fatalf("33MiB entry import = %v, want SESSION_IMPORT_UNSAFE", err)
		}
	})

	// Schema v3 archive returns SCHEMA_TOO_NEW.
	t.Run("schema_v3_refused", func(t *testing.T) {
		raw := buildZip(t, []zipEntry{
			{name: "meta.json", body: []byte(`{"id":"v3-zip","schema":3}`)},
		})
		root := filepath.Join(t.TempDir(), "sessions")
		_, err := ImportZipReader(root, bytes.NewReader(raw), int64(len(raw)), ImportOptions{})
		var ge *errs.Error
		if !errors.As(err, &ge) || ge.Reason != errs.ReasonSchemaTooNew {
			t.Fatalf("v3 zip import = %v, want SCHEMA_TOO_NEW", err)
		}
	})

	// Schema v1 archive auto-migrates forward to v2 on import.
	t.Run("schema_v1_migrated", func(t *testing.T) {
		raw := buildZip(t, []zipEntry{
			{name: "meta.json", body: []byte(`{"id":"v1-zip","schema":1}`)},
			{name: "events.jsonl", body: []byte(`{"seq":1,"type":"user_turn","turn":1,"data":{"text":"hello from v1"}}` + "\n")},
		})
		root := filepath.Join(t.TempDir(), "sessions")
		sum, err := ImportZipReader(root, bytes.NewReader(raw), int64(len(raw)), ImportOptions{})
		if err != nil {
			t.Fatalf("v1 zip import failed: %v", err)
		}
		if sum.Schema != 2 || sum.Title != "hello from v1" {
			t.Fatalf("v1 zip import summary = %+v, want schema=2 title='hello from v1'", sum)
		}
	})
}
