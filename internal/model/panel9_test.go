package model

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Panel #9 + b2-013: promptFeedback.blockReason must surface as a stream error
// and strip terminal escape characters rather than decoding to an empty event.
func TestDecodeSSEPromptFeedbackError(t *testing.T) {
	body := strings.NewReader("data: {\"promptFeedback\":{\"blockReason\":\"SAFETY\\u001b[31m\",\"blockReasonMessage\":\"blocked\\u001b]52;c;eA==\\u0007\"}}\n\n")
	var gotErr error
	for ev := range DecodeSSE(context.Background(), body, false) {
		if ev.Err != nil {
			gotErr = ev.Err
		}
	}
	if gotErr == nil || !strings.Contains(gotErr.Error(), "SAFETY") {
		t.Fatalf("expected SAFETY promptFeedback error, got %v", gotErr)
	}
	if strings.ContainsRune(gotErr.Error(), 0x1b) || strings.ContainsRune(gotErr.Error(), 0x07) {
		t.Fatalf("SEC-3 escape survived in promptFeedback error: %q", gotErr.Error())
	}
}

// Panel #9: mid-stream {"error": ...} events (direct and wrapped) must surface
// as stream errors instead of decoding silently as empty events.
func TestDecodeSSEMidStreamError(t *testing.T) {
	for _, tc := range []struct {
		name   string
		unwrap bool
		line   string
	}{
		{"direct", false, "data: {\"error\":{\"code\":429,\"message\":\"quota hit\",\"status\":\"RESOURCE_EXHAUSTED\"}}\n\n"},
		{"wrapped", true, "data: {\"error\":{\"code\":503,\"message\":\"overloaded\",\"status\":\"UNAVAILABLE\"}}\n\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var gotErr error
			for ev := range DecodeSSE(context.Background(), strings.NewReader(tc.line), tc.unwrap) {
				if ev.Err != nil {
					gotErr = ev.Err
				}
			}
			if gotErr == nil {
				t.Fatalf("expected stream error for %s payload, got nil", tc.name)
			}
		})
	}
}

type flakyRoundTripper struct {
	calls atomic.Int32
	failN int32
}

func (f *flakyRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	n := f.calls.Add(1)
	if n <= f.failN {
		return nil, io.ErrUnexpectedEOF
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader("data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"ok\"}]},\"finishReason\":\"STOP\"}]}\n\n")),
	}, nil
}

// Panel #9: transient transport errors (e.g. unexpected EOF) retry within policy.
func TestDoWithRetryTransientTransportError(t *testing.T) {
	rt := &flakyRoundTripper{failN: 2}
	client := &http.Client{Transport: rt}
	pol := RetryPolicy{MaxRetries: 3, Base: time.Millisecond, Max: 5 * time.Millisecond}
	resp, status, _, _, err := doWithRetry(context.Background(), client, pol, func() (*http.Request, error) {
		return http.NewRequest(http.MethodPost, "http://example.invalid/stream", nil)
	})
	if err != nil {
		t.Fatalf("expected retry recovery, got err=%v", err)
	}
	defer resp.Body.Close()
	if status != http.StatusOK || rt.calls.Load() != 3 {
		t.Fatalf("status=%d calls=%d, want 200 after 3 attempts", status, rt.calls.Load())
	}

	// Cancelled context must fail immediately without retrying.
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	rt2 := &flakyRoundTripper{failN: 5}
	_, _, _, _, err = doWithRetry(cctx, &http.Client{Transport: rt2}, pol, func() (*http.Request, error) {
		return http.NewRequestWithContext(cctx, http.MethodPost, "http://example.invalid/stream", nil)
	})
	if err == nil || rt2.calls.Load() > 1 {
		t.Fatalf("cancelled context retried: err=%v calls=%d", err, rt2.calls.Load())
	}
	_ = errors.Is(err, context.Canceled)
}
