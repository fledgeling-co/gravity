package model

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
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
		"data: {\"response\":{\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"hi\"}]}}]}}\n\n")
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
		"data: {\"candidates\":[{\"content\":{\"parts\":[{\"functionCall\":{\"name\":\"view_file\",\"args\":{\"path\":\"main.go\"}}}]}}]}\n\n")
	var calls int
	for ev := range DecodeSSE(context.Background(), body, false) {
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
