package shell

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"
	"time"
)

// b3-010: the capture buffer keeps its head and most recent tail, counts what
// it drops, and never retains more than its limit.
func TestCaptureBufferKeepsHeadAndTail(t *testing.T) {
	b := newCaptureBuffer(16)
	for _, chunk := range []string{"0123", "4567", "89ab", "cdef", "ghij", "klmn", "opqr", "stuv"} {
		if n, err := b.Write([]byte(chunk)); n != len(chunk) || err != nil {
			t.Fatalf("Write(%q) = %d, %v", chunk, n, err)
		}
	}
	got := b.String()
	if !strings.HasPrefix(got, "01234567\n") {
		t.Errorf("head not retained: %q", got)
	}
	if !strings.HasSuffix(got, "\nopqrstuv") {
		t.Errorf("tail not retained: %q", got)
	}
	if !strings.Contains(got, "16 bytes of output omitted") {
		t.Errorf("missing omission marker with dropped count: %q", got)
	}
	if b.Len() != 32 {
		t.Errorf("Len = %d, want 32 bytes written", b.Len())
	}
	if len(b.head) > 8 || len(b.tail) > 16 {
		t.Errorf("retained head=%d tail=%d bytes, beyond the 16-byte limit's bounds", len(b.head), len(b.tail))
	}

	// One write larger than the tail keeps only its last tailCap bytes.
	b.Reset()
	if b.Len() != 0 || b.String() != "" {
		t.Fatalf("Reset left %d bytes: %q", b.Len(), b.String())
	}
	_, _ = b.Write([]byte(strings.Repeat("x", 100) + "TAILTAIL"))
	if got := b.String(); !strings.HasSuffix(got, "\nTAILTAIL") || !strings.HasPrefix(got, "xxxxxxxx\n") {
		t.Errorf("large single write = %q", got)
	}

	// Under the limit nothing is dropped and no marker appears.
	b.Reset()
	_, _ = b.Write([]byte("short"))
	if got := b.String(); got != "short" {
		t.Errorf("small output = %q, want unchanged", got)
	}
}

// b3-010: the marker never splits a multi-byte UTF-8 sequence.
func TestCaptureBufferCutsOnRuneBoundaries(t *testing.T) {
	b := newCaptureBuffer(8)
	_, _ = b.Write([]byte("aaa€€€€€€€€")) // € is 3 bytes
	got := b.String()
	if !strings.Contains(got, "omitted") {
		t.Fatalf("expected truncation: %q", got)
	}
	for _, part := range []string{got[:strings.Index(got, "\n")], got[strings.LastIndex(got, "\n")+1:]} {
		if strings.ContainsRune(part, '\uFFFD') || !isValidUTF8(part) {
			t.Errorf("retained part %q is not valid UTF-8", part)
		}
	}
}

func isValidUTF8(s string) bool { return strings.ToValidUTF8(s, "\uFFFD") == s }

// b3-010: a foreground command flooding output keeps at most MaxCaptureBytes
// (plus the marker) in memory and still reports its final output.
func TestRunCaptureIsBounded(t *testing.T) {
	res := New().Run(context.Background(), "head -c 12000000 /dev/zero | tr '\\0' a; echo; echo END-OF-OUTPUT", Options{Timeout: 60 * time.Second})
	if res.ExitCode != 0 {
		t.Fatalf("exit = %d, output head %q", res.ExitCode, res.Output[:min(200, len(res.Output))])
	}
	if len(res.Output) > MaxCaptureBytes+256 {
		t.Errorf("captured %d bytes, want ≤ %d (+marker)", len(res.Output), MaxCaptureBytes)
	}
	if !strings.Contains(res.Output, "bytes of output omitted") {
		t.Error("truncated capture is missing its omission marker")
	}
	if !strings.HasSuffix(res.Output, "END-OF-OUTPUT\n") {
		t.Errorf("tail of output lost: %q", res.Output[max(0, len(res.Output)-64):])
	}
}

// b3-010: a background job's unread output is bounded, and Status prunes what
// it returns so consumed output is not retained.
func TestJobOutputBoundedAndPrunedOnRead(t *testing.T) {
	jm := NewJobManager(New())
	t.Cleanup(func() { _ = jm.Close() })
	id, err := jm.Start("head -c 12000000 /dev/zero | tr '\\0' a; echo; echo JOB-END", Options{}, ReadySpec{})
	if err != nil {
		t.Fatal(err)
	}
	j := jm.jobs[id]
	deadline := time.Now().Add(30 * time.Second)
	for {
		j.mu.Lock()
		done := j.exited
		j.mu.Unlock()
		if done {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("job did not exit")
		}
		time.Sleep(20 * time.Millisecond)
	}
	st, err := jm.Status(context.Background(), id, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Output) > MaxCaptureBytes+256 {
		t.Errorf("job output %d bytes, want ≤ %d (+marker)", len(st.Output), MaxCaptureBytes)
	}
	if !strings.Contains(st.Output, "bytes of output omitted") || !strings.HasSuffix(st.Output, "JOB-END\n") {
		t.Errorf("bounded job output lost its marker or tail: …%q", st.Output[max(0, len(st.Output)-64):])
	}
	j.mu.Lock()
	retained := j.out.Len()
	j.mu.Unlock()
	if retained != 0 {
		t.Errorf("%d bytes still retained after Status consumed them", retained)
	}
	if st2, _ := jm.Status(context.Background(), id, 0); st2.Output != "" {
		t.Errorf("second Status re-returned %d bytes", len(st2.Output))
	}
}

