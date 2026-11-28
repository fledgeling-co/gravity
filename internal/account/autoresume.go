package account

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/fledgeling-co/gravity/internal/errs"
)

// Rate-limit auto-resume (MODEL-14, `auth.auto_resume_on_reset=true`).
//
// When a single-account session hits a rate limit or quota reset window and
// `auth.auto_resume_on_reset` is explicitly enabled, WaitForReset parses the
// backend's Retry-After header (delta seconds or HTTP-date) or reset timestamp
// and waits cleanly with a bounded, cancellable context countdown before
// resuming. Terminal refusals (TOS_VIOLATION, SUBSCRIPTION_AUTH_EXPIRED, etc.)
// are never auto-resumed.

const (
	// DefaultAutoResumeMaxWait bounds how long Gravity will wait automatically
	// for a rate-limit reset so a turn never hangs indefinitely.
	DefaultAutoResumeMaxWait = 15 * time.Minute
	// DefaultAutoResumeDelay is used when a rate-limit error carries no explicit
	// Retry-After or reset timestamp.
	DefaultAutoResumeDelay = 30 * time.Second
	// DefaultAutoResumeTick is how often WaitForReset invokes onTick.
	DefaultAutoResumeTick = time.Second
)

// RetryAfterError wraps an underlying rate-limit error with explicit HTTP
// header / reset timestamp context when available from the transport layer.
type RetryAfterError struct {
	Err        error
	RetryAfter string    // raw HTTP Retry-After value (delta seconds or HTTP-date)
	ResetAt    time.Time // optional parsed reset wall-clock time
}

func (e *RetryAfterError) Error() string {
	if e.Err != nil {
		return e.Err.Error()
	}
	return "rate limited"
}

func (e *RetryAfterError) Unwrap() error { return e.Err }

// ResetInfo holds the parsed wait duration and reset wall-clock time for a
// rate-limit error.
type ResetInfo struct {
	Delay   time.Duration
	ResetAt time.Time
	Source  string // "retry-after-seconds", "retry-after-date", "reset-timestamp", "retry-delay", "default-delay"
}

// AutoResumeOptions configures WaitForReset.
type AutoResumeOptions struct {
	Enabled      bool             // corresponds to auth.auto_resume_on_reset
	MaxWait      time.Duration    // 0 -> DefaultAutoResumeMaxWait
	DefaultDelay time.Duration    // 0 -> DefaultAutoResumeDelay
	TickInterval time.Duration    // 0 -> DefaultAutoResumeTick
	Now          func() time.Time // injectable clock for tests
}

// TickEvent reports remaining wait progress to the caller (e.g. TUI statusline).
type TickEvent struct {
	Remaining time.Duration
	Total     time.Duration
	ResetAt   time.Time
}

// WaitResult summarises a completed auto-resume wait.
type WaitResult struct {
	Resumed bool
	Waited  time.Duration
	ResetAt time.Time
	Source  string
}

// ParseRetryAfterHeader parses an HTTP Retry-After header value (either non-
// negative delta seconds or an HTTP-date per RFC 9110 §10.2.3) relative to now.
func ParseRetryAfterHeader(val string, now time.Time) (delay time.Duration, resetAt time.Time, source string, ok bool) {
	v := strings.TrimSpace(val)
	if v == "" {
		return 0, time.Time{}, "", false
	}
	// 1. Delta seconds (integer or decimal). Reject NaN/Inf and clamp huge
	// values to math.MaxInt64 so float64->time.Duration never wraps negative.
	if sec, err := strconv.ParseFloat(v, 64); err == nil {
		if math.IsNaN(sec) || math.IsInf(sec, 0) || sec < 0 {
			return 0, time.Time{}, "", false
		}
		maxSec := float64(math.MaxInt64) / float64(time.Second)
		var d time.Duration
		if sec >= maxSec {
			d = time.Duration(math.MaxInt64)
		} else {
			d = time.Duration(sec * float64(time.Second))
		}
		return d, now.Add(d), "retry-after-seconds", true
	}
	// 2. HTTP-date formats (RFC1123/GMT, RFC1123Z, RFC850, ANSIC).
	for _, layout := range []string{http.TimeFormat, time.RFC1123, time.RFC1123Z, time.RFC850, time.ANSIC} {
		if ts, err := time.Parse(layout, v); err == nil {
			d := ts.Sub(now)
			if d < 0 {
				d = 0
			}
			return d, ts, "retry-after-date", true
		}
	}
	// 3. RFC3339 / RFC3339Nano timestamp (used by some quota reset metadata).
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if ts, err := time.Parse(layout, v); err == nil {
			d := ts.Sub(now)
			if d < 0 {
				d = 0
			}
			return d, ts, "reset-timestamp", true
		}
	}
	// 4. Go duration string (e.g. "17s", "1m30s").
	if d, err := time.ParseDuration(v); err == nil && d >= 0 {
		return d, now.Add(d), "retry-delay", true
	}
	return 0, time.Time{}, "", false
}

