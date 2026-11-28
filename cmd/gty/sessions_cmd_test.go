package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fledgeling-co/gravity/internal/cli"
	"github.com/fledgeling-co/gravity/internal/errs"
	"github.com/fledgeling-co/gravity/internal/model"
	"github.com/fledgeling-co/gravity/internal/outcome"
	"github.com/fledgeling-co/gravity/internal/session"
	"github.com/fledgeling-co/gravity/internal/tui"
)

func seedCLISession(t *testing.T, root, id, wd, title, branch, prompt, resp string) {
	t.Helper()
	s, err := session.Create(root, id)
	if err != nil {
		t.Fatal(err)
	}
	if wd != "" {
		if err := s.RecordWorkDir(wd); err != nil {
			t.Fatal(err)
		}
	}
	if title != "" {
		if err := s.SetTitle(title); err != nil {
			t.Fatal(err)
		}
	}
	if branch != "" {
		if err := s.SetGitBranch(branch); err != nil {
			t.Fatal(err)
		}
	}
	if prompt != "" {
		_ = s.Append(session.Event{Type: session.EventUserTurn, Turn: 1, Data: map[string]any{"text": prompt}})
		_ = s.Append(session.Event{Type: session.EventModelDelta, Turn: 1, Data: map[string]any{"text": resp}})
		_ = s.Append(session.Event{Type: session.EventOutcome, Turn: 1, Data: map[string]any{"outcome": "done"}})
		hist, _ := json.Marshal([]model.Content{
			{Role: model.RoleUser, Parts: []model.Part{{Text: prompt}}},
			{Role: model.RoleModel, Parts: []model.Part{{Text: resp}}},
		})
		_ = s.SaveHistory(hist)
	}
	_ = s.Close()
}

func runSessionsCLI(t *testing.T, root, cwd string, args []string, launcher sessionResumeLauncher) (int, string, string) {
	t.Helper()
	inv, err := cli.Parse(append([]string{"sessions"}, args...))
	if err != nil {
		t.Fatalf("cli.Parse(%v): %v", args, err)
	}
	var out, errOut bytes.Buffer
	code := cmdSessionsV2In(root, cwd, inv, &out, &errOut, launcher)
	return code, out.String(), errOut.String()
}

