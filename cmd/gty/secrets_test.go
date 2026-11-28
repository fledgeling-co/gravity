package main

import (
	"bytes"
	"strings"
	"sync"
	"testing"

	"github.com/fledgeling-co/gravity/internal/diag"
	"github.com/fledgeling-co/gravity/internal/redact"
)

// Regression test: when initLogging wires a lazy SetRedactorFunc calling
// redactorFor(cwd) and the initial workspace secret scan emits a truncation
// warning via diagLog.Warn, redactorFor must not deadlock re-entering
// redactorOnce.
func TestRedactorForNoDeadlockWithLazyDiagLog(t *testing.T) {
	origOnce := &redactorOnce
	_ = origOnce
	savedRed := runRedactor
	savedLog := diagLog
	t.Cleanup(func() {
		redactorOnce = sync.Once{}
		scanWarnOnce = sync.Once{}
		runRedactor = savedRed
		diagLog = savedLog
	})

	redactorOnce = sync.Once{}
	scanWarnOnce = sync.Once{}
	runRedactor = nil

	var buf bytes.Buffer
	diagLog = diag.New(&buf, diag.LevelInfo, nil)
	dir := t.TempDir()
	diagLog.SetRedactorFunc(func() *redact.Redactor { return redactorFor(dir) })

	// First call initializes redactorFor and pushes the redactor into diagLog.
	r := redactorFor(dir)
	if r == nil {
		t.Fatal("redactorFor returned nil")
	}
	// Emitting the truncation warning must succeed without deadlocking.
	warnSecretScanTruncated(dir)
	if !strings.Contains(buf.String(), "secret scan capped") {
		t.Fatalf("expected truncation warning in diagLog, got %q", buf.String())
	}
}
