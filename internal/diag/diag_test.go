package diag

import (
	"bytes"
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fledgeling-co/gravity/internal/redact"
)

func fixedClock() func() time.Time {
	return func() time.Time { return time.Date(2026, 11, 23, 8, 0, 0, 0, time.UTC) }
}

func TestLevelFiltering(t *testing.T) {
	var buf bytes.Buffer
	l := New(&buf, LevelInfo, nil)
	l.SetNow(fixedClock())
	l.Debug("debug line", nil) // below Info → dropped
	if buf.Len() != 0 {
		t.Errorf("debug written at info level: %q", buf.String())
	}
	l.Info("info line", map[string]string{"k": "v"})
	if buf.Len() == 0 {
		t.Fatal("info not written at info level")
	}
	var rec map[string]string
	if err := json.Unmarshal(bytes.TrimSpace(buf.Bytes()), &rec); err != nil {
		t.Fatalf("not valid JSON line: %v", err)
	}
	if rec["level"] != "info" || rec["msg"] != "info line" || rec["k"] != "v" {
		t.Errorf("bad record: %v", rec)
	}
	if rec["ts"] == "" {
		t.Error("no timestamp")
	}
}

func TestNoneDisables(t *testing.T) {
	var buf bytes.Buffer
	l := New(&buf, LevelNone, nil)
	l.Error("even errors", nil)
	if buf.Len() != 0 {
		t.Errorf("none level still wrote: %q", buf.String())
	}
}

// LOG-2 / SEC-2: secrets in the message or a field are redacted.
func TestRedactionInLog(t *testing.T) {
	var buf bytes.Buffer
	l := New(&buf, LevelDebug, nil)
	l.SetNow(fixedClock())
	l.Info("auth with AIzaSyA1234567890abcdefghijklmnopqrstuv",
		map[string]string{"token": "Bearer abcdefghijklmnopqrstuvwxyz"})
	out := buf.String()
	if strings.Contains(out, "AIzaSy") || strings.Contains(out, "abcdefghijklmnopqrstuvwxyz") {
		t.Errorf("secret leaked into the log: %q", out)
	}
	if !strings.Contains(out, "[redacted]") {
		t.Errorf("no redaction mask in: %q", out)
	}
}

func TestParseLevel(t *testing.T) {
	for s, want := range map[string]Level{
		"debug": LevelDebug, "info": LevelInfo, "warning": LevelWarning,
		"error": LevelError, "none": LevelNone,
	} {
		got, err := ParseLevel(s)
		if err != nil || got != want {
			t.Errorf("ParseLevel(%q) = %v,%v, want %v", s, got, err, want)
		}
	}
	if _, err := ParseLevel("loud"); err == nil {
		t.Error("ParseLevel accepted an unknown level")
	}
}

type writeCountingBuffer struct {
	mu     sync.Mutex
	buf    bytes.Buffer
	writes int
}

func (w *writeCountingBuffer) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.writes++
	return w.buf.Write(p)
}

// b4-009: concurrent callers during lazy redactor initialization must wait until
// the workspace redactor is installed so custom redact.env literals never leak,
// re-entrant logging after SetRedactor must not deadlock, and each log line must
// be emitted in a single Write call.
func TestConcurrentLazyRedactorNoLeakAndSingleWrite(t *testing.T) {
	const customSecret = "CUSTOM_WORKSPACE_SECRET_987654321"
	w := &writeCountingBuffer{}
	l := New(w, LevelDebug, nil)
	l.SetNow(fixedClock())

	var calls atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})

	l.SetRedactorFunc(func() *redact.Redactor {
		calls.Add(1)
		close(started)
		<-release
		r := redact.New()
		r.AddLiteral(customSecret)
		// Mirror cmd/gty/secrets.go: install redactor and log before returning.
		l.SetRedactor(r)
		l.Warn("reentrant scan warning", map[string]string{"leak": customSecret})
		return r
	})

	const workers = 16
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(id int) {
			defer wg.Done()
			if id > 0 {
				<-started
			}
			l.Info("msg with "+customSecret, map[string]string{"secret": customSecret})
		}(i)
	}

	<-started
	time.Sleep(15 * time.Millisecond)
	close(release)
	wg.Wait()

	if got := calls.Load(); got != 1 {
		t.Fatalf("lazy redactor builder invoked %d times, want 1", got)
	}
	w.mu.Lock()
	out := w.buf.String()
	writes := w.writes
	w.mu.Unlock()

	if strings.Contains(out, customSecret) {
		t.Fatalf("unredacted custom secret leaked during concurrent lazy init:\n%s", out)
	}
	wantLines := workers + 1 // workers + 1 reentrant warning
	if writes != wantLines {
		t.Fatalf("Write call count = %d, want %d (one atomic Write per JSON line)", writes, wantLines)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != wantLines {
		t.Fatalf("line count = %d, want %d", len(lines), wantLines)
	}
}
