package model

import (
	"context"
	"math"
	"testing"
	"time"
)

func TestCost(t *testing.T) {
	argon := Price{InputPerM: 2, CachedInputPerM: 0.10, OutputPerM: 10}
	u := Usage{InputTokens: 100_000, CachedInputTokens: 70_000, OutputTokens: 20_000}
	// (30000*2 + 70000*0.10 + 20000*10)/1e6 = 0.267
	if c := u.Cost(argon); math.Abs(c-0.267) > 1e-9 {
		t.Errorf("Cost = %v, want 0.267", c)
	}
	if f := u.CachedFraction(); math.Abs(f-0.7) > 1e-9 {
		t.Errorf("CachedFraction = %v, want 0.7", f)
	}
	if (Usage{}).CachedFraction() != 0 {
		t.Error("CachedFraction of zero usage should be 0")
	}
	sum := u.Add(Usage{OutputTokens: 5_000})
	if sum.OutputTokens != 25_000 {
		t.Errorf("Add output = %d, want 25000", sum.OutputTokens)
	}
}

func TestRegistry(t *testing.T) {
	r := NewRegistry()
	if _, ok := r.Get("gemini-4-argon"); !ok {
		t.Error("argon not registered")
	}
	if len(r.List()) != 4 {
		t.Errorf("builtins = %d, want 4", len(r.List()))
	}
	if list := r.List(); list[0].ID != "gemini-4-argon" {
		t.Errorf("List not sorted; first = %s", list[0].ID)
	}
	if d, _ := r.Default(); d.ID != DefaultModelID {
		t.Errorf("default = %s, want %s", d.ID, DefaultModelID)
	}
	if err := r.SetDefault("gemini-4-neon"); err != nil {
		t.Fatal(err)
	}
	if d, _ := r.Default(); d.ID != "gemini-4-neon" {
		t.Errorf("default after set = %s", d.ID)
	}
	if err := r.SetDefault("nope"); err == nil {
		t.Error("SetDefault accepted an unknown id")
	}
	r.Register(Model{ID: "custom-1", Price: Price{1, 0, 1}})
	if _, ok := r.Get("custom-1"); !ok {
		t.Error("custom model not registered")
	}
}

func TestRetryable(t *testing.T) {
	for _, s := range []int{429, 500, 503, 504} {
		if !Retryable(s) {
			t.Errorf("%d should be retryable", s)
		}
	}
	for _, s := range []int{200, 400, 401, 403, 404} {
		if Retryable(s) {
			t.Errorf("%d should not be retryable", s)
		}
	}
}

func TestBackoff(t *testing.T) {
	base, max := time.Second, 30*time.Second
	one := func() float64 { return 1 }
	zero := func() float64 { return 0 }

	if d := Backoff(0, base, max, zero); d != 0 {
		t.Errorf("zero jitter should give 0, got %v", d)
	}
	// attempt 3 → base*2^3 = 8s; full jitter 1.0 → ~8s
	if d := Backoff(3, base, max, one); d > 8*time.Second || d < 7*time.Second {
		t.Errorf("attempt 3 backoff = %v, want ~8s", d)
	}
	// large attempt caps at max
	if d := Backoff(20, base, max, one); d > max {
		t.Errorf("backoff %v exceeded cap %v", d, max)
	}
}

func TestLimiter(t *testing.T) {
	l := NewLimiter(2)
	ctx := context.Background()
	if err := l.Acquire(ctx); err != nil {
		t.Fatal(err)
	}
	if err := l.Acquire(ctx); err != nil {
		t.Fatal(err)
	}
	if l.InFlight() != 2 || l.Cap() != 2 {
		t.Errorf("inflight=%d cap=%d, want 2/2", l.InFlight(), l.Cap())
	}
	if l.TryAcquire() {
		t.Error("third TryAcquire should fail at cap")
	}
	// a cancelled context returns promptly when full
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if err := l.Acquire(cctx); err == nil {
		t.Error("Acquire on a full limiter with cancelled ctx should error")
	}
	l.Release()
	if !l.TryAcquire() {
		t.Error("after Release, a slot should be free")
	}
}
