package session

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fledgeling-co/gravity/internal/errs"
)

func TestCreateAppendAndRead(t *testing.T) {
	root := t.TempDir()
	s, err := Create(root, "sess-1")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.Append(Event{Type: EventUserTurn, Turn: 1, Data: map[string]any{"text": "hi"}}); err != nil {
		t.Fatal(err)
	}
	if err := s.Append(Event{Type: EventOutcome, Turn: 1, Data: map[string]any{"outcome": "done"}}); err != nil {
		t.Fatal(err)
	}
	evs, err := s.Events()
	if err != nil {
		t.Fatal(err)
	}
	// session_start + 2 appended
	if len(evs) != 3 {
		t.Fatalf("got %d events, want 3", len(evs))
	}
	if evs[0].Type != EventSessionStart {
		t.Errorf("first event = %s, want session_start", evs[0].Type)
	}
	for i, e := range evs {
		if e.Seq != i+1 {
			t.Errorf("event %d seq = %d, want %d", i, e.Seq, i+1)
		}
		if e.Time.IsZero() {
			t.Errorf("event %d has no timestamp", i)
		}
	}
}

// SESS-6: a newer schema is refused, not misread.
func TestSchemaTooNew(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "future")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(meta{ID: "future", Schema: SchemaVersion + 5})
	os.WriteFile(filepath.Join(dir, metaName), b, 0o644)

	_, err := Open(root, "future")
	var ge *errs.Error
	if !errors.As(err, &ge) || ge.Reason != errs.ReasonSchemaTooNew {
		t.Fatalf("Open of a newer schema: err = %v, want SCHEMA_TOO_NEW", err)
	}
}

// SESS-5: one writer; a second attach is read-only and cannot append.
func TestSingleWriterLock(t *testing.T) {
	root := t.TempDir()
	s1, err := Create(root, "locked")
	if err != nil {
		t.Fatal(err)
	}
	defer s1.Close()

	s2, err := Open(root, "locked")
	if err != nil {
		t.Fatalf("second open should attach read-only, got error: %v", err)
	}
	defer s2.Close()
	if !s2.ReadOnly {
		t.Fatal("second attach is not read-only")
	}
	err = s2.Append(Event{Type: EventUserTurn})
	var ge *errs.Error
	if !errors.As(err, &ge) || ge.Reason != errs.ReasonSessionReadOnly {
		t.Fatalf("append on read-only: err = %v, want SESSION_READ_ONLY", err)
	}

	// once the writer closes, a fresh open can write
	s1.Close()
	s3, err := Open(root, "locked")
	if err != nil {
		t.Fatal(err)
	}
	defer s3.Close()
	if s3.ReadOnly {
		t.Fatal("after the writer closed, the session is still read-only")
	}
	if err := s3.Append(Event{Type: EventUserTurn, Turn: 2}); err != nil {
		t.Fatalf("writer could not append: %v", err)
	}
}

// SESS-2: resume continues the sequence counter from the log.
func TestResumeContinuesSeq(t *testing.T) {
	root := t.TempDir()
	s, _ := Create(root, "resume")
	s.Append(Event{Type: EventUserTurn, Turn: 1})
	s.Append(Event{Type: EventModelDelta, Turn: 1})
	s.Close()

	s2, err := Open(root, "resume")
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if err := s2.Append(Event{Type: EventOutcome, Turn: 1}); err != nil {
		t.Fatal(err)
	}
	evs, _ := s2.Events()
	last := evs[len(evs)-1]
	if last.Seq != len(evs) {
		t.Errorf("resumed seq = %d, want %d (contiguous)", last.Seq, len(evs))
	}
}

