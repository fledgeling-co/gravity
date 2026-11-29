package gemapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// defaultPollRequestTimeout bounds a single poll HTTP request inside pollLoop.
const defaultPollRequestTimeout = 30 * time.Second

// Running a Deep Research interaction to completion (GAPI-3): create it in
// background mode, poll its status to a terminal state, and decode the cited
// report. The HTTP client and the poll interval are injected so the whole state
// machine is exercised against a fake without an api-key (ENG-3); a live run
// needs an api-key account with billing (AUTH-16).

// Doer is the subset of *http.Client the runner needs.
type Doer interface {
	Do(*http.Request) (*http.Response, error)
}

// DefaultResearchTimeout is the default wall-clock timeout for a Deep Research
// run (GAPI-3). Measured Max runs took 36–70 minutes (above Google's 60-minute
// documented ceiling), so the default sits above 70 minutes to avoid abandoning
// an active billed run.
const DefaultResearchTimeout = 90 * time.Minute

// ResearchRunner runs a Deep Research interaction (GAPI-3).
type ResearchRunner struct {
	APIKey string
	Client Doer
	// Interval is how long to wait between status polls; 0 uses 10s. Deep Research
	// "can take several minutes", so this is a background job (§11), never blocking.
	Interval time.Duration
	// Timeout bounds the overall wait when > 0; 0 uses DefaultResearchTimeout.
	Timeout time.Duration
	// OnCreated is called with the interaction id as soon as the interaction is
	// created, before any polling, so the user can resume or inspect a run that
	// times out or loses its connection.
	OnCreated func(id string)
	// OnStatus is called with each polled status, for a background job's progress;
	// nil ignores it.
	OnStatus func(InteractionStatus)

	// now and sleep default to time.Now and context-aware time.After; tests may
	// inject a virtual clock to exercise multi-hour timeouts without real waits.
	now   func() time.Time
	sleep func(ctx context.Context, d time.Duration) error
}

func (r *ResearchRunner) clockNow() time.Time {
	if r.now != nil {
		return r.now()
	}
	return time.Now()
}

