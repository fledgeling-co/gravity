package model

import (
	"context"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/fledgeling-co/gravity/internal/errs"
)

// MODEL-1/LOOP-2: the transport POSTs and decodes a streamed generateContent reply.
func TestHTTPTransportStream(t *testing.T) {
	// a fake SSE endpoint that streams two text chunks then usage
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		fl := w.(http.Flusher)
		io := func(s string) { w.Write([]byte(s)); fl.Flush() }
		io("data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"Hel\"}]}}]}\n\n")
		io("data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"lo\"}]},\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"promptTokenCount\":10,\"candidatesTokenCount\":2,\"cachedContentTokenCount\":7}}\n\n")
	}))
	defer srv.Close()

	tr := &HTTPTransport{
		URL:        srv.URL,
		Build:      func(r Request) ([]byte, error) { return []byte(`{}`), nil },
		SetHeaders: func(h http.Header) error { h.Set("Authorization", "Bearer tok"); return nil },
	}
	ch, err := tr.Stream(context.Background(), Request{Model: "m", Contents: []Content{{Role: RoleUser, Parts: []Part{{Text: "hi"}}}}})
	if err != nil {
		t.Fatal(err)
	}
	var text strings.Builder
	var usage *Usage
	var finish string
	for ev := range ch {
		if ev.Err != nil {
			t.Fatal(ev.Err)
		}
		for _, p := range ev.Parts {
			text.WriteString(p.Text)
		}
		if ev.Usage != nil {
			usage = ev.Usage
		}
		if ev.FinishReason != "" {
			finish = ev.FinishReason
		}
	}
	if text.String() != "Hello" {
		t.Errorf("assembled text = %q, want Hello", text.String())
	}
	if finish != "STOP" {
		t.Errorf("finish = %q", finish)
	}
	if usage == nil || usage.InputTokens != 10 || usage.CachedInputTokens != 7 || usage.OutputTokens != 2 {
		t.Errorf("usage = %+v", usage)
	}
}

// AUTH-10: the subscription path wraps each event in {"response": …}.
func TestDecodeSSEUnwrapResponse(t *testing.T) {
	body := strings.NewReader(
		"data: {\"response\":{\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"hi\"}]},\"finishReason\":\"STOP\"}]}}\n\n")
	var got string
	for ev := range DecodeSSE(context.Background(), body, true) {
		if ev.Err != nil {
			t.Fatal(ev.Err)
		}
		for _, p := range ev.Parts {
			got += p.Text
		}
	}
	if got != "hi" {
		t.Errorf("unwrapped text = %q, want hi", got)
	}
}

// function calls decode as parts, so the loop can dispatch them.
func TestDecodeSSEFunctionCall(t *testing.T) {
	body := strings.NewReader(
		"data: {\"candidates\":[{\"content\":{\"parts\":[{\"functionCall\":{\"name\":\"view_file\",\"args\":{\"path\":\"main.go\"}}}]},\"finishReason\":\"STOP\"}]}\n\n")
	var calls int
	for ev := range DecodeSSE(context.Background(), body, false) {
		if ev.Err != nil {
			t.Fatal(ev.Err)
		}
		for _, p := range ev.Parts {
			if p.IsCall() && p.FunctionCall.Name == "view_file" {
				calls++
			}
		}
	}
	if calls != 1 {
		t.Errorf("want 1 function call, got %d", calls)
	}
}

// A non-200 with an AIP error body surfaces the named reason (ERR-1, AUTH-11).
func TestHTTPTransportAIPError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		w.Write([]byte(`{"error":{"code":429,"message":"rate limited","status":"RESOURCE_EXHAUSTED","details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"MODEL_RATE_LIMITED","domain":"gravity"}]}}`))
	}))
	defer srv.Close()
	none := RetryPolicy{} // the error's shape, not the retries, is under test here
	tr := &HTTPTransport{URL: srv.URL, Build: func(Request) ([]byte, error) { return []byte(`{}`), nil }, Retry: &none}
	_, err := tr.Stream(context.Background(), Request{Model: "m"})
	if err == nil || !strings.Contains(err.Error(), "rate limited") {
		t.Fatalf("expected the AIP error surfaced, got %v", err)
	}
}

// A wait the server asks for that is longer than the policy's cap is not
// retried (a quota that resets in an hour cannot succeed sooner), and a
// cancelled context ends the wait at once (MODEL-8).
func TestRetryHonoursServerDelayAndCancellation(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Retry-After", "3600")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"code":429,"status":"RESOURCE_EXHAUSTED","message":"quota"}}`))
	}))
	defer srv.Close()
	pol := RetryPolicy{MaxRetries: 4, Base: time.Millisecond, Max: time.Second}
	tr := &HTTPTransport{URL: srv.URL, Build: func(Request) ([]byte, error) { return []byte("{}"), nil }, Retry: &pol}
	if _, err := tr.Stream(context.Background(), Request{}); err == nil {
		t.Fatal("a 429 should surface as an error")
	}
	if calls != 1 {
		t.Fatalf("a Retry-After past the cap was retried (%d calls)", calls)
	}

	calls = 0
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer slow.Close()
	long := RetryPolicy{MaxRetries: 4, Base: time.Hour, Max: time.Hour}
	tr = &HTTPTransport{URL: slow.URL, Build: func(Request) ([]byte, error) { return []byte("{}"), nil }, Retry: &long}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := tr.Stream(ctx, Request{})
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 5*time.Second {
		t.Fatalf("cancellation during a retry wait: err=%v after %s", err, time.Since(start))
	}
}

