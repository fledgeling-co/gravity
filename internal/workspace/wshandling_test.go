package workspace

import (
	"strings"
	"testing"
)

// WS-1: ignore matching.
func TestIgnorer(t *testing.T) {
	ig := NewIgnorer("# a comment", "node_modules/", "*.log", "/dist", "!keep.log", "build/")
	cases := []struct {
		path  string
		isDir bool
		want  bool
	}{
		{"node_modules", true, true},
		{"src/node_modules", true, true}, // unanchored dir matches any component
		{"app.log", false, true},
		{"logs/app.log", false, true},
		{"keep.log", false, false}, // negated
		{"dist", true, true},       // anchored to root
		{"src/dist", true, false},  // anchored, not at root
		{"src/main.go", false, false},
		{"build", true, true},
		{"node_modules", false, false}, // dirOnly pattern, not a dir
	}
	for _, c := range cases {
		if got := ig.Match(c.path, c.isDir); got != c.want {
			t.Errorf("Match(%q, dir=%v) = %v, want %v", c.path, c.isDir, got, c.want)
		}
	}
}

// WS-4: encoding, line endings, trailing newline.
func TestEncodingAndLineEndings(t *testing.T) {
	if DetectEncoding([]byte("plain ascii")) != EncUTF8 {
		t.Error("ascii should be utf-8")
	}
	if DetectEncoding([]byte{0xEF, 0xBB, 0xBF, 'x'}) != EncUTF8 {
		t.Error("utf-8 BOM")
	}
	if DetectEncoding([]byte{0xFF, 0xFE, 'x', 0}) != EncUTF16LE {
		t.Error("utf-16le BOM")
	}
	if DetectEncoding([]byte{0xFF, 0xFF, 0xFE}) != EncLatin1 {
		t.Error("non-utf8 should fall back to latin-1")
	}
	if DetectLineEnding([]byte("a\r\nb")) != CRLF {
		t.Error("crlf not detected")
	}
	if DetectLineEnding([]byte("a\nb")) != LF {
		t.Error("lf not detected")
	}
	if !HasTrailingNewline([]byte("x\n")) || HasTrailingNewline([]byte("x")) {
		t.Error("trailing newline detection wrong")
	}
	// ApplyLineEnding round-trips
	if ApplyLineEnding("a\nb", CRLF) != "a\r\nb" {
		t.Error("apply crlf")
	}
	if ApplyLineEnding("a\r\nb", LF) != "a\nb" {
		t.Error("apply lf")
	}
}

// WS-6: secret-file classification and fail-closed value redaction.
func TestSecretFile(t *testing.T) {
	for _, n := range []string{".env", ".env.local", "config/.env", "aws_credentials", "id_rsa", "tls.pem"} {
		if !IsSecretFile(n) {
			t.Errorf("%s should be a secret file", n)
		}
	}
	for _, n := range []string{"main.go", "README.md", "config.yaml"} {
		if IsSecretFile(n) {
			t.Errorf("%s should not be a secret file", n)
		}
	}
	in := strings.Join([]string{
		"# env",
		"STRIPE_KEY=sk_live_abcd1234efgh5678",
		"DEBUG=true",
		"PORT=3000",
		"API_URL=http://localhost:3000",
		"DATABASE_URL=postgres://user:pass@db/app",
	}, "\n")
	out := RedactSecretFileContent(in)
	if strings.Contains(out, "sk_live_abcd1234efgh5678") {
		t.Error("stripe key not redacted")
	}
	if strings.Contains(out, "user:pass@db") {
		t.Error("database url not redacted")
	}
	if !strings.Contains(out, "STRIPE_KEY=<redacted:secret>") {
		t.Errorf("key/structure not kept: %q", out)
	}
	// benign primitives kept
	for _, keep := range []string{"DEBUG=true", "PORT=3000", "API_URL=http://localhost:3000"} {
		if !strings.Contains(out, keep) {
			t.Errorf("benign value %q should be kept: %q", keep, out)
		}
	}
}

// WS-6 fail-closed: non-KEY=VALUE lines, raw-key files, and non-port numerics.
func TestSecretRedactionFailsClosed(t *testing.T) {
	// a non-KEY=VALUE, non-comment line is redacted whole
	out := RedactSecretFileContent("# comment\nAKIAIOSFODNN7EXAMPLE\nK=true")
	if strings.Contains(out, "AKIAIOSFODNN7EXAMPLE") {
		t.Errorf("non-KV line leaked: %q", out)
	}
	if !strings.Contains(out, "# comment") || !strings.Contains(out, "K=true") {
		t.Errorf("comment/benign mangled: %q", out)
	}
	// a numeric whose key is not port-ish is redacted (could be a PIN/token)
	out = RedactSecretFileContent("PIN=4821\nHTTP_PORT=8080")
	if strings.Contains(out, "PIN=4821") {
		t.Error("a non-port numeric should be redacted")
	}
	if !strings.Contains(out, "HTTP_PORT=8080") {
		t.Error("a port numeric should be kept")
	}
	// a key with 'port' only as a substring is not a port key
	out = RedactSecretFileContent("SUPPORT_TOKEN=12345\nKEYCOUNT=42")
	if strings.Contains(out, "SUPPORT_TOKEN=12345") {
		t.Error("SUPPORT_TOKEN must not be kept via a 'port' substring")
	}
	if strings.Contains(out, "KEYCOUNT=42") {
		t.Error("a key containing KEY must be redacted even if numeric")
	}
	// a localhost URL with a path or credentials is redacted
	out = RedactSecretFileContent("U=http://user:pw@localhost:3000\nV=http://localhost:3000/admin?t=x")
	if strings.Contains(out, "user:pw") || strings.Contains(out, "/admin") {
		t.Error("localhost URL with credentials or path should be redacted")
	}
	// a raw key file is replaced entirely
	raw := RedactSecretFile("id_rsa", "-----BEGIN PRIVATE KEY-----\nMIIabc...\n-----END-----")
	if strings.Contains(raw, "MIIabc") {
		t.Errorf("raw key material leaked: %q", raw)
	}
	if !strings.Contains(raw, "redacted") {
		t.Error("raw key placeholder missing")
	}
}
