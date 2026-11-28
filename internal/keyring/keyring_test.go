package keyring

import (
	"context"
	"errors"
	"os/exec"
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
// passed in argv (Set writes it to stdin). Control characters (\r, \n, \x00)
// are rejected so a value cannot inject a second command into `security -i`.
func TestSecQuote(t *testing.T) {
	if secQuote(`a"b\c`) != `"a\"b\\c"` {
		t.Errorf("secQuote wrong: %s", secQuote(`a"b\c`))
	}
	for _, bad := range []string{"tok\nadd-generic-password", "tok\rline", "tok\x00nul"} {
		if err := validateSecFields(Service, "me@x", bad); err == nil {
			t.Errorf("validateSecFields should reject %q", bad)
		}
		if err := (macKeyring{}).Set(context.Background(), Service, "me@x", bad); err == nil {
			t.Errorf("macKeyring.Set should reject control char in %q", bad)
		}
	}
}

func TestClassifyLinuxGetError(t *testing.T) {
	// Missing binary must NOT be disguised as ErrNotFound.
	if err := classifyLinuxGetError("", "", exec.ErrNotFound); errors.Is(err, ErrNotFound) {
		t.Errorf("missing secret-tool binary mapped to ErrNotFound: %v", err)
	}
	// Exit 1 with empty stdout AND empty stderr is genuinely not found.
	exit1 := exec.Command("sh", "-c", "exit 1").Run()
	if err := classifyLinuxGetError("", "", exit1); !errors.Is(err, ErrNotFound) {
		t.Errorf("clean exit-1 empty lookup should map to ErrNotFound, got %v", err)
	}
	// Exit 1 with non-empty stderr (e.g. D-Bus/locked keyring error) must propagate.
	if err := classifyLinuxGetError("", "Cannot autolaunch D-Bus", exit1); errors.Is(err, ErrNotFound) {
		t.Errorf("D-Bus error should not map to ErrNotFound: %v", err)
	}
}
