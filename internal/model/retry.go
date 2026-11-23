package model

import "time"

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
