package gemapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// The runner creates an interaction, polls it to completion, and returns the
// cited report (GAPI-3). The whole state machine runs against a fake, no
// api-key, as the transport code does.
func TestResearchRunnerPollsToCompletion(t *testing.T) {
	var creates, polls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-goog-api-key") != "k" {
			http.Error(w, "no key", http.StatusUnauthorized)
			return
		}
		switch r.Method {
		case http.MethodPost:
			creates++
			body := make([]byte, r.ContentLength)
			_, _ = r.Body.Read(body)
			if !strings.Contains(string(body), `"background":true`) {
				t.Errorf("create body is not background mode: %s", body)
			}
			_, _ = w.Write([]byte(`{"id":"int-1","status":"queued"}`))
		case http.MethodGet:
			polls++
			if polls < 2 {
				_, _ = w.Write([]byte(`{"id":"int-1","status":"running"}`))
				return
			}
			_, _ = w.Write([]byte(`{"id":"int-1","status":"completed","steps":[{"type":"thought","content":[{"type":"text","text":"thinking..."}]},{"type":"model_output","content":[{"type":"text","text":"The answer.","citations":[{"title":"Src","uri":"https://x"}]}]}]}`))
		}
	}))
	defer srv.Close()

	oldBase := InteractionsBase
	InteractionsBase = srv.URL
	defer func() { InteractionsBase = oldBase }()

	var seen []InteractionStatus
	runner := &ResearchRunner{APIKey: "k", Interval: time.Millisecond, OnStatus: func(s InteractionStatus) { seen = append(seen, s) }}
	rep, err := runner.Run(context.Background(), "a question", false)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Status != StatusCompleted || rep.Text != "The answer." {
		t.Fatalf("report = %+v", rep)
	}
	if len(rep.Citations) != 1 || rep.Citations[0].URI != "https://x" {
		t.Fatalf("citations = %+v", rep.Citations)
	}
	if creates != 1 || polls < 2 {
		t.Fatalf("creates=%d polls=%d, want one create and polling to completion", creates, polls)
	}
	if len(seen) == 0 || seen[len(seen)-1] != StatusCompleted {
		t.Fatalf("statuses = %v, want the terminal one reported", seen)
	}
}

