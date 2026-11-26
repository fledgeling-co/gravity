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
