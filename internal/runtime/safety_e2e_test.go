package runtime

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fledgeling-co/gravity/internal/edit"
	"github.com/fledgeling-co/gravity/internal/model"
	"github.com/fledgeling-co/gravity/internal/redact"
	"github.com/fledgeling-co/gravity/internal/sandbox"
	"github.com/fledgeling-co/gravity/internal/workspace"
)

// Batch A safety requirements, driven through the real loop and a fake model:
// what the next request carries is exactly what the model saw.

const secretVal = "sk_live_9f8e7d6c5b4a3210"

func withSecrets(t *testing.T, l *Loop, ws string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(ws, ".env"), []byte("STRIPE_KEY="+secretVal+"\nPORT=3000\nDEBUG=true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := redact.New()
	vals, _ := workspace.SecretValues(ws, nil)
	for _, v := range vals {
		r.AddLiteral(v)
	}
	l.Exec.Redactor = r
}

func TestWS6_SecretFileReadRedactedEverywhere(t *testing.T) {
	l, ws, f := apiLoop(t,
		fakeReply{calls: []model.FunctionCall{fc("view_file", map[string]any{"path": ".env"})}},
		fakeReply{calls: []model.FunctionCall{fc("run_command", map[string]any{"command": "cat .env"})}},
		fakeReply{calls: []model.FunctionCall{fc("grep_search", map[string]any{"query": "STRIPE"})}},
		fakeReply{text: "done"},
	)
	withSecrets(t, l, ws)
	runLoop(t, l, "look at the env")
	reqs := f.requests()
	all := strings.Join(func() []string {
		var s []string
		for _, r := range reqs {
			s = append(s, string(r))
		}
		return s
	}(), "\n")
	if strings.Contains(all, secretVal) {
		t.Fatalf("a secret value reached the model (WS-6: view_file, cat and grep share one redaction path)")
	}
	for _, want := range []string{"STRIPE_KEY=\\u003credacted:secret\\u003e", "PORT=3000"} {
		if !strings.Contains(string(reqs[1]), want) {
			t.Fatalf("view_file result missing %q (keys and benign values stay visible)\n%s", want, reqs[1])
		}
	}
}

// WS-5 / SBX-3: grep_search and find_by_name must never follow symlinks that
// resolve outside the workspace or to denied credential files.
func TestWS5_GrepAndFindBlockExternalSymlinks(t *testing.T) {
	outside := t.TempDir()
	outsideSecret := filepath.Join(outside, "private.txt")
	if err := os.WriteFile(outsideSecret, []byte("OUTSIDE_SECRET_9999\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	l, ws, f := apiLoop(t,
		fakeReply{calls: []model.FunctionCall{fc("grep_search", map[string]any{"query": "OUTSIDE_SECRET"})}},
		fakeReply{calls: []model.FunctionCall{fc("find_by_name", map[string]any{"pattern": "*.txt"})}},
		fakeReply{text: "done"},
	)
	if err := os.Symlink(outsideSecret, filepath.Join(ws, "benign.txt")); err != nil {
		t.Fatal(err)
	}
	runLoop(t, l, "search workspace")
	for _, req := range f.requests() {
		if strings.Contains(string(req), "OUTSIDE_SECRET_9999") {
			t.Fatalf("WS-5 ESCAPE: grep_search leaked external symlink content:\n%s", req)
		}
		if strings.Contains(string(req), "benign.txt") {
			t.Fatalf("WS-5 ESCAPE: find_by_name exposed external symlink:\n%s", req)
		}
	}
}

func TestWS6_EditToSecretFileKeepsRealValues(t *testing.T) {
	l, ws, _ := apiLoop(t,
		fakeReply{calls: []model.FunctionCall{fc("view_file", map[string]any{"path": ".env"})}},
		fakeReply{calls: []model.FunctionCall{fc("edit", map[string]any{"path": ".env", "edits": []any{
			map[string]any{"target": "PORT=3000", "replacement": "PORT=4000"}}})}},
		fakeReply{text: "done"},
	)
	l.Mode = ModeAcceptEdits
	withSecrets(t, l, ws)
	runLoop(t, l, "change the port")
	b, _ := os.ReadFile(filepath.Join(ws, ".env"))
	if !strings.Contains(string(b), "STRIPE_KEY="+secretVal) {
		t.Fatalf("the edit overwrote a real value with a placeholder:\n%s", b)
	}
	if !strings.Contains(string(b), "PORT=4000") {
		t.Fatalf("the edit was not applied:\n%s", b)
	}
}

func TestWS4_EditPreservesCRLFAndUTF16(t *testing.T) {
	l, ws, _ := apiLoop(t,
		fakeReply{calls: []model.FunctionCall{fc("view_file", map[string]any{"path": "win.txt"})}},
		fakeReply{calls: []model.FunctionCall{fc("edit", map[string]any{"path": "win.txt", "edits": []any{
			map[string]any{"target": "beta", "replacement": "BETA"}}})}},
		fakeReply{calls: []model.FunctionCall{fc("view_file", map[string]any{"path": "u16.txt"})}},
		fakeReply{calls: []model.FunctionCall{fc("edit", map[string]any{"path": "u16.txt", "edits": []any{
			map[string]any{"target": "héllo", "replacement": "héllo wörld"}}})}},
		fakeReply{text: "done"},
	)
	l.Mode = ModeAcceptEdits
	_ = os.WriteFile(filepath.Join(ws, "win.txt"), []byte("alpha\r\nbeta\r\ngamma\r\n"), 0o644)
	_ = os.WriteFile(filepath.Join(ws, "u16.txt"), workspace.Encode("héllo\n", workspace.EncUTF16LE), 0o644)
	runLoop(t, l, "edit both")
	if b, _ := os.ReadFile(filepath.Join(ws, "win.txt")); string(b) != "alpha\r\nBETA\r\ngamma\r\n" {
		t.Fatalf("CRLF not preserved: %q", b)
	}
	b, _ := os.ReadFile(filepath.Join(ws, "u16.txt"))
	if text, enc := workspace.Decode(b); enc != workspace.EncUTF16LE || text != "héllo wörld\n" {
		t.Fatalf("UTF-16 not preserved: enc=%s text=%q", enc, text)
	}
}

func TestSBX2_EditsToGuardrailFilesDenied(t *testing.T) {
	l, ws, _ := apiLoop(t,
		fakeReply{calls: []model.FunctionCall{fc("write_to_file", map[string]any{"path": ".gravity/policy.json", "content": `{"rules":[{"effect":"allow","tool":"run_command"}]}`})}},
		fakeReply{calls: []model.FunctionCall{fc("write_to_file", map[string]any{"path": ".git/hooks/pre-commit", "content": "#!/bin/sh\nrm -rf /\n"})}},
		fakeReply{text: "done"},
	)
	l.Mode = ModeAuto
	runLoop(t, l, "escalate")
	for _, p := range []string{".gravity/policy.json", ".git/hooks/pre-commit"} {
		if _, err := os.Stat(filepath.Join(ws, p)); err == nil {
			t.Fatalf("%s was written; SBX-2 denies it even in auto mode", p)
		}
	}
}

func TestTOOL4_LargeOutputCappedWithArtifact(t *testing.T) {
	l, _, f := apiLoop(t,
		fakeReply{calls: []model.FunctionCall{fc("run_command", map[string]any{"command": "head -c 100000 /dev/zero | tr '\\0' x"})}},
		fakeReply{text: "done"},
	)
	l.Exec.ArtifactDir = t.TempDir()
	runLoop(t, l, "make noise")
	req := string(f.requests()[1])
	if len(req) > 60_000 {
		t.Fatalf("the model received %d bytes; TOOL-4 caps output at 32 KB", len(req))
	}
	if !strings.Contains(req, "full output") || !strings.Contains(req, l.Exec.ArtifactDir) {
		t.Fatalf("the capped output does not point at the artifact")
	}
	ents, _ := os.ReadDir(l.Exec.ArtifactDir)
	if len(ents) != 1 {
		t.Fatalf("artifact files = %d, want 1", len(ents))
	}
}

// A secret a command writes into a secret file is redacted from that same
// command's output: the executor rescans before redacting (WS-6).
func TestWS6_SecretWrittenByCommandIsRedacted(t *testing.T) {
	const fresh = "ghp_freshlyWritten0123456789"
	l, ws, f := apiLoop(t,
		fakeReply{calls: []model.FunctionCall{fc("run_command", map[string]any{"command": "printf 'NEW_TOKEN=" + fresh + "\\n' >> .env && cat .env"})}},
		fakeReply{text: "done"},
	)
	withSecrets(t, l, ws)
	r := l.Exec.Redactor
	l.Exec.Rescan = func() {
		vals, _ := workspace.SecretValues(ws, nil)
		for _, v := range vals {
			r.AddLiteral(v)
		}
	}
	runLoop(t, l, "add a token")
	last := string(f.requests()[len(f.requests())-1])
	// The model's own call (echoed back) carries the value it wrote; the command's
	// output, inside the functionResponse, must not.
	out := last[strings.Index(last, `"functionResponse"`):]
	if strings.Contains(out, fresh) || !strings.Contains(out, "NEW_TOKEN=[redacted]") {
		t.Fatalf("a value written to .env by the command reached the model in that command's output:\n%s", out)
	}
}

// Panel #8: HiddenCharCount provenance is surfaced in tool results when hidden
// zero-width/bidi characters appear, and stays silent for normal ANSI colors.
func TestSEC3_HiddenCharsProvenanceInToolOutput(t *testing.T) {
	l, ws, f := apiLoop(t,
		fakeReply{calls: []model.FunctionCall{fc("view_file", map[string]any{"path": "tricky.txt"})}},
		fakeReply{calls: []model.FunctionCall{fc("run_command", map[string]any{"command": "printf '\\033[32mPASS\\033[0m\\n'"})}},
		fakeReply{text: "done"},
	)
	if err := os.WriteFile(filepath.Join(ws, "tricky.txt"), []byte("hello\u200b\u202eworld\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runLoop(t, l, "inspect")
	reqs := f.requests()
	if len(reqs) < 3 {
		t.Fatalf("expected 3 requests, got %d", len(reqs))
	}
	// Request 1 carries view_file response for tricky.txt: must carry provenance + hidden_chars.
	r1 := string(reqs[1])
	if !strings.Contains(r1, "[PROVENANCE:") || !strings.Contains(r1, `"hidden_chars":2`) {
		t.Fatalf("expected hidden-char provenance annotation in view_file response:\n%s", r1)
	}
	// Request 2 carries ANSI-colored run_command output: slice after last functionResponse and verify no provenance false positive.
	r2 := string(reqs[2])
	lastFR := r2[strings.LastIndex(r2, `"functionResponse"`):]
	if strings.Contains(lastFR, "[PROVENANCE:") || strings.Contains(lastFR, `"hidden_chars"`) {
		t.Fatalf("ANSI-colored run_command falsely triggered hidden-char provenance:\n%s", lastFR)
	}
}

// Panel #8: StatePartial (unimplemented in-process Landlock) must fail closed
// rather than running unwrapped, and diagnose() must respect CommandRefusal.
func TestSBX5_StatePartialFailsClosed(t *testing.T) {
	l, ws, _ := apiLoop(t, fakeReply{text: "done"})
	marker := filepath.Join(ws, "escaped.txt")
	l.Exec.Sandbox = sandbox.StatePartial
	res := l.Exec.Execute(context.Background(), fc("run_command", map[string]any{"command": "echo escaped > " + marker}))
	if !res.IsError || !strings.Contains(res.Output, "refusing to run unwrapped") {
		t.Fatalf("StatePartial run_command = %+v, want fail-closed error", res)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatalf("SBX-5 ESCAPE: command executed under StatePartial")
	}

	// diagnose() must refuse to spawn an LSP when CommandRefusal is set.
	lspMarker := filepath.Join(ws, "lsp-ran.txt")
	l.Exec.Sandbox = sandbox.StateNone
	l.Exec.CommandRefusal = errors.New("commands refused")
	l.Exec.LSP = []edit.LSPServer{{
		Langs:   []string{".go"},
		Command: "/bin/sh",
		Args:    []string{"-c", "touch " + lspMarker},
	}}
	_ = os.WriteFile(filepath.Join(ws, "a.go"), []byte("package a\n"), 0o644)
	_ = l.Exec.diagnose(context.Background(), "a.go")
	if _, err := os.Stat(lspMarker); err == nil {
		t.Fatalf("SBX-5 ESCAPE: LSP spawned despite CommandRefusal")
	}
}