// A failed interaction is returned as a report with its error, not a Go error,
// so the caller can show the cause (GAPI-3).
func TestResearchRunnerSurfacesFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"id":"int-2","status":"failed","error":{"message":"the model refused"}}`))
	}))
	defer srv.Close()
	oldBase := InteractionsBase
	InteractionsBase = srv.URL
	defer func() { InteractionsBase = oldBase }()

	rep, err := (&ResearchRunner{APIKey: "k", Interval: time.Millisecond}).Run(context.Background(), "q", true)
	if err != nil {
		t.Fatalf("a failed run should not be a Go error: %v", err)
	}
	if rep.Status != StatusFailed || rep.Error != "the model refused" {
		t.Fatalf("report = %+v, want the failure surfaced", rep)
	}
}

// Without an api-key the runner never reaches the network; it returns the
// structured billing error (ERR-5, AUTH-16).
func TestResearchRunnerNeedsAKey(t *testing.T) {
	_, err := (&ResearchRunner{Interval: time.Millisecond}).Run(context.Background(), "q", false)
	if err == nil || !strings.Contains(err.Error(), "billing") {
		t.Fatalf("err = %v, want the billing message", err)
	}
}

// Terminal escapes in a backend report are stripped before it is returned for
// printing; newlines in the body are kept (SEC-3).
func TestResearchReportStripsControlChars(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("{\"id\":\"i\",\"status\":\"completed\",\"steps\":[{\"type\":\"model_output\",\"content\":[{\"type\":\"text\",\"text\":\"line1\\u001b[31mred\\nline2\",\"citations\":[{\"title\":\"t\\u001b]0;x\\u0007\",\"uri\":\"https://x\\u001b\"}]}]}]}"))
	}))
	defer srv.Close()
	oldBase := InteractionsBase
	InteractionsBase = srv.URL
	defer func() { InteractionsBase = oldBase }()

	rep, err := (&ResearchRunner{APIKey: "k", Interval: time.Millisecond}).Run(context.Background(), "q", false)
	if err != nil {
		t.Fatal(err)
	}
	if strings.ContainsRune(rep.Text, 0x1b) || strings.ContainsRune(rep.Citations[0].Title, 0x1b) || strings.ContainsRune(rep.Citations[0].URI, 0x1b) {
		t.Fatalf("an escape survived: %q %+v", rep.Text, rep.Citations)
	}
	if !strings.Contains(rep.Text, "line1") || !strings.Contains(rep.Text, "\nline2") {
		t.Fatalf("the body lost its text or newline: %q", rep.Text)
	}
}

// OnCreated fires with the interaction id before any poll request is issued,
// and a run lasting past 30 minutes (70m simulated) finishes without timing out
// under DefaultResearchTimeout (GAPI-3).
func TestResearchRunnerSurvivesPast30MinutesAndAnnouncesIDBeforePolling(t *testing.T) {
	var createdID string
	var sawIDBeforeFirstPoll bool
	polls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost:
			_, _ = w.Write([]byte(`{"id":"int-long-70m","status":"queued"}`))
		case http.MethodGet:
			if polls == 0 {
				sawIDBeforeFirstPoll = (createdID == "int-long-70m")
			}
			polls++
			// 14 polls × 5m = 70 minutes simulated, well past the old 30m cap.
			if polls < 14 {
				_, _ = w.Write([]byte(`{"id":"int-long-70m","status":"running"}`))
				return
			}
			_, _ = w.Write([]byte(`{"id":"int-long-70m","status":"completed","steps":[{"type":"model_output","content":[{"type":"text","text":"Long Max report."}]}]}`))
		}
	}))
	defer srv.Close()

	oldBase := InteractionsBase
	InteractionsBase = srv.URL
	defer func() { InteractionsBase = oldBase }()

	now := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)
	runner := &ResearchRunner{
		APIKey:   "k",
		Interval: 5 * time.Minute,
		OnCreated: func(id string) {
			createdID = id
		},
		now: func() time.Time { return now },
		sleep: func(_ context.Context, d time.Duration) error {
			now = now.Add(d)
			return nil
		},
	}
	rep, err := runner.Run(context.Background(), "deep question", true)
	if err != nil {
		t.Fatalf("70-minute simulated run must not time out under DefaultResearchTimeout (%v): %v", DefaultResearchTimeout, err)
	}
	if !sawIDBeforeFirstPoll {
		t.Fatalf("OnCreated did not fire before first poll (createdID=%q)", createdID)
	}
	if rep.ID != "int-long-70m" || rep.Status != StatusCompleted || rep.Text != "Long Max report." {
		t.Fatalf("report = %+v", rep)
	}
	if DefaultResearchTimeout <= 70*time.Minute {
		t.Fatalf("DefaultResearchTimeout = %v, want > 70m", DefaultResearchTimeout)
	}
}

// When the timeout elapses, Run returns DeadlineExceeded along with the
// interaction ID so the caller can tell the user how to resume or check it.
func TestResearchRunnerTimeoutReturnsID(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"id":"int-timeout-1","status":"running"}`))
	}))
	defer srv.Close()

	oldBase := InteractionsBase
	InteractionsBase = srv.URL
	defer func() { InteractionsBase = oldBase }()

	now := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)
	runner := &ResearchRunner{
		APIKey:   "k",
		Interval: 10 * time.Minute,
		Timeout:  45 * time.Minute,
		now:      func() time.Time { return now },
		sleep: func(_ context.Context, d time.Duration) error {
			now = now.Add(d)
			return nil
		},
	}
	rep, err := runner.Run(context.Background(), "q", true)
	if err != context.DeadlineExceeded {
		t.Fatalf("err = %v, want DeadlineExceeded", err)
	}
	if rep.ID != "int-timeout-1" {
		t.Fatalf("rep.ID = %q, want int-timeout-1", rep.ID)
	}
}

