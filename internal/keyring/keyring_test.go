package keyring

import (
	"context"
	"errors"
	"testing"
)

// AUTH-7: the memory keyring round-trips under Gravity's service, and a miss is
// ErrNotFound, not a blank success.
func TestMemoryKeyring(t *testing.T) {
	kr := NewMemory()
	ctx := context.Background()
	if _, err := kr.Get(ctx, Service, "me@x"); !errors.Is(err, ErrNotFound) {
		t.Errorf("miss should be ErrNotFound, got %v", err)
	}
	if err := kr.Set(ctx, Service, "me@x", "tok-123"); err != nil {
		t.Fatal(err)
	}
	got, err := kr.Get(ctx, Service, "me@x")
	if err != nil || got != "tok-123" {
		t.Fatalf("get = %q err=%v", got, err)
	}
	if err := kr.Delete(ctx, Service, "me@x"); err != nil {
		t.Fatal(err)
	}
	if _, err := kr.Get(ctx, Service, "me@x"); !errors.Is(err, ErrNotFound) {
		t.Error("deleted item should be gone")
	}
}

func TestServiceIsGravityOwned(t *testing.T) {
	if Service == "" || Service == "agy" {
		t.Errorf("service name must be Gravity-owned, got %q", Service)
	}
}

// A secret with quotes/backslashes is quoted intact for security(1), and never
// passed in argv (Set writes it to stdin).
func TestSecQuote(t *testing.T) {
	if secQuote(`a"b\c`) != `"a\"b\\c"` {
		t.Errorf("secQuote wrong: %s", secQuote(`a"b\c`))
	}
}
