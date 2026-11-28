package runtime

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fledgeling-co/gravity/internal/model"
	"github.com/fledgeling-co/gravity/internal/model/modeltest"
	"github.com/fledgeling-co/gravity/internal/outcome"
	"github.com/fledgeling-co/gravity/internal/sandbox"
)

// Panel #9: a workspace symlink pointing to .env or id_rsa must receive the
// exact same WS-6 redaction, value-preserving patch, and raw-key refusal as the
// underlying target across view_file, edit, write_to_file, and gemini_analyze.
func TestPanel9SymlinkSecretWS6Protection(t *testing.T) {
	ex, dir := newExec(t)
	ex.Sandbox = sandbox.StateNone
	envPath := filepath.Join(dir, ".env")
	if err := os.WriteFile(envPath, []byte("API_SECRET=super-secret-value-999\nPORT=8080\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(envPath, filepath.Join(dir, "config.txt")); err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(dir, "id_rsa")
	if err := os.WriteFile(keyPath, []byte("-----BEGIN PRIVATE KEY-----\nTOPSECRETKEYMATERIAL\n-----END PRIVATE KEY-----\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(keyPath, filepath.Join(dir, "notes.txt")); err != nil {
		t.Fatal(err)
	}

	// view_file on symlink -> .env must redact the secret value.
	res := ex.Execute(context.Background(), model.FunctionCall{Name: "view_file", Args: map[string]any{"path": "config.txt"}})
	if res.IsError {
		t.Fatalf("view_file config.txt error: %s", res.Output)
	}
	if strings.Contains(res.Output, "super-secret-value-999") {
		t.Fatalf("symlink view_file leaked .env value: %q", res.Output)
	}
	if !strings.Contains(res.Output, "API_SECRET=") {
		t.Fatalf("symlink view_file lost key structure: %q", res.Output)
	}

	// edit on symlink -> .env must preserve real secret value on disk.
	eres := ex.Execute(context.Background(), model.FunctionCall{Name: "edit", Args: map[string]any{
		"path": "config.txt",
		"edits": []any{map[string]any{
			"target":      "PORT=8080",
			"replacement": "PORT=9090",
		}},
	}})
	if eres.IsError {
		t.Fatalf("edit config.txt error: %s", eres.Output)
	}
	after, _ := os.ReadFile(envPath)
	if !strings.Contains(string(after), "API_SECRET=super-secret-value-999") || !strings.Contains(string(after), "PORT=9090") {
		t.Fatalf("symlink edit failed value-preserving rehydration: %q", string(after))
	}

	// write_to_file on symlink -> .env must preserve real secret values via secretPatch.
	wres := ex.Execute(context.Background(), model.FunctionCall{Name: "write_to_file", Args: map[string]any{
		"path":    "config.txt",
		"content": "API_SECRET=<redacted:secret>\nPORT=7070\n",
	}})
	if wres.IsError {
		t.Fatalf("write_to_file config.txt error: %s", wres.Output)
	}
	after2, _ := os.ReadFile(envPath)
	if !strings.Contains(string(after2), "API_SECRET=super-secret-value-999") || !strings.Contains(string(after2), "PORT=7070") {
		t.Fatalf("symlink write_to_file overwrote secret value: %q", string(after2))
	}

	// view_file & edit on symlink -> id_rsa must redact raw key and refuse edits.
	kview := ex.Execute(context.Background(), model.FunctionCall{Name: "view_file", Args: map[string]any{"path": "notes.txt"}})
	if strings.Contains(kview.Output, "TOPSECRETKEYMATERIAL") {
		t.Fatalf("symlink view_file leaked raw key material: %q", kview.Output)
	}
	kedit := ex.Execute(context.Background(), model.FunctionCall{Name: "edit", Args: map[string]any{
		"path":  "notes.txt",
		"edits": []any{map[string]any{"target": "a", "replacement": "b"}},
	}})
	if !kedit.IsError || !strings.Contains(kedit.Output, "raw key material") {
		t.Fatalf("symlink edit to id_rsa should refuse raw key edit, got isErr=%v out=%q", kedit.IsError, kedit.Output)
	}

	// gemini_analyze on symlink -> .env must be refused.
	ex.GemAPIKey = "dummy-key-for-refusal-check"
	ares := ex.Execute(context.Background(), model.FunctionCall{Name: "gemini_analyze", Args: map[string]any{
		"path":   "config.txt",
		"prompt": "inspect",
	}})
	if !ares.IsError || !strings.Contains(ares.Output, "secret-bearing") {
		t.Fatalf("gemini_analyze on symlink -> .env should refuse, got isErr=%v out=%q", ares.IsError, ares.Output)
	}
}

// Panel #9: CrossesSandbox must catch absolute home paths (/Users/, /home/, /root/).
func TestPanel9CrossesSandboxAbsoluteHomePaths(t *testing.T) {
	bwrapExec := &Executor{Sandbox: sandbox.StateBwrap}
	for _, cmd := range []string{
		"cat /Users/alice/.git-credentials",
		"head -n 5 /home/bob/.netrc",
		"cat /root/.ssh/id_rsa",
	} {
		if !ShouldReviewAutoCommand(bwrapExec, false, cmd) {
			t.Errorf("ShouldReviewAutoCommand(%q) = false, want true", cmd)
		}
	}
	if ShouldReviewAutoCommand(bwrapExec, false, "go test ./...") {
		t.Errorf("safe workspace command should not trigger crossing review")
	}
}

// Panel #9: a stream ending without a FinishReason must not be reported Done.
func TestPanel9MissingFinishReasonReturnsError(t *testing.T) {
	l, _ := newLoop(t, []modeltest.Turn{
		{Parts: []model.Part{{Text: "partial text cut off mid-stream"}}, FinishReason: ""},
	})
	res, err := l.Run(context.Background(), "read-only question")
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome != outcome.Error || !strings.Contains(res.Reason, "finish reason") {
		t.Fatalf("missing finish reason = %q (%q), want error mentioning finish reason", res.Outcome, res.Reason)
	}
}

// Panel #9: SAFETY / MALFORMED_FUNCTION_CALL finish reasons produce typed outcomes.
func TestPanel9AbnormalFinishReasons(t *testing.T) {
	l1, _ := newLoop(t, []modeltest.Turn{
		{Parts: []model.Part{{Text: ""}}, FinishReason: "SAFETY"},
	})
	res1, _ := l1.Run(context.Background(), "prompt")
	if res1.Outcome != outcome.Blocked || !strings.Contains(res1.Reason, "SAFETY") {
		t.Fatalf("SAFETY outcome = %q (%q), want blocked", res1.Outcome, res1.Reason)
	}

	l2, _ := newLoop(t, []modeltest.Turn{
		{Parts: []model.Part{{Text: ""}}, FinishReason: "MALFORMED_FUNCTION_CALL"},
	})
	res2, _ := l2.Run(context.Background(), "prompt")
	if res2.Outcome != outcome.Error || !strings.Contains(res2.Reason, "MALFORMED_FUNCTION_CALL") {
		t.Fatalf("MALFORMED_FUNCTION_CALL outcome = %q (%q), want error", res2.Outcome, res2.Reason)
	}
}

// Panel #9: a thought-only model turn must NOT append an empty parts: [] model
// Content into conversation history sent back to Gemini on auto-continue.
func TestPanel9NoEmptyModelTurnInHistory(t *testing.T) {
	sc := &modeltest.Scripted{Turns: []modeltest.Turn{
		modeltest.Call("write_to_file", map[string]any{"path": "a.txt", "content": "hi"}),
		{Parts: []model.Part{{Thought: true}}, FinishReason: "STOP"},
		modeltest.Text("All done?"),
	}}
	l, _ := newLoop(t, nil)
	l.Transport = sc
	_, _ = l.Run(context.Background(), "write a.txt")
	if len(sc.Seen) < 3 {
		t.Fatalf("expected 3 turns (call -> thought-only nudge -> reply), got %d", len(sc.Seen))
	}
	for i, c := range sc.Seen[2].Contents {
		if len(c.Parts) == 0 {
			t.Fatalf("request 3 contents[%d] (role=%s) had empty parts: [] — Gemini rejects this with 400", i, c.Role)
		}
	}
}