// Status and Resume check or continue an existing interaction by id.
func TestResearchRunnerStatusAndResume(t *testing.T) {
	polls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/interactions/int-resume-9" {
			http.NotFound(w, r)
			return
		}
		polls++
		if polls == 1 {
			_, _ = w.Write([]byte(`{"id":"int-resume-9","status":"running"}`))
			return
		}
		_, _ = w.Write([]byte(`{"id":"int-resume-9","status":"completed","steps":[{"type":"model_output","content":[{"type":"text","text":"Resumed ok."}]}]}`))
	}))
	defer srv.Close()

	oldBase := InteractionsBase
	InteractionsBase = srv.URL
	defer func() { InteractionsBase = oldBase }()

	runner := &ResearchRunner{APIKey: "k", Interval: time.Millisecond}
	st, err := runner.Status(context.Background(), "int-resume-9")
	if err != nil || st.Status != StatusRunning || st.ID != "int-resume-9" {
		t.Fatalf("Status = %+v, err=%v", st, err)
	}
	rep, err := runner.Resume(context.Background(), "int-resume-9")
	if err != nil || rep.Status != StatusCompleted || rep.Text != "Resumed ok." {
		t.Fatalf("Resume = %+v, err=%v", rep, err)
	}
}

// Interactions API 2026-05-20 reports failures in a plural `errors` array.
func TestResearchRunnerParsesPluralErrorsArray(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"id":"int-err-1","status":"failed","errors":[{"code":"RESOURCE_EXHAUSTED","message":"capacity exhausted"}]}`))
	}))
	defer srv.Close()

	oldBase := InteractionsBase
	InteractionsBase = srv.URL
	defer func() { InteractionsBase = oldBase }()

	runner := &ResearchRunner{APIKey: "k", Interval: time.Millisecond}
	rep, err := runner.Status(context.Background(), "int-err-1")
	if err != nil {
		t.Fatalf("Status err = %v", err)
	}
	if rep.Status != StatusFailed {
		t.Fatalf("Status = %q, want failed", rep.Status)
	}
	if !strings.Contains(rep.Error, "RESOURCE_EXHAUSTED") || !strings.Contains(rep.Error, "capacity exhausted") {
		t.Fatalf("rep.Error = %q, want code and message", rep.Error)
	}
}

// b2-002, b2-010, b2-017: ResearchRunner applies per-poll timeout bounded by
// remaining Timeout, blocks redirects, and reports body read errors.
func TestResearchRunnerPollDeadlineRedirectAndReadError(t *testing.T) {
	// 1. Stalled poll request is aborted within Runner.Timeout.
	pollRelease := make(chan struct{})
	stallSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			_, _ = w.Write([]byte(`{"id":"int-stall","status":"running"}`))
			return
		}
		select {
		case <-r.Context().Done():
		case <-pollRelease:
		}
	}))
	defer func() {
		close(pollRelease)
		stallSrv.Close()
	}()
	oldBase := InteractionsBase
	InteractionsBase = stallSrv.URL
	defer func() { InteractionsBase = oldBase }()

	start := time.Now()
	runner := &ResearchRunner{APIKey: "k", Interval: 5 * time.Millisecond, Timeout: 60 * time.Millisecond}
	rep, err := runner.Run(context.Background(), "q", false)
	if err != context.DeadlineExceeded {
		t.Fatalf("stalled poll err = %v, want context.DeadlineExceeded", err)
	}
	if rep.ID != "int-stall" {
		t.Fatalf("rep.ID = %q, want int-stall", rep.ID)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("stalled poll took %v, expected <= 2s", time.Since(start))
	}

	// 2. Redirect is blocked by default client.
	var stolen int
	evil := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		stolen++
		w.WriteHeader(http.StatusOK)
	}))
	defer evil.Close()
	redir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, evil.URL+"/steal", http.StatusTemporaryRedirect)
	}))
	defer redir.Close()
	InteractionsBase = redir.URL
	if _, err := (&ResearchRunner{APIKey: "k"}).Status(context.Background(), "int-1"); err == nil {
		t.Fatal("redirect status must fail")
	}
	if stolen != 0 {
		t.Fatalf("ResearchRunner followed redirect (%d hits)", stolen)
	}

	// 3. Body read error is surfaced.
	InteractionsBase = "https://example.invalid"
	if _, err := (&ResearchRunner{APIKey: "k", Client: errBodyDoer{}}).Status(context.Background(), "int-1"); err == nil || !strings.Contains(err.Error(), "mid-body reset") {
		t.Fatalf("expected body read error, got %v", err)
	}
}