// b2-012: serverDelay prevents int64 overflow on huge Retry-After values,
// parses RFC 9110 HTTP-dates, and HTTPTransport propagates Retry-After and
// X-RateLimit-Reset onto MODEL_RATE_LIMITED metadata.
func TestRetryAfterOverflowHTTPDateAndPropagation(t *testing.T) {
	// 1. Huge Retry-After (> math.MaxInt64/1e9) clamps positive instead of wrapping negative.
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	d, ok := parseRetryAfter("9999999999999", now)
	if !ok || d != time.Duration(math.MaxInt64) {
		t.Fatalf("huge Retry-After = (%v, %v), want (MaxInt64, true)", d, ok)
	}

	// 2. HTTP-date Retry-After is parsed accurately.
	future := now.Add(90 * time.Second).Format(http.TimeFormat)
	d2, ok2 := parseRetryAfter(future, now)
	if !ok2 || d2 != 90*time.Second {
		t.Fatalf("HTTP-date Retry-After = (%v, %v), want (90s, true)", d2, ok2)
	}

	// 3. Overflowing Retry-After exceeds pol.Max so doWithRetry aborts without retrying,
	//    and HTTPTransport attaches retryAfter/rateLimitReset to errs.Error.Metadata.
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Retry-After", "9999999999999")
		w.Header().Set("X-RateLimit-Reset", "1799999999")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"code":429,"message":"quota exceeded"}}`))
	}))
	defer srv.Close()
	pol := RetryPolicy{MaxRetries: 4, Base: time.Millisecond, Max: time.Second}
	tr := &HTTPTransport{URL: srv.URL, Build: func(Request) ([]byte, error) { return []byte("{}"), nil }, Retry: &pol}
	_, err := tr.Stream(context.Background(), Request{})
	if calls != 1 {
		t.Fatalf("overflowing Retry-After was retried (%d calls)", calls)
	}
	var ge *errs.Error
	if !errors.As(err, &ge) || ge.Reason != errs.ReasonModelRateLimited {
		t.Fatalf("expected MODEL_RATE_LIMITED, got %v", err)
	}
	if ge.Metadata["retryAfter"] != "9999999999999" || ge.Metadata["rateLimitReset"] != "1799999999" {
		t.Fatalf("missing rate-limit metadata: %+v", ge.Metadata)
	}
}

// b2-002: modelHTTPClient, HTTPTransport, and Catalog must not follow redirects
// that would leak API keys or bearer tokens cross-origin or downgrade HTTPS.
func TestModelAndCatalogBlockRedirects(t *testing.T) {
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

	none := RetryPolicy{}
	tr := &HTTPTransport{
		URL:        redir.URL,
		Build:      func(Request) ([]byte, error) { return []byte("{}"), nil },
		SetHeaders: func(h http.Header) error { h.Set("x-goog-api-key", "secret"); return nil },
		Retry:      &none,
	}
	if _, err := tr.Stream(context.Background(), Request{}); err == nil {
		t.Fatal("HTTPTransport redirect must not succeed")
	}

	cat := NewCatalog(CatalogConfig{
		Endpoint: redir.URL,
		APIKey:   "secret",
		Backend:  BackendAPIKey,
	})
	if _, fromLive, err := cat.List(context.Background()); fromLive || err == nil {
		t.Fatalf("Catalog redirect must fail live fetch: fromLive=%v err=%v", fromLive, err)
	}
	if stolen != 0 {
		t.Fatalf("redirect target was hit %d times; credentials leaked", stolen)
	}
}

// b2-017: DecodeSSE emits a non-silent truncation error when EOF arrives
// without any finishReason (including tool-call turns).
func TestDecodeSSETruncatedStreamErrors(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
	}{
		{"text-only", "data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"half\"}]}}]}\n\n"},
		{"tool-call", "data: {\"candidates\":[{\"content\":{\"parts\":[{\"functionCall\":{\"name\":\"view_file\",\"args\":{\"path\":\"a.go\"}}}]}}]}\n\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var truncErr error
			for ev := range DecodeSSE(context.Background(), strings.NewReader(tc.body), false) {
				if ev.Err != nil {
					truncErr = ev.Err
				}
			}
			if truncErr == nil || !strings.Contains(truncErr.Error(), "truncated") {
				t.Fatalf("%s: expected truncation error, got %v", tc.name, truncErr)
			}
		})
	}
}