// b3-010: readiness is matched over a bounded trailing window, so it still
// fires after megabytes of earlier output (and a pattern split across writes).
func TestJobReadyRegexAfterLargeOutput(t *testing.T) {
	jm := NewJobManager(New())
	t.Cleanup(func() { _ = jm.Close() })
	id, err := jm.Start("head -c 3000000 /dev/zero | tr '\\0' a; printf 'server lis'; sleep 0.1; printf 'tening\\n'; sleep 5", Options{}, ReadySpec{Regex: "server listening"})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(20 * time.Second)
	for {
		st, err := jm.Status(context.Background(), id, 1)
		if err != nil {
			t.Fatal(err)
		}
		if st.Ready {
			break
		}
		if !st.Running || time.Now().After(deadline) {
			t.Fatalf("job never became ready: %+v", st)
		}
	}
	j := jm.jobs[id]
	j.mu.Lock()
	win := j.readyWin
	j.mu.Unlock()
	if win != nil {
		t.Errorf("ready window not released after match (%d bytes)", len(win))
	}
}

// b3-010: wait_seconds is capped and non-finite values are handled.
func TestStatusWaitIsCapped(t *testing.T) {
	cases := map[float64]time.Duration{
		0:            0,
		-5:           0,
		math.NaN():   0,
		1.5:          1500 * time.Millisecond,
		1e9:          MaxStatusWait,
		math.Inf(1):  MaxStatusWait,
		math.Inf(-1): 0,
	}
	for in, want := range cases {
		if got := statusWait(in); got != want {
			t.Errorf("statusWait(%v) = %v, want %v", in, got, want)
		}
	}
}

// b3-010: a cancelled ctx wakes a blocked Status promptly, and the unread
// output stays available for the next call.
func TestStatusWakesOnContextCancel(t *testing.T) {
	jm := NewJobManager(New())
	t.Cleanup(func() { _ = jm.Close() })
	id, err := jm.Start("sleep 30", Options{}, ReadySpec{})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)
	start := time.Now()
	_, err = jm.Status(ctx, id, 1e9)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Status err = %v, want context.Canceled", err)
	}
	if el := time.Since(start); el > 2*time.Second {
		t.Errorf("Status took %v to notice cancellation", el)
	}
	// An already-cancelled ctx returns immediately without consuming output.
	if _, err := jm.Status(ctx, id, 0); !errors.Is(err, context.Canceled) {
		t.Errorf("Status with cancelled ctx err = %v", err)
	}
}

// b3-010: Stop escalates to SIGKILL when the job ignores SIGTERM.
func TestStopEscalatesToSIGKILL(t *testing.T) {
	jm := NewJobManager(New())
	t.Cleanup(func() { _ = jm.Close() })
	id, err := jm.Start("trap '' TERM; echo armed; while :; do sleep 0.1; done", Options{}, ReadySpec{Regex: "armed"})
	if err != nil {
		t.Fatal(err)
	}
	waitReady(t, jm, id)
	start := time.Now()
	if err := jm.Stop(id); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if el := time.Since(start); el < stopGrace/2 || el > stopGrace+3*time.Second {
		t.Errorf("Stop took %v; want SIGKILL shortly after the %v grace", el, stopGrace)
	}
	st, _ := jm.Status(context.Background(), id, 0)
	if st.Running {
		t.Errorf("job still running after Stop: %+v", st)
	}
	if err := jm.Stop(id); err != nil {
		t.Errorf("stopping an exited job should be a no-op, got %v", err)
	}
	if err := jm.Stop("nope"); err == nil {
		t.Error("stopping an unknown job should error")
	}
}

// b3-010: Close stops every running job (including SIGTERM-ignoring ones)
// concurrently and refuses further Starts.
func TestCloseStopsAllJobsAndRefusesStart(t *testing.T) {
	jm := NewJobManager(New())
	stubborn, err := jm.Start("trap '' TERM; echo armed; while :; do sleep 0.1; done", Options{}, ReadySpec{Regex: "armed"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := jm.Start("sleep 60", Options{}, ReadySpec{}); err != nil {
		t.Fatal(err)
	}
	waitReady(t, jm, stubborn)
	start := time.Now()
	if err := jm.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if el := time.Since(start); el > stopGrace+3*time.Second {
		t.Errorf("Close took %v; jobs should be stopped concurrently", el)
	}
	for _, s := range jm.List() {
		if s.Running {
			t.Errorf("job %s still running after Close", s.ID)
		}
	}
	if _, err := jm.Start("echo late", Options{}, ReadySpec{}); !errors.Is(err, errJobManagerClosed) {
		t.Errorf("Start after Close err = %v, want refusal", err)
	}
	if err := jm.Close(); err != nil {
		t.Errorf("second Close: %v", err)
	}
}

func waitReady(t *testing.T, jm *JobManager, id string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		st, err := jm.Status(context.Background(), id, 1)
		if err != nil {
			t.Fatal(err)
		}
		if st.Ready {
			return
		}
		if !st.Running || time.Now().After(deadline) {
			t.Fatalf("job %s never became ready: %+v", id, st)
		}
	}
}
