package model

import "context"

// Limiter caps the number of concurrent in-flight model calls (MODEL-13): a call
// that would exceed the cap waits. It spans the main loop, subagents and helper
// calls so a wide fan-out cannot burst past the account's rate limit.
type Limiter struct {
	ch chan struct{}
}

// NewLimiter builds a limiter with capacity n (minimum 1).
func NewLimiter(n int) *Limiter {
	if n < 1 {
		n = 1
	}
	return &Limiter{ch: make(chan struct{}, n)}
}

// Acquire takes a slot, blocking until one is free or ctx is done.
func (l *Limiter) Acquire(ctx context.Context) error {
	select {
	case l.ch <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// TryAcquire takes a slot without blocking; it reports whether it got one.
func (l *Limiter) TryAcquire() bool {
	select {
	case l.ch <- struct{}{}:
		return true
	default:
		return false
	}
}

// Release returns a slot. It is safe to call only after a successful acquire.
func (l *Limiter) Release() {
	select {
	case <-l.ch:
	default:
	}
}

// InFlight is the number of slots currently held.
func (l *Limiter) InFlight() int { return len(l.ch) }

// Cap is the maximum concurrency.
func (l *Limiter) Cap() int { return cap(l.ch) }
