package redact

import (
	"regexp"
	"strings"
	"testing"
	"time"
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

func TestPrefilterEquivalenceWithRawDefaultPatterns(t *testing.T) {
	if len(defaultPatternSpecs) != len(DefaultPatterns) {
		t.Fatalf("defaultPatternSpecs len=%d != DefaultPatterns len=%d", len(defaultPatternSpecs), len(DefaultPatterns))
	}
	for i, re := range DefaultPatterns {
		if defaultPatternSpecs[i].re != re {
			t.Fatalf("defaultPatternSpecs[%d].re pointer mismatch", i)
		}
	}

	rawMatches := func(s string) bool {
		for _, re := range DefaultPatterns {
			if re.MatchString(s) {
				return true
			}
		}
		return false
	}
	rawRedact := func(s string) string {
		for _, re := range DefaultPatterns {
			s = re.ReplaceAllString(s, Mask)
		}
		return s
	}

	corpus := []string{
		"",
		"normal log line without any credentials",
		"GOCSPX-abcdefghijklmnopqrstuvwx",
		"AIzaSyA1234567890abcdefghijklmnopqrstuv",
		"ya29.c.b0AXv0zTPabcdef0123456789.tailPart999",
		`{"refresh_token":"1//0gAbCdEfGhIjKlMnOpQrStUvWxYz0123456789"}`,
		"foo1//0gAbCdEfGhIjKlMnOpQrStUvWxYz0123456789",
		"sk-ant-api03-abcdefghijklmnopqrstuvwx",
		"sk-abcdefghijklmnopqrstuvwxyz",
		"xsk-abcdefghijklmnopqrstuvwxyz",
		"ghp_abcdefghijklmnopqrstuvwxyz012345",
		"gho_abcdefghijklmnopqrstuvwxyz012345",
		"ghu_abcdefghijklmnopqrstuvwxyz012345",
		"ghs_abcdefghijklmnopqrstuvwxyz012345",
		"ghr_abcdefghijklmnopqrstuvwxyz012345",
		"ghx_abcdefghijklmnopqrstuvwxyz012345",
		"github_pat_11ABCDEFG_0123456789abcdefghijkl",
		"AKIAIOSFODNN7EXAMPLE",
		"Authorization: Bearer abc+def/ghi=jkl~mno+pqr/stu==",
		"Authorization: bearer abcdefghijklmnopqrstuvwxyz",
		"Authorization: BEARER abcdefghijklmnopqrstuvwxyz",
		"Authorization: bEaReR\tabcdefghijklmnopqrstuvwxyz",
		"bbbbBearer abcdefghijklmnopqrstuvwxyz",
		"BBBBBBEARER abcdefghijklmnopqrstuvwxyz",
		"bear Beare bearER",
		"bearer short",
		"-----BEGIN PRIVATE KEY-----\nMIIEvQIBADANBgkqhkiG9w0BAQEF\n-----END PRIVATE KEY-----\nafter",
		"-----BEGIN RSA PRIVATE KEY-----\nMIIEpAIBAAKCAQEAsecretBodyChunk1",
		"multi: gho_abcdefghijklmnopqrstuvwxyz012345 and bEaReR abcdefghijklmnopqrstuvwxyz and 1//0gAbCdEfGhIjKlMnOpQrStUvWxYz0123456789",
	}

	r := New()
	for _, s := range corpus {
		wantMatch := rawMatches(s)
		if got := Matches(s); got != wantMatch {
			t.Errorf("Matches(%q) = %v, want %v", s, got, wantMatch)
		}
		wantRedact := rawRedact(s)
		if got := Redact(s); got != wantRedact {
			t.Errorf("Redact(%q) = %q, want %q", s, got, wantRedact)
		}
		if got := r.Redact(s); got != wantRedact {
			t.Errorf("Redactor.Redact(%q) = %q, want %q", s, got, wantRedact)
		}
	}
}

func TestRedact512KiBCleanFast(t *testing.T) {
	// Include scattered 'b'/'B'/'g'/'s'/'1' characters to exercise prefilter scans
	// on realistic non-secret log payloads as well as repetitive bytes.
	clean := strings.Repeat("build log line: compiling pkg/service/handler.go ok\n", 10500) // >512 KiB
	r := New()

	start := time.Now()
	if Matches(clean) {
		t.Fatal("Matches flagged clean 512 KiB log")
	}
	out := r.Redact(clean)
	elapsed := time.Since(start)
	if out != clean {
		t.Fatal("Redact mutated clean 512 KiB log")
	}
	// Pre-optimization took ~615ms locally under -race (>5s on slow CI runners).
	// With ASCII-substring prefilters this runs in a few milliseconds.
	if elapsed > 250*time.Millisecond {
		t.Fatalf("Matches+Redact on %d bytes took %s (expected <= 250ms)", len(clean), elapsed)
	}
}
