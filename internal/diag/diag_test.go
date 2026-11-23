package diag

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"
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
