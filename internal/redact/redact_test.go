package redact

import (
	"regexp"
	"strings"
	"testing"
)

func TestDefaultPatternsRedact(t *testing.T) {
	secrets := []string{
		"GOCSPX-abcdefghijklmnopqrstuvwx",
		"AIzaSyA1234567890abcdefghijklmnopqrstuv",
		"ya29.aBcDeFgHiJkLmNoPqRsTuVwXyZ",
		"sk-abcdefghijklmnopqrstuvwxyz",
		"sk-ant-api03-abcdefghijklmnopqrstuvwx",
		"ghp_abcdefghijklmnopqrstuvwxyz012345",
		"github_pat_11ABCDEFG_0123456789abcdefghijkl",
		"AKIAIOSFODNN7EXAMPLE",
		"Authorization: Bearer abcdefghijklmnopqrstuvwxyz",
		"-----BEGIN PRIVATE KEY-----\nMIIEvQIBADANBgkqhkiG9w0BAQEFAASCBKcw\n-----END PRIVATE KEY-----",
	}
	for _, s := range secrets {
		if !Matches(s) {
			t.Errorf("Matches(%q) = false, want true", s)
		}
		out := Redact(s)
		if strings.Contains(out, "abcdefghijklmnopqrstuvwx") || strings.Contains(out, "AIzaSy") {
			t.Errorf("Redact(%q) left a secret: %q", s, out)
		}
		if !strings.Contains(out, Mask) {
			t.Errorf("Redact(%q) = %q, no mask", s, out)
		}
	}
}

func TestNonSecretUntouched(t *testing.T) {
	in := "model gemini-4-argon, 1234 tokens, path routes/auth.ts"
	if Matches(in) {
		t.Errorf("Matches flagged a non-secret: %q", in)
	}
	if got := Redact(in); got != in {
		t.Errorf("Redact changed a non-secret: %q -> %q", in, got)
	}
}

func TestLiteralRedaction(t *testing.T) {
	r := New()
	r.AddLiteral("hunter2-the-token-value")
	out := r.Redact("logging in with hunter2-the-token-value now")
	if strings.Contains(out, "hunter2") {
		t.Errorf("literal not redacted: %q", out)
	}
	// a too-short literal is ignored so it cannot blank a log
	r2 := New()
	r2.AddLiteral("abc")
	if got := r2.Redact("abc def"); got != "abc def" {
		t.Errorf("short literal was redacted: %q", got)
	}
}

func TestAddPattern(t *testing.T) {
	r := New()
	r.AddPattern(regexp.MustCompile(`TOP-SECRET-\d+`))
	if got := r.Redact("code TOP-SECRET-42 here"); strings.Contains(got, "TOP-SECRET-42") {
		t.Errorf("added pattern not applied: %q", got)
	}
}

func TestNewDoesNotMutateDefaults(t *testing.T) {
	before := len(DefaultPatterns)
	r := New()
	r.AddPattern(regexp.MustCompile(`x`))
	if len(DefaultPatterns) != before {
		t.Error("New().AddPattern mutated the shared DefaultPatterns slice")
	}
}
