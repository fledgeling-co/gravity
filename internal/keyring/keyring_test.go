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

func TestValidateKeyringTargetAndLeadingDashSecrets(t *testing.T) {
	// Empty, whitespace, leading-dash, and control-char service/account must be rejected on both backends.
	badPairs := [][2]string{
		{"", "me@x"},
		{"   ", "me@x"},
		{Service, ""},
		{Service, "   "},
		{"-s", "me@x"},
		{"--flag", "me@x"},
		{Service, "-a"},
		{Service, "--label=evil"},
		{Service + "\n", "me@x"},
		{Service, "me@x\x00"},
	}
	ctx := context.Background()
	for _, pair := range badPairs {
		s, a := pair[0], pair[1]
		if err := validateKeyringTarget(s, a); err == nil {
			t.Errorf("validateKeyringTarget(%q, %q) = nil, want error", s, a)
		}
		if _, err := (macKeyring{}).Get(ctx, s, a); err == nil {
			t.Errorf("macKeyring.Get(%q, %q) = nil, want error", s, a)
		}
		if err := (macKeyring{}).Set(ctx, s, a, "tok"); err == nil {
			t.Errorf("macKeyring.Set(%q, %q) = nil, want error", s, a)
		}
		if err := (macKeyring{}).Delete(ctx, s, a); err == nil {
			t.Errorf("macKeyring.Delete(%q, %q) = nil, want error", s, a)
		}
		if _, err := (linuxKeyring{}).Get(ctx, s, a); err == nil {
			t.Errorf("linuxKeyring.Get(%q, %q) = nil, want error", s, a)
		}
		if err := (linuxKeyring{}).Set(ctx, s, a, "tok"); err == nil {
			t.Errorf("linuxKeyring.Set(%q, %q) = nil, want error", s, a)
		}
		if err := (linuxKeyring{}).Delete(ctx, s, a); err == nil {
			t.Errorf("linuxKeyring.Delete(%q, %q) = nil, want error", s, a)
		}
	}

	// Secrets starting with '-' must remain valid (never blocked by target flag checks).
	if err := validateKeyringTarget(Service, "me@x"); err != nil {
		t.Errorf("valid target rejected: %v", err)
	}
	if err := validateSecFields(Service, "me@x", "-leading-dash-token"); err != nil {
		t.Errorf("leading-dash secret wrongly rejected: %v", err)
	}
}

func TestMacSetStderrError(t *testing.T) {
	// Benign warnings or empty stderr must not cause false failures.
	for _, benign := range []string{
		"",
		"   \n  ",
		"objc[123]: Class Foo is implemented in both A and B. One of the two will be used.",
	} {
		if err := macSetStderrError(benign); err != nil {
			t.Errorf("macSetStderrError(%q) = %v, want nil", benign, err)
		}
	}
	// Real security(1) / add-generic-password failure lines must fail even on exit 0.
	for _, failure := range []string{
		"security: SecKeychainItemCreateFromContent (/tmp/x): User interaction is not allowed.\nadd-generic-password: returned -25308\n",
		"add-generic-password: returned -25299\n",
		"security: The specified keychain could not be found.\n",
		"Usage: add-generic-password [-a account] [-s service]",
	} {
		if err := macSetStderrError(failure); err == nil {
			t.Errorf("macSetStderrError(%q) = nil, want error", failure)
		}
	}
}
