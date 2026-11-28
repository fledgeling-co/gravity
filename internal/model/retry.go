package model

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// retryableStatuses are the HTTP statuses Gravity retries with backoff (MODEL-8).
var retryableStatuses = map[int]bool{429: true, 500: true, 503: true, 504: true}

// Retryable reports whether an HTTP status warrants a retry (MODEL-8). Gravity
// never retries other statuses and never fails over to a different model.
func Retryable(status int) bool { return retryableStatuses[status] }

// Backoff returns the delay before retry `attempt` (0-based): exponential from
// base, capped at max, with full jitter (MODEL-8). rnd returns a value in [0,1);
// pass a real random source in production and a fixed one in tests.
func Backoff(attempt int, base, max time.Duration, rnd func() float64) time.Duration {
	d := base
	for i := 0; i < attempt; i++ {
		d *= 2
		if d <= 0 || d > max { // overflow or past the cap
			d = max
			break
		}
	}
	if d > max {
		d = max
	}
	return time.Duration(rnd() * float64(d))
}

// RetryPolicy bounds the retries of one model call (MODEL-8): at most
// MaxRetries after the first attempt, each waiting Backoff(attempt, Base, Max).
type RetryPolicy struct {
	MaxRetries int
	Base, Max  time.Duration
}

// DefaultRetryPolicy is four retries from a one-second base, capped at thirty
// seconds a wait: a target set by this document, so a transient overload (a 503
// "model overloaded" was observed live on 2026-11-24) costs at most about a
// minute before the turn reports it.
var DefaultRetryPolicy = RetryPolicy{MaxRetries: 4, Base: time.Second, Max: 30 * time.Second}

// RetryEvent is one retry of a model call, reported so the run records each as
// its own event (MODEL-8).
type RetryEvent struct {
	Attempt int           // 1-based retry number
	Max     int           // the policy's MaxRetries
	Status  int           // the HTTP status that caused it
	Delay   time.Duration // the wait before this retry
	Message string        // the backend's message, cleaned for a terminal
}

type retryObserverKey struct{}

// WithRetryObserver returns a context whose model calls report each retry to fn.
// It rides the context so one transport can serve the loop and its subagents,
// each recording its own retries.
func WithRetryObserver(ctx context.Context, fn func(RetryEvent)) context.Context {
	return context.WithValue(ctx, retryObserverKey{}, fn)
}

func observeRetry(ctx context.Context, ev RetryEvent) {
	if fn, ok := ctx.Value(retryObserverKey{}).(func(RetryEvent)); ok && fn != nil {
		fn(ev)
	}
}

// retryableTransportError reports whether a client.Do transport error is a
// transient network failure (EOF, reset, pipe, or timeout) while ctx is still
// live. Context cancellation/deadline and non-transient errors fail immediately.
func retryableTransportError(ctx context.Context, err error) bool {
	if err == nil || ctx.Err() != nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.EPIPE) {
		return true
	}
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

// doWithRetry sends the request newReq builds, retrying a retryable status or
// transient network error with backoff (MODEL-8). It returns the response when
// the status is 200, with the body unread; otherwise the final status and its
// (bounded) body, already closed. A wait the server asks for (Retry-After, or
// RetryInfo.retryDelay) is honoured when it fits under the policy's cap; when it
// does not — a quota that resets in an hour — the call is not retried, since an
// earlier retry cannot succeed.
func doWithRetry(ctx context.Context, client *http.Client, pol RetryPolicy, newReq func() (*http.Request, error)) (*http.Response, int, []byte, error) {
	for attempt := 0; ; attempt++ {
		req, err := newReq()
		if err != nil {
			return nil, 0, nil, err
		}
		resp, err := client.Do(req)
		if err != nil {
			if !retryableTransportError(ctx, err) || attempt >= pol.MaxRetries {
				return nil, 0, nil, err
			}
			delay := Backoff(attempt, pol.Base, pol.Max, rand.Float64)
			observeRetry(ctx, RetryEvent{Attempt: attempt + 1, Max: pol.MaxRetries, Status: 0,
				Delay: delay, Message: sanitizeForTerminal(err.Error())})
			t := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				t.Stop()
				return nil, 0, nil, ctx.Err()
			case <-t.C:
			}
			continue
		}
		if resp.StatusCode == http.StatusOK {
			return resp, http.StatusOK, nil, nil
		}
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
		resp.Body.Close()
		if !Retryable(resp.StatusCode) || attempt >= pol.MaxRetries {
			return nil, resp.StatusCode, data, nil
		}
		delay := Backoff(attempt, pol.Base, pol.Max, rand.Float64)
		if asked, ok := serverDelay(resp.Header, data); ok {
			if asked > pol.Max {
				return nil, resp.StatusCode, data, nil
			}
			if asked > delay {
				delay = asked
			}
		}
		observeRetry(ctx, RetryEvent{Attempt: attempt + 1, Max: pol.MaxRetries, Status: resp.StatusCode,
			Delay: delay, Message: sanitizeForTerminal(backendMessage(data))})
		t := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			t.Stop()
			return nil, 0, nil, ctx.Err()
		case <-t.C:
		}
	}
}

// serverDelay reads the wait a backend asked for: a Retry-After header in
// seconds, or a google.rpc.RetryInfo detail's retryDelay ("17s", "1.5s").
func serverDelay(h http.Header, body []byte) (time.Duration, bool) {
	if v := strings.TrimSpace(h.Get("Retry-After")); v != "" {
		if s, err := strconv.Atoi(v); err == nil && s >= 0 {
			return time.Duration(s) * time.Second, true
		}
	}
	var env struct {
		Error struct {
			Details []struct {
				Type       string `json:"@type"`
				RetryDelay string `json:"retryDelay"`
			} `json:"details"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &env) != nil {
		return 0, false
	}
	for _, d := range env.Error.Details {
		if strings.HasSuffix(d.Type, "RetryInfo") && d.RetryDelay != "" {
			if dur, err := time.ParseDuration(d.RetryDelay); err == nil && dur >= 0 {
				return dur, true
			}
		}
	}
	return 0, false
}

// backendMessage is the error.message of an AIP error body, or the body itself.
func backendMessage(body []byte) string {
	var env struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &env) == nil && env.Error.Message != "" {
		return env.Error.Message
	}
	return string(body)
}
