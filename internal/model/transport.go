package model

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/fledgeling-co/gravity/internal/errs"
)

// Streaming transport (PRD §8.1, MODEL-1, LOOP-2). The model layer builds a
// Request and an envelope; this is the piece that actually sends it and decodes
// the streamed reply. Transport is the injectable seam: HTTPTransport talks to a
// real endpoint, and tests drive a scripted fake, so the loop is exercised
// without live model access (ENG-3).
//
// The wire shape is the documented generateContent SSE stream: `data: <json>` per
// event, each a GenerateContentResponse. The Cloud Code Assist subscription path
// wraps each event in a {"response": …} envelope (AUTH-10); unwrapResponse: true
// peels it. The exact subscription wrapper is confirmed against a live capture in
// M1 (§24 q9); the content shape below is the public one and does not change.

// StreamEvent is one decoded chunk from the model.
type StreamEvent struct {
	Parts        []Part // content parts in this chunk (text, function calls, thoughts)
	Usage        *Usage // set on the final chunk when the response carries usageMetadata
	FinishReason string // set on the last chunk of a candidate
	Err          error  // a transport or decode error ends the stream
}

// Transport sends a Request and streams decoded events. The channel closes when
// the stream ends; a terminal error arrives as a StreamEvent with Err set.
type Transport interface {
	Stream(ctx context.Context, r Request) (<-chan StreamEvent, error)
}

// apiStreamError is an inline Google API error payload emitted inside an SSE event.
type apiStreamError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Status  string `json:"status"`
}

// genContentResponse is the decoded JSON of one SSE event (the public shape).
type genContentResponse struct {
	Candidates []struct {
		Content      Content `json:"content"`
		FinishReason string  `json:"finishReason"`
	} `json:"candidates"`
	PromptFeedback *struct {
		BlockReason        string `json:"blockReason"`
		BlockReasonMessage string `json:"blockReasonMessage"`
	} `json:"promptFeedback"`
	Error         *apiStreamError `json:"error"`
	UsageMetadata *struct {
		PromptTokenCount        int `json:"promptTokenCount"`
		CandidatesTokenCount    int `json:"candidatesTokenCount"`
		CachedContentTokenCount int `json:"cachedContentTokenCount"`
		ThoughtsTokenCount      int `json:"thoughtsTokenCount"`
	} `json:"usageMetadata"`
}

// responseEnvelope is the Cloud Code Assist wrapper around each event (AUTH-10).
type responseEnvelope struct {
	Response json.RawMessage `json:"response"`
	Error    *apiStreamError `json:"error"`
}

func streamAPIError(e *apiStreamError, raw []byte) error {
	if aip := errs.ParseAIP(raw); aip != nil {
		return aip
	}
	msg := sanitizeForTerminal(e.Message)
	status := sanitizeForTerminal(e.Status)
	if e.Code > 0 {
		if status != "" && msg != "" {
			return fmt.Errorf("model stream error (%d %s): %s", e.Code, status, msg)
		}
		if msg != "" {
			return fmt.Errorf("model stream error (%d): %s", e.Code, msg)
		}
		return fmt.Errorf("model stream error (%d %s)", e.Code, status)
	}
	if msg == "" {
		msg = status
	}
	if msg == "" {
		msg = "unknown stream error"
	}
	return fmt.Errorf("model stream error: %s", msg)
}

// DecodeSSE reads an `alt=sse` body and emits one StreamEvent per data event. It
// closes out when the body ends or ctx is cancelled. unwrapResponse peels the
// Cloud Code {"response": …} envelope first (subscription path).
func DecodeSSE(ctx context.Context, body io.Reader, unwrapResponse bool) <-chan StreamEvent {
	out := make(chan StreamEvent)
	go func() {
		defer close(out)
		sc := bufio.NewScanner(body)
		sc.Buffer(make([]byte, 0, 64*1024), 8*1024*1024) // SSE events can be large
		sawFinish := false
		for sc.Scan() {
			line := sc.Text()
			if !strings.HasPrefix(line, "data:") {
				continue // comments, event: lines and blank separators
			}
			payload := strings.TrimSpace(line[len("data:"):])
			if payload == "" || payload == "[DONE]" {
				continue
			}
			raw := []byte(payload)
			if unwrapResponse {
				var env responseEnvelope
				if err := json.Unmarshal(raw, &env); err == nil {
					if env.Error != nil {
						send(ctx, out, StreamEvent{Err: streamAPIError(env.Error, raw)})
						return
					}
					if len(env.Response) > 0 {
						raw = env.Response
					}
				}
			}
			var gc genContentResponse
			if err := json.Unmarshal(raw, &gc); err != nil {
				send(ctx, out, StreamEvent{Err: fmt.Errorf("decode sse event: %w", err)})
				return
			}
			if gc.Error != nil {
				send(ctx, out, StreamEvent{Err: streamAPIError(gc.Error, raw)})
				return
			}
			if gc.PromptFeedback != nil && gc.PromptFeedback.BlockReason != "" {
				reason := sanitizeForTerminal(gc.PromptFeedback.BlockReason)
				msg := sanitizeForTerminal(gc.PromptFeedback.BlockReasonMessage)
				if msg != "" {
					send(ctx, out, StreamEvent{Err: fmt.Errorf("prompt blocked (%s): %s", reason, msg)})
				} else {
					send(ctx, out, StreamEvent{Err: fmt.Errorf("prompt blocked (%s)", reason)})
				}
				return
			}
			ev := StreamEvent{}
			if len(gc.Candidates) > 0 {
				ev.Parts = gc.Candidates[0].Content.Parts
				ev.FinishReason = gc.Candidates[0].FinishReason
				if ev.FinishReason != "" {
					sawFinish = true
				}
			}
			if gc.UsageMetadata != nil {
				ev.Usage = &Usage{
					InputTokens:       gc.UsageMetadata.PromptTokenCount,
					CachedInputTokens: gc.UsageMetadata.CachedContentTokenCount,
					OutputTokens:      gc.UsageMetadata.CandidatesTokenCount,
					ThoughtTokens:     gc.UsageMetadata.ThoughtsTokenCount,
				}
			}
			if !send(ctx, out, ev) {
				return
			}
		}
		if err := sc.Err(); err != nil {
			send(ctx, out, StreamEvent{Err: err})
			return
		}
		if ctx.Err() != nil {
			return
		}
		if !sawFinish {
			send(ctx, out, StreamEvent{Err: fmt.Errorf("gemini stream truncated before finishReason")})
		}
	}()
	return out
}

