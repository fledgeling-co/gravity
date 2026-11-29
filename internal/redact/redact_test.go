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

func TestDefaultPatternsBase64BearerGoogleAndTruncatedPEM(t *testing.T) {
	// RFC 6750 / Base64 Bearer tokens with +, /, =, ~ must be scrubbed whole (not truncated).
	bearer := "Authorization: Bearer abc+def/ghi=jkl~mno+pqr/stu=="
	if !Matches(bearer) {
		t.Fatalf("Matches(%q) = false, want true", bearer)
	}
	if out := Redact(bearer); strings.Contains(out, "pqr") || strings.Contains(out, "stu==") || !strings.Contains(out, Mask) {
		t.Fatalf("Base64 Bearer token leaked tail: %q", out)
	}
	// Early +, /, = inside first 20 chars must still match.
	shortPrefixBearer := "Bearer a+b/c=d+e/f=g+h/i=j+k/l=m"
	if !Matches(shortPrefixBearer) || strings.Contains(Redact(shortPrefixBearer), "k/l=m") {
		t.Fatalf("Base64 Bearer with early +/= not redacted: %q", Redact(shortPrefixBearer))
	}

	// Multi-dot Google OAuth access token (ya29.c...) must redact the full token.
	ya := "token=ya29.c.b0AXv0zTPabcdef0123456789.tailPart999"
	if !Matches(ya) {
		t.Fatalf("Matches(%q) = false, want true", ya)
	}
	if out := Redact(ya); strings.Contains(out, "tailPart999") || strings.Contains(out, "b0AXv0zTP") {
		t.Fatalf("multi-dot ya29 token leaked: %q", out)
	}

	// Google OAuth refresh token (1//...) must be redacted.
	refresh := `{"refresh_token":"1//0gAbCdEfGhIjKlMnOpQrStUvWxYz0123456789"}`
	if !Matches(refresh) {
		t.Fatalf("Matches(%q) = false, want true", refresh)
	}
	if out := Redact(refresh); strings.Contains(out, "0gAbCdEf") || !strings.Contains(out, Mask) {
		t.Fatalf("Google 1// refresh token leaked: %q", out)
	}

	// Truncated PEM private key (no END footer) must be redacted.
	truncPEM := "key:\n-----BEGIN RSA PRIVATE KEY-----\nMIIEpAIBAAKCAQEAsecretBodyChunk1\nmoreSecretBodyChunk2"
	if !Matches(truncPEM) {
		t.Fatalf("Matches(truncated PEM) = false, want true")
	}
	if out := Redact(truncPEM); strings.Contains(out, "secretBodyChunk1") || strings.Contains(out, "moreSecretBodyChunk2") || !strings.Contains(out, Mask) {
		t.Fatalf("truncated PEM leaked: %q", out)
	}

	// Complete PEM private key followed by normal text must NOT swallow the trailing normal text.
	completePEM := "before\n-----BEGIN PRIVATE KEY-----\nMIIEvQIBADANBgkqhkiG9w0BAQEF\n-----END PRIVATE KEY-----\nafter normal log line"
	out := Redact(completePEM)
	if strings.Contains(out, "MIIEvQIBADAN") {
		t.Fatalf("complete PEM body leaked: %q", out)
	}
	if !strings.Contains(out, "before") || !strings.Contains(out, "after normal log line") {
		t.Fatalf("complete PEM replacement swallowed surrounding text: %q", out)
	}
}