// SEC-1: session dir is user-only and its files are not group/world readable.
func TestFilePermissions(t *testing.T) {
	root := t.TempDir()
	s, err := Create(root, "perms")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.Append(Event{Type: EventUserTurn})

	di, err := os.Stat(s.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if di.Mode().Perm()&0o077 != 0 {
		t.Errorf("session dir mode = %o, want no group/other bits", di.Mode().Perm())
	}
	for _, name := range []string{logName, metaName, lockName} {
		fi, err := os.Stat(filepath.Join(s.Dir, name))
		if err != nil {
			t.Fatalf("stat %s: %v", name, err)
		}
		if fi.Mode().Perm()&0o077 != 0 {
			t.Errorf("%s mode = %o, want no group/other bits", name, fi.Mode().Perm())
		}
	}
}

func TestApplyMigrations(t *testing.T) {
	dir := t.TempDir()
	var ran []int
	migs := map[int]migration{
		1: func(string) error { ran = append(ran, 1); return nil },
		2: func(string) error { ran = append(ran, 2); return nil },
	}
	if err := applyMigrations(dir, 1, 3, migs); err != nil {
		t.Fatalf("applyMigrations 1->3: %v", err)
	}
	if len(ran) != 2 || ran[0] != 1 || ran[1] != 2 {
		t.Errorf("migrations ran = %v, want [1 2]", ran)
	}
	// a missing step is refused
	err := applyMigrations(dir, 1, 4, migs) // no migration for 3
	var ge *errs.Error
	if !errors.As(err, &ge) || ge.Reason != errs.ReasonSchemaMigrationMissing {
		t.Fatalf("missing migration: err = %v, want SCHEMA_MIGRATION_MISSING", err)
	}
}

func TestSEC2_AppendRedacts(t *testing.T) {
	s, err := Create(t.TempDir(), "s1")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.Redactor = literalRedactor{"AIzaSECRETKEY1234567890"}
	_ = s.Append(Event{Type: EventToolResult, Data: map[string]any{"output": "key=AIzaSECRETKEY1234567890",
		"nested": map[string]any{"v": []any{"AIzaSECRETKEY1234567890"}}}})
	b, _ := os.ReadFile(filepath.Join(s.Dir, "events.jsonl"))
	if strings.Contains(string(b), "AIzaSECRETKEY1234567890") {
		t.Fatalf("a secret reached the session log:\n%s", b)
	}
}

type literalRedactor struct{ v string }

func (l literalRedactor) Redact(s string) string { return strings.ReplaceAll(s, l.v, "[redacted]") }

// Panel #8: a crash-torn trailing JSONL line is tolerated on read and repaired
// under the writer lock on writable Open so subsequent appends stay valid and contiguous.
func TestTornTailRecoveryAndRepair(t *testing.T) {
	root := t.TempDir()
	s, err := Create(root, "torn")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Append(Event{Type: EventUserTurn, Turn: 1, Data: map[string]any{"text": "hi"}}); err != nil {
		t.Fatal(err)
	}
	s.Close()

	// Append a simulated crash-torn trailing fragment without newline.
	logPath := filepath.Join(root, "torn", logName)
	f, err := os.OpenFile(logPath, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(`{"seq":99,"type":"tool_call","turn":1`)
	_ = f.Close()

	// Writable Open repairs the torn tail and preserves contiguous seq.
	s2, err := Open(root, "torn")
	if err != nil {
		t.Fatalf("Open with torn tail failed: %v", err)
	}
	if err := s2.Append(Event{Type: EventOutcome, Turn: 1, Data: map[string]any{"outcome": "done"}}); err != nil {
		t.Fatalf("Append after repair failed: %v", err)
	}
	evs, err := s2.Events()
	s2.Close()
	if err != nil {
		t.Fatalf("Events after repair failed: %v", err)
	}
	if len(evs) != 3 {
		t.Fatalf("got %d events after torn-tail repair, want 3", len(evs))
	}
	if evs[2].Seq != 3 || evs[2].Type != EventOutcome {
		t.Fatalf("repaired event = %+v, want seq=3 outcome", evs[2])
	}

	// Corruption in the middle of the log (not the final line) must still fail.
	s3, _ := Create(root, "midcorrupt")
	s3.Close()
	midLog := filepath.Join(root, "midcorrupt", logName)
	_ = os.WriteFile(midLog, []byte("{\"seq\":1,\"type\":\"session_start\"}\n{bad-mid-line\n{\"seq\":2,\"type\":\"outcome\"}\n"), 0o600)
	ro, err := Open(root, "midcorrupt")
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	if _, err := ro.Events(); err == nil {
		t.Fatal("expected error for mid-log corruption, got nil")
	}
}

// Panel #8: read-only sessions refuse RecordWorkDir and SaveHistory (SESS-5).
func TestReadOnlyRefusesRecordWorkDirAndSaveHistory(t *testing.T) {
	root := t.TempDir()
	s1, err := Create(root, "ro-guard")
	if err != nil {
		t.Fatal(err)
	}
	defer s1.Close()

	s2, err := Open(root, "ro-guard")
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if !s2.ReadOnly {
		t.Fatal("expected s2 to be ReadOnly")
	}
	var ge *errs.Error
	if err := s2.RecordWorkDir(t.TempDir()); !errors.As(err, &ge) || ge.Reason != errs.ReasonSessionReadOnly {
		t.Fatalf("RecordWorkDir on read-only: err = %v, want SESSION_READ_ONLY", err)
	}
	ge = nil
	if err := s2.SaveHistory([]byte(`[{"role":"user"}]`)); !errors.As(err, &ge) || ge.Reason != errs.ReasonSessionReadOnly {
		t.Fatalf("SaveHistory on read-only: err = %v, want SESSION_READ_ONLY", err)
	}
}