func send(ctx context.Context, out chan<- StreamEvent, ev StreamEvent) bool {
	select {
	case out <- ev:
		return true
	case <-ctx.Done():
		return false
	}
}

// HTTPTransport is the real transport. It POSTs a built body to a URL with the
// headers a backend needs, and streams the SSE reply. The body builder and
// header setter are injected so the subscription envelope (AUTH-10), api-key and
// gateway (MODEL-10) paths share one transport.
type HTTPTransport struct {
	Client         *http.Client
	URL            string
	UnwrapResponse bool
	// Build renders the request body for r (the envelope, or the bare request).
	Build func(r Request) ([]byte, error)
	// SetHeaders sets auth, content-type and User-Agent on the request. Returning an
	// error aborts the request before it is sent, so a backend that cannot produce a
	// credential (e.g. a token refresh that failed) never sends an unauthenticated
	// request presenting as the client.
	SetHeaders func(h http.Header) error
	// Retry bounds the retries of a call that fails with a retryable status
	// (MODEL-8); nil uses DefaultRetryPolicy.
	Retry *RetryPolicy
}

// Stream sends r and returns the decoded event channel (MODEL-1, LOOP-2). A
// retryable status is retried with backoff before any of the reply streams
// (MODEL-8); an error mid-stream is not, because part of the reply has already
// been delivered.
func (t *HTTPTransport) Stream(ctx context.Context, r Request) (<-chan StreamEvent, error) {
	if strings.TrimSpace(t.URL) == "" {
		return nil, fmt.Errorf("model transport: empty or invalid endpoint URL")
	}
	body, err := t.Build(r)
	if err != nil {
		return nil, err
	}
	newReq := func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.URL, bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		if t.SetHeaders != nil {
			if err := t.SetHeaders(req.Header); err != nil {
				return nil, err
			}
		}
		return req, nil
	}
	resp, status, hdr, data, err := doWithRetry(ctx, clientOrDefault(t.Client), policyOrDefault(t.Retry), newReq)
	if err != nil {
		return nil, err
	}
	if resp == nil {
		if e := errs.ParseAIP(data); e != nil {
			if status == http.StatusTooManyRequests && e.Reason == errs.ReasonModelBackendError {
				e = errs.New(errs.ReasonModelRateLimited, sanitizeForTerminal(e.Message), e.Metadata)
			}
			if status == http.StatusTooManyRequests || e.Reason == errs.ReasonModelRateLimited {
				attachRateLimitHeaders(e, hdr)
			}
			return nil, e
		}
		if status == http.StatusTooManyRequests {
			msg := sanitizeForTerminal(backendMessage(data))
			if msg == "" {
				msg = "model backend returned HTTP 429"
			}
			e := errs.New(errs.ReasonModelRateLimited, msg, map[string]string{"httpStatus": "429"})
			attachRateLimitHeaders(e, hdr)
			return nil, e
		}
		return nil, fmt.Errorf("model backend returned %d: %q", status, sanitizeForTerminal(string(data)))
	}
	out := make(chan StreamEvent)
	go func() {
		defer close(out)
		defer resp.Body.Close()
		for ev := range DecodeSSE(ctx, resp.Body, t.UnwrapResponse) {
			if !send(ctx, out, ev) {
				return
			}
		}
	}()
	return out, nil
}

func noRedirect(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}

// modelHTTPClient is the client a transport uses when none is injected: no
// overall deadline below HTTPTimeout, because thinking and output share one
// streamed response and a long one is not a hung one (MODEL-6). Redirects are
// blocked so API keys and bearer tokens cannot leak cross-origin or downgrade
// from HTTPS to HTTP.
var modelHTTPClient = &http.Client{
	Timeout:       HTTPTimeout,
	CheckRedirect: noRedirect,
}

func clientOrDefault(c *http.Client) *http.Client {
	if c == nil {
		return modelHTTPClient
	}
	if c.CheckRedirect != nil {
		return c
	}
	cp := *c
	cp.CheckRedirect = noRedirect
	return &cp
}

func policyOrDefault(p *RetryPolicy) RetryPolicy {
	if p == nil {
		return DefaultRetryPolicy
	}
	return *p
}

// sanitizeForTerminal strips control characters (C0/C1, including ESC) from
// backend-supplied text and caps it, so a hostile backend error body cannot
// inject terminal escape sequences when the error is printed. The caller quotes
// the result with %q as a second layer.
func sanitizeForTerminal(s string) string {
	const cap = 512
	var b strings.Builder
	for _, r := range s {
		if r == '\n' || r == '\t' {
			b.WriteRune(' ')
			continue
		}
		if r < 0x20 || (r >= 0x7f && r <= 0x9f) {
			continue // C0 and C1 control characters, including ESC (0x1b)
		}
		b.WriteRune(r)
		if b.Len() >= cap {
			b.WriteString("…")
			break
		}
	}
	return strings.TrimSpace(b.String())
}
