package session

import (
	"archive/zip"
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// b5-003: SaveHistory, Append (even with Redactor == nil), and typed
// []string / map[string]string values in Event.Data are always redacted.
func TestSaveHistoryAndAppendAlwaysRedact(t *testing.T) {
	root := t.TempDir()
	s, err := Create(root, "redact-all")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	ghToken := "ghp_1234567890abcdefghijklmnopqrstuv"
	googleKey := "AIzaSyAbCdEfGhIjKlMnOpQrStUvWxYz0123456"
	custom := "CUSTOM_LITERAL_SECRET_999"

	// 1. Append with s.Redactor == nil still scrubs default secret shapes,
	// including inside []string and map[string]string fields.
	if err := s.Append(Event{
		Type: EventUserTurn,
		Turn: 1,
		Data: map[string]any{
			"text": "token " + ghToken,
			"list": []string{"ok", "key=" + googleKey},
			"kv":   map[string]string{"auth": "key " + ghToken},
		},
	}); err != nil {
		t.Fatal(err)
	}

	rawLog, err := os.ReadFile(filepath.Join(s.Dir, logName))
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{ghToken, googleKey} {
		if strings.Contains(string(rawLog), secret) {
			t.Fatalf("secret %q leaked into events.jsonl:\n%s", secret, string(rawLog))
		}
	}

	// 2. SaveHistory with s.Redactor set scrubs both default shapes and custom literals.
	s.Redactor = literalRedactor{v: custom}
	histPayload := []byte(`[{"role":"user","parts":[{"text":"use ` + googleKey + ` and ` + custom + `"}]}]`)
	if err := s.SaveHistory(histPayload); err != nil {
		t.Fatal(err)
	}
	saved, ok := HistoryBytes(root, "redact-all")
	if !ok {
		t.Fatal("history.json missing")
	}
	for _, secret := range []string{googleKey, custom} {
		if strings.Contains(string(saved), secret) {
			t.Fatalf("secret %q leaked into history.json:\n%s", secret, string(saved))
		}
	}
	if !strings.Contains(string(saved), "[redacted]") {
		t.Fatalf("expected redaction mask in history.json: %s", string(saved))
	}

	// 3. Non-JSON bytes passed to SaveHistory are still scrubbed.
	if err := s.SaveHistory([]byte("raw text with " + ghToken)); err != nil {
		t.Fatal(err)
	}
	savedRaw, _ := HistoryBytes(root, "redact-all")
	if strings.Contains(string(savedRaw), ghToken) {
		t.Fatalf("secret leaked into non-JSON history.json: %s", string(savedRaw))
	}
}

// b5-004: makeSnippet handles multibyte UTF-8 text (>80 bytes, <79 runes)
// without slice-bounds panics when idx < 0 or when ToLower changes byte length.
func TestMakeSnippetMultibyteUTF8NoPanic(t *testing.T) {
	// 30 CJK chars = 90 bytes (> 80) but only 30 runes (< 79).
	cjk := strings.Repeat("漢", 30) + " bar"
	got := makeSnippet(cjk, "foo") // idx == -1
	if !strings.Contains(got, "bar") {
		t.Fatalf("unexpected snippet: %q", got)
	}

	// 30 emojis = 120 bytes (> 80) but 30 runes.
	emoji := strings.Repeat("🔥", 30) + " match"
	if got := makeSnippet(emoji, "missing"); !strings.Contains(got, "match") {
		t.Fatalf("unexpected emoji snippet: %q", got)
	}

	// Over 80 runes with Turkish dotted I (whose ToLower changes byte length)
	// and a trailing match term.
	long := strings.Repeat("İ", 90) + " targetword"
	if got := makeSnippet(long, "targetword"); !strings.Contains(got, "targetword") {
		t.Fatalf("expected targetword in long snippet: %q", got)
	}
	if got := makeSnippet(long, "absent"); len([]rune(got)) > 80 {
		t.Fatalf("truncated snippet exceeded 80 runes: len=%d %q", len([]rune(got)), got)
	}

	// End-to-end SearchAll multi-term query where terms[0] is absent from the
	// multibyte line that matches terms[1].
	root := t.TempDir()
	s, err := Create(root, "utf8-search")
	if err != nil {
		t.Fatal(err)
	}
	_ = s.Append(Event{Type: EventUserTurn, Turn: 1, Data: map[string]any{"text": cjk}})
	_ = s.Append(Event{Type: EventUserTurn, Turn: 2, Data: map[string]any{"text": "foo"}})
	_ = s.Close()

	hits, err := SearchAll(root, Query{Text: "foo bar"})
	if err != nil {
		t.Fatalf("SearchAll failed: %v", err)
	}
	if len(hits) != 1 {
		t.Fatalf("expected 1 hit, got %d", len(hits))
	}
}

// b5-011: Create and Fork refuse to overwrite existing unlocked session directories.
func TestCreateAndForkRefuseOverwritingExisting(t *testing.T) {
	root := t.TempDir()
	s, err := Create(root, "orig")
	if err != nil {
		t.Fatal(err)
	}
	_ = s.SetTitle("original title")
	_ = s.Append(Event{Type: EventUserTurn, Turn: 1, Data: map[string]any{"text": "original event"}})
	_ = s.Close()

	// Create on existing unlocked session must fail without clobbering.
	if _, err := Create(root, "orig"); !errors.Is(err, os.ErrExist) {
		t.Fatalf("Create on existing session: err=%v, want os.ErrExist", err)
	}
	reopened, err := Open(root, "orig")
	if err != nil {
		t.Fatal(err)
	}
	if reopened.Title() != "original title" {
		t.Fatalf("existing session title was clobbered: %q", reopened.Title())
	}
	evs, _ := reopened.Events()
	_ = reopened.Close()
	if len(evs) != 2 {
		t.Fatalf("existing session events clobbered: count=%d", len(evs))
	}

	// Fork once succeeds; forking again to the same target ID fails and preserves first fork.
	f1, err := Fork(root, "orig", "feat-x", 0)
	if err != nil {
		t.Fatalf("first Fork: %v", err)
	}
	_ = f1.SetTitle("first fork preserved")
	_ = f1.Close()

	if _, err := Fork(root, "orig", "feat-x", 0); !errors.Is(err, os.ErrExist) {
		t.Fatalf("second Fork to existing ID: err=%v, want os.ErrExist", err)
	}
	check, err := Open(root, "feat-x")
	if err != nil {
		t.Fatal(err)
	}
	defer check.Close()
	if check.Title() != "first fork preserved" {
		t.Fatalf("existing fork was clobbered: title=%q", check.Title())
	}
	checkEvs, _ := check.Events()
	if len(checkEvs) != 2 {
		t.Fatalf("existing fork events duplicated/clobbered: count=%d", len(checkEvs))
	}
}

// b5-012: ExportZip scrubs non-UTF-8 text artifacts; ImportZipReader scrubs
// imported events/history/workdir/artifacts and skips host DetectGitBranch on
// v1 archive migration; DetectGitBranch never hangs on a FIFO HEAD.
func TestExportNonUTF8AndImportRedactionNoHostGitProbe(t *testing.T) {
	root := t.TempDir()
	s, err := Create(root, "nonutf8-src")
	if err != nil {
		t.Fatal(err)
	}
	googleKey := "AIzaSyAbCdEfGhIjKlMnOpQrStUvWxYz0123456"
	custom := "IMPORT_SECRET_VALUE_4242"

	artDir := filepath.Join(s.Dir, artifactsName)
	if err := os.MkdirAll(artDir, 0o700); err != nil {
		t.Fatal(err)
	}
	// Contains an invalid UTF-8 byte (0xff) alongside a real Google API key.
	nonUTF8 := append([]byte{0xff, ' '}, []byte("api="+googleKey+"\n")...)
	if err := os.WriteFile(filepath.Join(artDir, "terminal.log"), nonUTF8, 0o600); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()

	var zipBuf bytes.Buffer
	if err := ExportZip(root, "nonutf8-src", &zipBuf, nil); err != nil {
		t.Fatalf("ExportZip: %v", err)
	}
	zr, err := zip.NewReader(bytes.NewReader(zipBuf.Bytes()), int64(zipBuf.Len()))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range zr.File {
		if f.Name == "artifacts/terminal.log" {
			rc, _ := f.Open()
			var b bytes.Buffer
			_, _ = b.ReadFrom(rc)
			_ = rc.Close()
			if strings.Contains(b.String(), googleKey) {
				t.Fatalf("ExportZip skipped redacting non-UTF-8 artifact: %q", b.String())
			}
		}
	}

	// Build a v1 archive containing raw secrets in events/history/workdir/artifact
	// AND a workdir pointing at a real host git directory.
	hostRepo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(hostRepo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hostRepo, ".git", "HEAD"), []byte("ref: refs/heads/secret-host-branch\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var importBuf bytes.Buffer
	zw := zip.NewWriter(&importBuf)
	addFile := func(name string, body []byte) {
		hdr := &zip.FileHeader{Name: name, Method: zip.Deflate}
		hdr.SetMode(0o600)
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	addFile("meta.json", []byte(`{"id":"v1-import","schema":1}`))
	addFile("workdir", []byte(hostRepo+"/"+custom))
	addFile("events.jsonl", []byte(`{"seq":1,"type":"user_turn","turn":1,"data":{"text":"`+googleKey+` `+custom+`"}}`+"\n"))
	addFile("history.json", []byte(`[{"role":"user","parts":[{"text":"`+googleKey+` `+custom+`"}]}]`))
	addFile("artifacts/note.txt", append([]byte{0xfe, ' '}, []byte("secret "+googleKey+" "+custom)...))
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}

	importRoot := t.TempDir()
	sum, err := ImportZipReader(importRoot, bytes.NewReader(importBuf.Bytes()), int64(importBuf.Len()), ImportOptions{
		Redactor: literalRedactor{v: custom},
	})
	if err != nil {
		t.Fatalf("ImportZipReader: %v", err)
	}
	if sum.GitBranch != "" {
		t.Fatalf("ImportZipReader probed host git branch during v1 migration: got %q", sum.GitBranch)
	}
	impDir := filepath.Join(importRoot, "v1-import")
	for _, rel := range []string{logName, historyName, workdirName, filepath.Join(artifactsName, "note.txt")} {
		data, err := os.ReadFile(filepath.Join(impDir, rel))
		if err != nil {
			t.Fatalf("read imported %s: %v", rel, err)
		}
		for _, secret := range []string{googleKey, custom} {
			if strings.Contains(string(data), secret) {
				t.Fatalf("secret %q leaked into imported %s: %q", secret, rel, string(data))
			}
		}
	}

	// DetectGitBranch on a FIFO .git/HEAD returns "" immediately without hanging.
	fifoRepo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(fifoRepo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	headFIFO := filepath.Join(fifoRepo, ".git", "HEAD")
	if err := syscall.Mkfifo(headFIFO, 0o600); err == nil {
		if br := DetectGitBranch(fifoRepo); br != "" {
			t.Fatalf("DetectGitBranch on FIFO HEAD = %q, want empty", br)
		}
	}
}
