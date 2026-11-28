package account

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fledgeling-co/gravity/internal/errs"
)

func TestParseRetryAfterHeader(t *testing.T) {
	now := time.Date(2026, 11, 29, 4, 0, 0, 0, time.UTC)

	// Delta seconds.
	d, ts, src, ok := ParseRetryAfterHeader("45", now)
	if !ok || d != 45*time.Second || !ts.Equal(now.Add(45*time.Second)) || src != "retry-after-seconds" {
		t.Fatalf("seconds parse = (%s, %s, %s, %v)", d, ts, src, ok)
	}

	// HTTP-date (RFC1123 GMT).
	future := now.Add(90 * time.Second).Format(http.TimeFormat)
	d2, _, src2, ok2 := ParseRetryAfterHeader(future, now)
	if !ok2 || d2 != 90*time.Second || src2 != "retry-after-date" {
		t.Fatalf("http-date parse = (%s, %s, %v)", d2, src2, ok2)
	}

	// Past HTTP-date clamps to 0.
	past := now.Add(-10 * time.Second).Format(http.TimeFormat)
	d3, _, _, ok3 := ParseRetryAfterHeader(past, now)
	if !ok3 || d3 != 0 {
		t.Fatalf("past date parse = (%s, %v), want (0, true)", d3, ok3)
	}

	// RFC3339 reset timestamp.
	rfc := now.Add(2 * time.Minute).Format(time.RFC3339)
	d4, _, src4, ok4 := ParseRetryAfterHeader(rfc, now)
	if !ok4 || d4 != 2*time.Minute || src4 != "reset-timestamp" {
		t.Fatalf("rfc3339 parse = (%s, %s, %v)", d4, src4, ok4)
	}

	// Reject NaN / +Inf / -Inf; clamp huge finite floats so time.Duration never overflows negative.
	for _, bad := range []string{"+Inf", "-Inf", "Inf", "NaN", "-5"} {
		if d, _, _, ok := ParseRetryAfterHeader(bad, now); ok {
			t.Fatalf("ParseRetryAfterHeader(%q) unexpectedly succeeded with delay=%s", bad, d)
		}
	}
	dHuge, _, srcHuge, okHuge := ParseRetryAfterHeader("1e20", now)
	if !okHuge || dHuge <= 0 || srcHuge != "retry-after-seconds" {
		t.Fatalf("ParseRetryAfterHeader('1e20') = (%s, %s, %v), want positive clamped duration", dHuge, srcHuge, okHuge)
	}
	hugeErr := &RetryAfterError{
		Err:        errs.New(errs.ReasonModelRateLimited, "rate limited", nil),
		RetryAfter: "1e20",
	}
	resHuge, errHuge := WaitForReset(context.Background(), hugeErr, AutoResumeOptions{
		Enabled: true,
		MaxWait: time.Minute,
	}, nil)
	if resHuge.Resumed || errHuge == nil || !strings.Contains(errHuge.Error(), "exceeds auto-resume cap") {
		t.Fatalf("WaitForReset('1e20') must fail MaxWait cap, got (%+v, %v)", resHuge, errHuge)
	}
}