func (r *ResearchRunner) wait(ctx context.Context, d time.Duration) error {
	if r.sleep != nil {
		return r.sleep(ctx, d)
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

func (r *ResearchRunner) effectiveTimeout() time.Duration {
	if r.Timeout > 0 {
		return r.Timeout
	}
	return DefaultResearchTimeout
}

// interactionResponse is the Interactions API's create/get shape (GAPI-3). The
// agent's work arrives as a typed list of steps (user_input, thought,
// function_call, model_output, …); the report is the text content of the
// model_output steps. The fields gravity reads: the id, the status, those steps,
// and an error message when the run failed.
type interactionResponse struct {
	Name   string `json:"name"`
	ID     string `json:"id"`
	Status string `json:"status"`
	Steps  []struct {
		Type    string `json:"type"`
		Content []struct {
			Type      string `json:"type"`
			Text      string `json:"text"`
			Citations []struct {
				Title string `json:"title"`
				URI   string `json:"uri"`
			} `json:"citations"`
		} `json:"content"`
	} `json:"steps"`
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
	// Interactions API revision 2026-05-20 reports failures in a plural
	// `errors` array: [{"code":"RESOURCE_EXHAUSTED","message":"..."}].
	Errors []struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"errors"`
}

// Run creates the research interaction and polls it to a terminal status,
// returning the cited report (GAPI-3). It announces the interaction id via
// OnCreated before any polling, stops early when ctx is cancelled or the
// runner's timeout elapses (returning the partial report carrying ID so the
// caller can tell the user how to resume), and returns a structured error on an
// HTTP or decode failure. A failed interaction returns a report with Status
// failed and its error, not a Go error, so the caller can show the cause.
func (r *ResearchRunner) Run(ctx context.Context, question string, max bool) (ResearchReport, error) {
	body, err := json.Marshal(CreateResearchBody(question, max))
	if err != nil {
		return ResearchReport{}, err
	}
	req, err := CreateResearchRequest(r.APIKey, string(body))
	if err != nil {
		return ResearchReport{}, err
	}
	created, err := r.do(ctx, req)
	if err != nil {
		return ResearchReport{}, fmt.Errorf("create the research interaction: %w", err)
	}
	id := created.ID
	if id == "" {
		id = created.Name
	}
	if id == "" {
		return ResearchReport{}, fmt.Errorf("the research interaction returned no id to poll")
	}
	safeID := SafeID(id)
	if r.OnCreated != nil {
		r.OnCreated(safeID)
	}
	return r.pollLoop(ctx, id, safeID, created)
}

// Status fetches the current state of an existing research interaction once,
// returning its report if completed or its current status otherwise.
func (r *ResearchRunner) Status(ctx context.Context, id string) (ResearchReport, error) {
	req, err := PollRequest(r.APIKey, id)
	if err != nil {
		return ResearchReport{}, err
	}
	ir, err := r.do(ctx, req)
	if err != nil {
		return ResearchReport{ID: SafeID(id)}, fmt.Errorf("check the research interaction: %w", err)
	}
	rep := report(ir)
	if rep.ID == "" {
		rep.ID = SafeID(id)
	}
	return rep, nil
}

// Resume polls an existing research interaction until it reaches a terminal
// status or the timeout/context expires.
func (r *ResearchRunner) Resume(ctx context.Context, id string) (ResearchReport, error) {
	req, err := PollRequest(r.APIKey, id)
	if err != nil {
		return ResearchReport{}, err
	}
	cur, err := r.do(ctx, req)
	if err != nil {
		return ResearchReport{ID: SafeID(id)}, fmt.Errorf("poll the research interaction: %w", err)
	}
	return r.pollLoop(ctx, id, SafeID(id), cur)
}

func (r *ResearchRunner) pollLoop(ctx context.Context, rawID, safeID string, current interactionResponse) (ResearchReport, error) {
	interval := r.Interval
	if interval <= 0 {
		interval = 10 * time.Second
	}
	timeout := r.effectiveTimeout()
	started := r.clockNow()
	for {
		cur := InteractionStatus(current.Status)
		if r.OnStatus != nil {
			r.OnStatus(cur)
		}
		if cur.Terminal() {
			rep := report(current)
			if rep.ID == "" {
				rep.ID = safeID
			}
			return rep, nil
		}
		if r.clockNow().Sub(started) >= timeout {
			return ResearchReport{ID: safeID, Status: cur}, context.DeadlineExceeded
		}
		if err := r.wait(ctx, interval); err != nil {
			return ResearchReport{ID: safeID, Status: cur}, err
		}
		remaining := timeout - r.clockNow().Sub(started)
		if remaining <= 0 {
			return ResearchReport{ID: safeID, Status: cur}, context.DeadlineExceeded
		}
		poll, err := PollRequest(r.APIKey, rawID)
		if err != nil {
			return ResearchReport{ID: safeID, Status: cur}, err
		}
		pollTimeout := defaultPollRequestTimeout
		if remaining < pollTimeout {
			pollTimeout = remaining
		}
		pollCtx, pollCancel := context.WithTimeout(ctx, pollTimeout)
		current, err = r.do(pollCtx, poll)
		pollCancel()
		if err != nil {
			if errors.Is(err, context.DeadlineExceeded) && (r.clockNow().Sub(started) >= timeout || remaining <= pollTimeout) {
				return ResearchReport{ID: safeID, Status: cur}, context.DeadlineExceeded
			}
			return ResearchReport{ID: safeID, Status: cur}, fmt.Errorf("poll the research interaction: %w", err)
		}
	}
}

func (r *ResearchRunner) do(ctx context.Context, req *http.Request) (interactionResponse, error) {
	client := gemapiHTTPClient(r.Client)
	resp, err := client.Do(req.WithContext(ctx))
	if err != nil {
		return interactionResponse{}, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return interactionResponse{}, fmt.Errorf("read interactions API response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return interactionResponse{}, fmt.Errorf("interactions API returned %d: %s", resp.StatusCode, sanitize(string(data)))
	}
	var ir interactionResponse
	if err := json.Unmarshal(data, &ir); err != nil {
		return interactionResponse{}, fmt.Errorf("decode the interaction: %w", err)
	}
	return ir, nil
}

// report flattens an interaction response into a ResearchReport (GAPI-3): the
// text of the model_output steps, their citations, and the error when it failed.
// Only model_output steps are read, so a thought or a function_call step does not
// leak into the report. Every field is backend text printed to the terminal, so
// control and escape characters are stripped here (SEC-3), protecting every
// consumer; newlines in the body are kept.
func interactionErrorMessage(ir interactionResponse) string {
	var parts []string
	for _, e := range ir.Errors {
		msg := strings.TrimSpace(e.Message)
		code := strings.TrimSpace(e.Code)
		switch {
		case code != "" && msg != "":
			parts = append(parts, code+": "+msg)
		case msg != "":
			parts = append(parts, msg)
		case code != "":
			parts = append(parts, code)
		}
	}
	if len(parts) == 0 {
		msg := strings.TrimSpace(ir.Error.Message)
		code := strings.TrimSpace(ir.Error.Code)
		switch {
		case code != "" && msg != "":
			parts = append(parts, code+": "+msg)
		case msg != "":
			parts = append(parts, msg)
		case code != "":
			parts = append(parts, code)
		}
	}
	return scrub(strings.Join(parts, "; "), false)
}

func report(ir interactionResponse) ResearchReport {
	id := ir.ID
	if id == "" {
		id = ir.Name
	}
	rep := ResearchReport{ID: SafeID(id), Status: InteractionStatus(ir.Status), Error: interactionErrorMessage(ir)}
	for _, s := range ir.Steps {
		if s.Type != "model_output" {
			continue
		}
		for _, c := range s.Content {
			if c.Type == "text" {
				rep.Text += c.Text
			}
			for _, cit := range c.Citations {
				rep.Citations = append(rep.Citations, Citation{Title: scrub(cit.Title, false), URI: scrub(cit.URI, false)})
			}
		}
	}
	rep.Text = scrub(rep.Text, true)
	return rep
}

// SafeID renders a backend interaction id with control characters stripped, for
// printing (SEC-3).
func SafeID(id string) string { return scrub(id, false) }

// SafeStatus renders a backend status with control characters stripped, for
// printing (SEC-3): the status is one of the known words, but it is backend text.
func SafeStatus(s InteractionStatus) string { return scrub(string(s), false) }

// scrub removes C0/C1 control characters and ESC from backend text (SEC-3).
// keepNewlines preserves \n and \t for a multi-line report body; otherwise they
// become spaces.
func scrub(s string, keepNewlines bool) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, c := range s {
		switch {
		case c == '\n' || c == '\t':
			if keepNewlines {
				b.WriteRune(c)
			} else {
				b.WriteByte(' ')
			}
		case c < 0x20 || (c >= 0x7f && c <= 0x9f):
			// drop ESC and the other control characters
		default:
			b.WriteRune(c)
		}
	}
	return b.String()
}

// sanitize strips control characters from a backend error body before it is
// printed, so a hostile body cannot inject terminal escapes.
func sanitize(s string) string {
	const cap = 512
	out := make([]rune, 0, cap)
	for _, c := range s {
		if len(out) >= cap {
			break
		}
		if c == '\n' || c == '\t' {
			out = append(out, ' ')
			continue
		}
		if c < 0x20 || (c >= 0x7f && c <= 0x9f) {
			continue
		}
		out = append(out, c)
	}
	return string(out)
}