var (
	inlineRetryAfterRe = regexp.MustCompile(`(?i)retry[-_ ]after[:=\s]+([^\s,;]+)`)
	inlineResetAtRe    = regexp.MustCompile(`(?i)reset(?:s|_at)?[:=\s]+(\d{4}-\d{2}-\d{2}T[0-9:.]+(?:Z|[+-]\d{2}:?\d{2}))`)
)

// ParseResetTime inspects err to determine whether it is a resumable rate-limit
// error and extracts its reset delay/timestamp (MODEL-14). Terminal refusals
// (TOS_VIOLATION, SUBSCRIPTION_AUTH_EXPIRED, BUDGET_EXHAUSTED, etc.) return
// ok=false so they are never auto-resumed.
func ParseResetTime(err error, now time.Time, defaultDelay time.Duration) (ResetInfo, bool) {
	if err == nil {
		return ResetInfo{}, false
	}
	if defaultDelay <= 0 {
		defaultDelay = DefaultAutoResumeDelay
	}

	// Never auto-resume terminal non-rate-limit errors.
	var ge *errs.Error
	hasGravityErr := errors.As(err, &ge)
	if hasGravityErr {
		switch ge.Reason {
		case errs.ReasonModelRateLimited:
			// Eligible for auto-resume.
		default:
			return ResetInfo{}, false
		}
	}

	var raErr *RetryAfterError
	hasRA := errors.As(err, &raErr)
	if !hasGravityErr && !hasRA {
		// Also reject arbitrary errors unless they carry explicit rate-limit status.
		return ResetInfo{}, false
	}

	// 1. Explicit RetryAfterError fields take highest precedence.
	if hasRA {
		if !raErr.ResetAt.IsZero() {
			d := raErr.ResetAt.Sub(now)
			if d < 0 {
				d = 0
			}
			return ResetInfo{Delay: d, ResetAt: raErr.ResetAt, Source: "reset-timestamp"}, true
		}
		if d, ts, src, ok := ParseRetryAfterHeader(raErr.RetryAfter, now); ok {
			return ResetInfo{Delay: d, ResetAt: ts, Source: src}, true
		}
	}

	// 2. Structured AIP-193 metadata fields.
	if hasGravityErr && len(ge.Metadata) > 0 {
		for _, key := range []string{"retryAfter", "retryDelay", "resetAt", "quotaResetTime", "rateLimitReset"} {
			val := strings.TrimSpace(ge.Metadata[key])
			if val == "" {
				continue
			}
			// Unix epoch timestamp (10+ digits) for x-ratelimit-reset style headers.
			if key == "rateLimitReset" || key == "resetAt" || key == "quotaResetTime" {
				if sec, perr := strconv.ParseInt(val, 10, 64); perr == nil && sec >= 1_000_000_000 {
					ts := time.Unix(sec, 0).UTC()
					d := ts.Sub(now)
					if d < 0 {
						d = 0
					}
					return ResetInfo{Delay: d, ResetAt: ts, Source: "reset-timestamp"}, true
				}
			}
			if d, ts, src, ok := ParseRetryAfterHeader(val, now); ok {
				return ResetInfo{Delay: d, ResetAt: ts, Source: src}, true
			}
		}
	}

	// 3. Fallback scan of error message for an ISO reset timestamp or Retry-After token.
	msg := err.Error()
	if m := inlineResetAtRe.FindStringSubmatch(msg); len(m) == 2 {
		if d, ts, src, ok := ParseRetryAfterHeader(m[1], now); ok {
			return ResetInfo{Delay: d, ResetAt: ts, Source: src}, true
		}
	}
	if m := inlineRetryAfterRe.FindStringSubmatch(msg); len(m) == 2 {
		if d, ts, src, ok := ParseRetryAfterHeader(m[1], now); ok {
			return ResetInfo{Delay: d, ResetAt: ts, Source: src}, true
		}
	}

	// 4. Rate-limited error without explicit reset metadata: use bounded default delay.
	return ResetInfo{
		Delay:   defaultDelay,
		ResetAt: now.Add(defaultDelay),
		Source:  "default-delay",
	}, true
}