// SESS-9, SESS-10: full CLI lifecycle for cmdSessionsV2 across all 10 subcommands.
func TestCmdSessionsV2Lifecycle(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())

	root := t.TempDir()
	wsA := t.TempDir()
	wsB := t.TempDir()

	seedCLISession(t, root, "sess-alpha", wsA, "Auth PKCE", "feat/auth",
		"implement PKCE with AIzaSyAbCdEfGhIjKlMnOpQrStUvWxYz0123456", "done implementing PKCE")
	seedCLISession(t, root, "sess-beta", wsB, "Helm charts", "main",
		"update kubernetes helm values", "updated helm chart")

	// 1. list (all vs --cwd vs --branch)
	code, out, errOut := runSessionsCLI(t, root, wsA, []string{"list"}, nil)
	if code != outcome.ExitDone || !strings.Contains(out, "sess-alpha") || !strings.Contains(out, "sess-beta") {
		t.Fatalf("list: code=%d out=%q err=%q", code, out, errOut)
	}
	code, out, _ = runSessionsCLI(t, root, wsA, []string{"list", "--cwd"}, nil)
	if code != outcome.ExitDone || !strings.Contains(out, "sess-alpha") || strings.Contains(out, "sess-beta") {
		t.Fatalf("list --cwd: code=%d out=%q", code, out)
	}

	// 2. describe (by title!)
	code, out, errOut = runSessionsCLI(t, root, wsA, []string{"describe", "Auth PKCE"}, nil)
	if code != outcome.ExitDone || !strings.Contains(out, "sess-alpha") || !strings.Contains(out, "feat/auth") {
		t.Fatalf("describe: code=%d out=%q err=%q", code, out, errOut)
	}

	// 3. search (FTS)
	code, out, _ = runSessionsCLI(t, root, wsA, []string{"search", "kubernetes", "helm"}, nil)
	if code != outcome.ExitDone || !strings.Contains(out, "sess-beta") || strings.Contains(out, "sess-alpha") {
		t.Fatalf("search: code=%d out=%q", code, out)
	}

	// 4. resume (resolves by title and invokes launcher directly)
	var launchedID string
	fakeLauncher := func(_, _ string, target session.Summary) int {
		launchedID = target.ID
		return outcome.ExitDone
	}
	code, _, errOut = runSessionsCLI(t, root, wsA, []string{"resume", "Auth PKCE"}, fakeLauncher)
	if code != outcome.ExitDone || launchedID != "sess-alpha" {
		t.Fatalf("resume by title: code=%d launched=%q err=%q", code, launchedID, errOut)
	}
	// resume with no arg picks newest resumable session in cwd.
	launchedID = ""
	code, _, errOut = runSessionsCLI(t, root, wsA, []string{"resume"}, fakeLauncher)
	if code != outcome.ExitDone || launchedID != "sess-alpha" {
		t.Fatalf("resume default cwd: code=%d launched=%q err=%q", code, launchedID, errOut)
	}

	// 5. fork
	code, out, errOut = runSessionsCLI(t, root, wsA, []string{"fork", "sess-alpha", "sess-alpha-fork", "--at-turn=1"}, nil)
	if code != outcome.ExitDone || !strings.Contains(out, "sess-alpha-fork") {
		t.Fatalf("fork: code=%d out=%q err=%q", code, out, errOut)
	}

	// 6. archive & unarchive
	code, out, errOut = runSessionsCLI(t, root, wsA, []string{"archive", "sess-beta"}, nil)
	if code != outcome.ExitDone || !strings.Contains(out, "archived session sess-beta") {
		t.Fatalf("archive: code=%d out=%q err=%q", code, out, errOut)
	}
	code, out, _ = runSessionsCLI(t, root, wsA, []string{"list"}, nil)
	if code != outcome.ExitDone || strings.Contains(out, "sess-beta") {
		t.Fatalf("archived session should be hidden from default list (code=%d):\n%s", code, out)
	}
	code, out, _ = runSessionsCLI(t, root, wsA, []string{"list", "--only-archived"}, nil)
	if code != outcome.ExitDone || !strings.Contains(out, "sess-beta") {
		t.Fatalf("list --only-archived missing sess-beta (code=%d):\n%s", code, out)
	}
	code, out, _ = runSessionsCLI(t, root, wsA, []string{"unarchive", "sess-beta"}, nil)
	if code != outcome.ExitDone || !strings.Contains(out, "unarchived session sess-beta") {
		t.Fatalf("unarchive: code=%d out=%q", code, out)
	}

	// 7. export (md & zip, verifying secret redaction)
	mdPath := filepath.Join(t.TempDir(), "transcript.md")
	code, out, errOut = runSessionsCLI(t, root, wsA, []string{"export", "sess-alpha", "--type=md", "--output=" + mdPath}, nil)
	if code != outcome.ExitDone || !strings.Contains(out, mdPath) {
		t.Fatalf("export md: code=%d out=%q err=%q", code, out, errOut)
	}
	mdBytes, err := os.ReadFile(mdPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(mdBytes), "AIzaSy") || !strings.Contains(string(mdBytes), "[redacted]") {
		t.Fatalf("exported markdown failed secret redaction:\n%s", mdBytes)
	}

	zipPath := filepath.Join(t.TempDir(), "portable.zip")
	code, out, errOut = runSessionsCLI(t, root, wsA, []string{"export", "sess-alpha", "--type=zip", "--output=" + zipPath}, nil)
	if code != outcome.ExitDone || !strings.Contains(out, zipPath) {
		t.Fatalf("export zip: code=%d out=%q err=%q", code, out, errOut)
	}

	// 8. import (valid zip + unsafe zip-slip refusal)
	code, out, errOut = runSessionsCLI(t, root, wsA, []string{"import", zipPath, "--id=sess-imported"}, nil)
	if code != outcome.ExitDone || !strings.Contains(out, "imported session sess-imported") {
		t.Fatalf("import valid zip: code=%d out=%q err=%q", code, out, errOut)
	}

	evilZip := filepath.Join(t.TempDir(), "evil.zip")
	var zbuf bytes.Buffer
	zw := zip.NewWriter(&zbuf)
	w1, _ := zw.Create("meta.json")
	_, _ = w1.Write([]byte(`{"id":"evil","schema":2}`))
	w2, _ := zw.Create("../escape.txt")
	_, _ = w2.Write([]byte("pwned"))
	_ = zw.Close()
	_ = os.WriteFile(evilZip, zbuf.Bytes(), 0o600)

	code, _, errOut = runSessionsCLI(t, root, wsA, []string{"import", evilZip}, nil)
	if code != outcome.ExitError || !strings.Contains(errOut, string(errs.ReasonSessionImportUnsafe)) {
		t.Fatalf("import unsafe zip: code=%d err=%q, want SESSION_IMPORT_UNSAFE", code, errOut)
	}

	// 9. delete (removes unlocked; refuses locked)
	code, out, errOut = runSessionsCLI(t, root, wsA, []string{"delete", "sess-alpha-fork"}, nil)
	if code != outcome.ExitDone || !strings.Contains(out, "deleted session sess-alpha-fork") {
		t.Fatalf("delete: code=%d out=%q err=%q", code, out, errOut)
	}

	locked, err := session.Open(root, "sess-beta")
	if err != nil {
		t.Fatal(err)
	}
	defer locked.Close()
	code, _, errOut = runSessionsCLI(t, root, wsA, []string{"delete", "sess-beta"}, nil)
	if code != outcome.ExitError || !strings.Contains(errOut, string(errs.ReasonSessionLocked)) {
		t.Fatalf("delete locked session: code=%d err=%q, want SESSION_LOCKED", code, errOut)
	}

	// 10. unknown subcommand -> ExitUsage
	code, _, _ = runSessionsCLI(t, root, wsA, []string{"bogus"}, nil)
	if code != outcome.ExitUsage {
		t.Fatalf("unknown subcommand code=%d, want ExitUsage", code)
	}

	// 11. cmdSessionsV2 default-root entrypoint smoke check against isolated XDG_STATE_HOME.
	seedCLISession(t, session.DefaultRoot(), "default-root-sess", wsA, "Default Root", "main", "hi", "hello")
	var defOut bytes.Buffer
	defInv, err := cli.Parse([]string{"sessions", "list"})
	if err != nil {
		t.Fatal(err)
	}
	if got := cmdSessionsV2(defInv, &defOut); got != outcome.ExitDone || !strings.Contains(defOut.String(), "default-root-sess") {
		t.Fatalf("cmdSessionsV2(list): code=%d out=%q", got, defOut.String())
	}
}