func TestParseResetTime_EligibilityAndMetadata(t *testing.T) {
	now := time.Date(2026, 11, 29, 4, 0, 0, 0, time.UTC)

	// 1. Terminal errors must NEVER auto-resume.
	for _, reason := range []errs.Reason{
		errs.ReasonTOSViolation,
		errs.ReasonSubscriptionAuthExpired,
		errs.ReasonBudgetExhausted,
		errs.ReasonUnsupportedClient,
	} {
		err := errs.New(reason, "terminal refusal", nil)
		if info, ok := ParseResetTime(err, now, 10*time.Second); ok {
			t.Fatalf("reason %s must not auto-resume, got %+v", reason, info)
		}
	}

	// 2. MODEL_RATE_LIMITED with epoch metadata parses cleanly.
	epoch := strconv.FormatInt(now.Add(75*time.Second).Unix(), 10)
	rlErr := errs.New(errs.ReasonModelRateLimited, "quota reached", map[string]string{"quotaResetTime": epoch})
	info, ok := ParseResetTime(rlErr, now, 10*time.Second)
	if !ok || info.Delay != 75*time.Second || info.Source != "reset-timestamp" {
		t.Fatalf("epoch metadata parse = (%+v, %v)", info, ok)
	}

	// 3. Wrapped RetryAfterError parses HTTP-date cleanly.
	wrapped := &RetryAfterError{
		Err:        errs.New(errs.ReasonModelRateLimited, "429", nil),
		RetryAfter: now.Add(20 * time.Second).Format(http.TimeFormat),
	}
	info2, ok2 := ParseResetTime(wrapped, now, 10*time.Second)
	if !ok2 || info2.Delay != 20*time.Second || info2.Source != "retry-after-date" {
		t.Fatalf("RetryAfterError parse = (%+v, %v)", info2, ok2)
	}
}

func TestWaitForReset_DisabledWaitCapAndCancel(t *testing.T) {
	rlErr := &RetryAfterError{
		Err:        errs.New(errs.ReasonModelRateLimited, "rate limited", nil),
		RetryAfter: "0.04", // 40ms
	}

	// 1. Disabled returns immediately without waiting.
	res, err := WaitForReset(context.Background(), rlErr, AutoResumeOptions{Enabled: false}, nil)
	if res.Resumed || !errors.Is(err, rlErr) {
		t.Fatalf("disabled WaitForReset = (%+v, %v)", res, err)
	}

	// 2. Enabled waits for reset window, invokes onTick, and returns Resumed=true.
	var ticks atomic.Int32
	res2, err2 := WaitForReset(context.Background(), rlErr, AutoResumeOptions{
		Enabled:      true,
		MaxWait:      time.Second,
		TickInterval: 10 * time.Millisecond,
	}, func(ev TickEvent) {
		ticks.Add(1)
	})
	if err2 != nil || !res2.Resumed || ticks.Load() < 2 {
		t.Fatalf("enabled WaitForReset = (%+v, %v, ticks=%d)", res2, err2, ticks.Load())
	}

	// 3. Reset exceeding MaxWait fails fast without blocking.
	longErr := &RetryAfterError{
		Err:        errs.New(errs.ReasonModelRateLimited, "quota exhausted", nil),
		RetryAfter: "3600",
	}
	start := time.Now()
	res3, err3 := WaitForReset(context.Background(), longErr, AutoResumeOptions{
		Enabled: true,
		MaxWait: 2 * time.Minute,
	}, nil)
	if res3.Resumed || err3 == nil || !strings.Contains(err3.Error(), "exceeds auto-resume cap") {
		t.Fatalf("expected cap refusal, got (%+v, %v)", res3, err3)
	}
	if time.Since(start) > 200*time.Millisecond {
		t.Fatalf("cap refusal should fail immediately, took %s", time.Since(start))
	}

	// 4. Context cancellation aborts immediately.
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(15 * time.Millisecond)
		cancel()
	}()
	slowErr := &RetryAfterError{
		Err:        errs.New(errs.ReasonModelRateLimited, "rate limited", nil),
		RetryAfter: "5",
	}
	startCancel := time.Now()
	res4, err4 := WaitForReset(ctx, slowErr, AutoResumeOptions{
		Enabled:      true,
		MaxWait:      time.Minute,
		TickInterval: 5 * time.Millisecond,
	}, nil)
	if res4.Resumed || !errors.Is(err4, context.Canceled) {
		t.Fatalf("expected context.Canceled, got (%+v, %v)", res4, err4)
	}
	if time.Since(startCancel) > 500*time.Millisecond {
		t.Fatalf("cancellation took too long: %s", time.Since(startCancel))
	}
}