// WaitForReset waits until a rate-limit reset completes when opts.Enabled is
// true, emitting periodic TickEvents and aborting immediately on ctx.Done()
// (MODEL-14).
//
// Returns:
//   - Resumed=true, err=nil when the reset window elapsed and the caller should retry.
//   - Resumed=false, err=<original or wrapped err> when auto-resume is disabled,
//     err is not resumable, wait exceeds opts.MaxWait, or ctx is cancelled.
func WaitForReset(ctx context.Context, err error, opts AutoResumeOptions, onTick func(TickEvent)) (WaitResult, error) {
	if !opts.Enabled {
		return WaitResult{}, err
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	maxWait := opts.MaxWait
	if maxWait <= 0 {
		maxWait = DefaultAutoResumeMaxWait
	}
	tickInterval := opts.TickInterval
	if tickInterval <= 0 {
		tickInterval = DefaultAutoResumeTick
	}

	start := nowFn()
	info, ok := ParseResetTime(err, start, opts.DefaultDelay)
	if !ok {
		return WaitResult{}, err
	}
	if info.Delay < 0 {
		return WaitResult{}, fmt.Errorf("invalid negative rate-limit delay %s: %w", info.Delay, err)
	}
	if info.Delay > maxWait {
		return WaitResult{}, fmt.Errorf("rate-limit reset in %s exceeds auto-resume cap of %s: %w",
			info.Delay.Round(time.Second), maxWait.Round(time.Second), err)
	}
	if info.Delay == 0 {
		if onTick != nil {
			onTick(TickEvent{Remaining: 0, Total: 0, ResetAt: info.ResetAt})
		}
		return WaitResult{Resumed: true, Waited: 0, ResetAt: info.ResetAt, Source: info.Source}, nil
	}

	if ctx.Err() != nil {
		return WaitResult{}, ctx.Err()
	}

	if onTick != nil {
		onTick(TickEvent{Remaining: info.Delay, Total: info.Delay, ResetAt: info.ResetAt})
	}

	deadlineTimer := time.NewTimer(info.Delay)
	defer deadlineTimer.Stop()

	var ticker *time.Ticker
	var tickC <-chan time.Time
	if onTick != nil && tickInterval < info.Delay {
		ticker = time.NewTicker(tickInterval)
		defer ticker.Stop()
		tickC = ticker.C
	}

	for {
		select {
		case <-ctx.Done():
			return WaitResult{}, ctx.Err()
		case <-deadlineTimer.C:
			if onTick != nil {
				onTick(TickEvent{Remaining: 0, Total: info.Delay, ResetAt: info.ResetAt})
			}
			return WaitResult{
				Resumed: true,
				Waited:  info.Delay,
				ResetAt: info.ResetAt,
				Source:  info.Source,
			}, nil
		case <-tickC:
			rem := info.ResetAt.Sub(nowFn())
			if rem < 0 {
				rem = 0
			}
			onTick(TickEvent{Remaining: rem, Total: info.Delay, ResetAt: info.ResetAt})
		}
	}
}