// SESS-7..10: standalone tests for sessionManagerAdapter implementing tui.SessionManager.
func TestSessionManagerAdapterStandalone(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())

	root := t.TempDir()
	ws := t.TempDir()
	otherWS := t.TempDir()

	// Seed an earlier resumable session in ws and another in otherWS.
	seedCLISession(t, root, "prev-sess", ws, "Previous work", "feat/prev",
		"fix flaky test", "fixed flaky test")
	seedCLISession(t, root, "other-sess", otherWS, "Other repo work", "main",
		"unrelated task", "done")

	convo := newTuiConvo(ws)
	t.Cleanup(convo.closeSession)
	active, err := session.Create(root, "live-sess")
	if err != nil {
		t.Fatal(err)
	}
	_ = active.RecordWorkDir(ws)
	_ = active.Append(session.Event{Type: session.EventUserTurn, Turn: 1, Data: map[string]any{"text": "current prompt"}})
	convo.setSession(active)
	convo.begin()
	convo.commit([]model.Content{
		{Role: model.RoleUser, Parts: []model.Part{{Text: "current prompt"}}},
		{Role: model.RoleModel, Parts: []model.Part{{Text: "current answer"}}},
	})

	var mgr tui.SessionManager = newSessionManagerAdapter(root, ws, convo)
	adapter := mgr.(*sessionManagerAdapter)

	if mgr.CurrentID() != "live-sess" {
		t.Fatalf("CurrentID() = %q, want live-sess", mgr.CurrentID())
	}

	// Rename persists atomically and updates Title().
	if err := mgr.Rename("Auth \x1b]0;bad\x07cleanup"); err != nil {
		t.Fatalf("Rename: %v", err)
	}
	if got := mgr.Title(); got != "Auth cleanup" {
		t.Fatalf("Title() = %q, want 'Auth cleanup'", got)
	}
	if err := mgr.Rename("   "); err == nil {
		t.Fatal("Rename('') should fail")
	}

	// List respects cwdOnly & query.
	local, err := mgr.List(true, "")
	if err != nil || len(local) != 2 {
		t.Fatalf("List(cwdOnly=true) = %+v, err=%v (want 2)", local, err)
	}
	all, err := mgr.List(false, "")
	if err != nil || len(all) != 3 {
		t.Fatalf("List(cwdOnly=false) = %+v, err=%v (want 3)", all, err)
	}
	queried, err := mgr.List(false, "unrelated")
	if err != nil || len(queried) != 1 || queried[0].ID != "other-sess" {
		t.Fatalf("List(query='unrelated') = %+v, err=%v", queried, err)
	}

	// Turns exposes turn list for `/fork --pick`.
	turns, err := adapter.Turns()
	if err != nil || len(turns) != 1 || turns[0].Turn != 1 {
		t.Fatalf("Turns() = %+v, err=%v", turns, err)
	}

	// Fork branches the active session.
	note, err := mgr.Fork(1, "live-branch")
	if err != nil || !strings.Contains(note, "live-branch") {
		t.Fatalf("Fork = (%q, %v)", note, err)
	}

	// Export writes redacted Markdown and Zip.
	mdOut, err := mgr.Export("md", filepath.Join(t.TempDir(), "active.md"))
	if err != nil {
		t.Fatalf("Export(md): %v", err)
	}
	if b, err := os.ReadFile(mdOut); err != nil || !strings.Contains(string(b), "Auth cleanup") {
		t.Fatalf("Export(md) contents invalid: err=%v body=%q", err, b)
	}
	zipOut, err := mgr.Export("zip", filepath.Join(t.TempDir(), "active.zip"))
	if err != nil {
		t.Fatalf("Export(zip): %v", err)
	}
	if fi, err := os.Stat(zipOut); err != nil || fi.Size() == 0 {
		t.Fatalf("Export(zip) missing or empty: err=%v", err)
	}

	// ContextBreakdown returns real computed token accounting.
	stats := mgr.ContextBreakdown()
	if stats.SystemTokens <= 0 || stats.CoreToolTokens <= 0 || stats.HistoryTokens <= 0 || stats.BudgetTokens <= 0 {
		t.Fatalf("ContextBreakdown() expected real positive buckets, got %+v", stats)
	}
	if stats.TotalTokens != stats.SystemTokens+stats.CoreToolTokens+stats.HistoryTokens {
		t.Fatalf("TotalTokens mismatch: %+v", stats)
	}

	// Resume switches active session by title, restores history, and releases prior lock.
	resNote, err := mgr.Resume("Previous work")
	if err != nil || !strings.Contains(resNote, "Previous work") {
		t.Fatalf("Resume('Previous work') = (%q, %v)", resNote, err)
	}
	if mgr.CurrentID() != "prev-sess" {
		t.Fatalf("CurrentID after Resume = %q, want prev-sess", mgr.CurrentID())
	}
	if len(convo.history) != 2 || convo.history[0].Parts[0].Text != "fix flaky test" {
		t.Fatalf("history not restored after Resume: %+v", convo.history)
	}
	// Prior session's lock must be released.
	reopenPrev, err := session.Open(root, "live-sess")
	if err != nil || reopenPrev.ReadOnly {
		t.Fatalf("prior session still locked after Resume: err=%v ro=%v", err, reopenPrev != nil && reopenPrev.ReadOnly)
	}
	_ = reopenPrev.Close()

	// Resume refuses a session held by another writer with SESSION_LOCKED.
	otherLock, err := session.Open(root, "other-sess")
	if err != nil {
		t.Fatal(err)
	}
	defer otherLock.Close()
	_, err = mgr.Resume("other-sess")
	var ge *errs.Error
	if !errors.As(err, &ge) || ge.Reason != errs.ReasonSessionLocked {
		t.Fatalf("Resume locked session = %v, want SESSION_LOCKED", err)
	}

	// Clear resets history & rotates session cleanly.
	if err := mgr.Clear(); err != nil {
		t.Fatalf("Clear: %v", err)
	}
	if len(convo.history) != 0 || mgr.CurrentID() == "" || mgr.CurrentID() == "prev-sess" {
		t.Fatalf("Clear did not rotate session/reset history: id=%q hist=%d", mgr.CurrentID(), len(convo.history))
	}
}

// WS-6 / SEC-2: sessionManagerAdapter.Export scrubs literal secret values from
// workspace .env files via redactorFor(cwd) + rescanSecrets, and MODEL-2
// computeHistoryMarks treats [FunctionResponse, Text("<user_steering>")] as a
// tool-response continuation rather than a new top-level user turn.
func TestSessionManagerAdapterEnvSecretRedactionAndSteeringTurns(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())

	root := t.TempDir()
	ws := t.TempDir()
	envSecret := "WORKSPACE_DOTENV_LITERAL_SECRET_991122"
	if err := os.WriteFile(filepath.Join(ws, ".env"), []byte("APP_TOKEN="+envSecret+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	convo := newTuiConvo(ws)
	t.Cleanup(convo.closeSession)
	s, err := session.Create(root, "env-red-sess")
	if err != nil {
		t.Fatal(err)
	}
	_ = s.RecordWorkDir(ws)
	_ = s.Append(session.Event{Type: session.EventUserTurn, Turn: 1, Data: map[string]any{"text": "debug token " + envSecret}})
	convo.setSession(s)

	mgr := newSessionManagerAdapter(root, ws, convo)
	mdPath, err := mgr.Export("md", filepath.Join(t.TempDir(), "env.md"))
	if err != nil {
		t.Fatalf("Export(md): %v", err)
	}
	md, err := os.ReadFile(mdPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(md), envSecret) || !strings.Contains(string(md), "[redacted]") {
		t.Fatalf("workspace .env secret leaked into Export(md):\n%s", md)
	}

	// Verify computeHistoryMarks / countUserTurns with mixed [FunctionResponse, Text] steering turn.
	hist := []model.Content{
		{Role: model.RoleUser, Parts: []model.Part{{Text: "turn 1"}}},
		{Role: model.RoleModel, Parts: []model.Part{{FunctionCall: &model.FunctionCall{Name: "view_file"}}}},
		{Role: model.RoleUser, Parts: []model.Part{
			{FunctionResponse: &model.FunctionResponse{Name: "view_file", Response: map[string]any{"ok": true}}},
			{Text: "<user_steering>check edge case</user_steering>"},
		}},
		{Role: model.RoleModel, Parts: []model.Part{{Text: "turn 1 reply"}}},
		{Role: model.RoleUser, Parts: []model.Part{{Text: "turn 2"}}},
	}
	marks := computeHistoryMarks(hist)
	if len(marks) != 2 || marks[0] != 0 || marks[1] != 4 {
		t.Fatalf("computeHistoryMarks = %v, want [0 4] (steering tool-response must not start a new turn)", marks)
	}
}
