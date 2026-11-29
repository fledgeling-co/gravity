package agyauth

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestUserAgent(t *testing.T) {
	id := NewIdentity("1.5.14", "12345678", Business)
	ua := id.UserAgent()
	want := "antigravity/cli/1.5.14 (aidev_client; os_type=" + runtime.GOOS +
		"; arch=" + runtime.GOARCH + "; cl=12345678; auth_method=business)"
	if ua != want {
		t.Errorf("UserAgent = %q\nwant %q", ua, want)
	}
	if !id.Complete() {
		t.Error("identity should be complete")
	}
}

func TestAuthMethod(t *testing.T) {
	for _, m := range []AuthMethod{Business, Consumer, Paygo, StandardTier, FreeTier} {
		if !m.Valid() {
			t.Errorf("%s should be valid", m)
		}
	}
	if AuthMethod("enterprise").Valid() {
		t.Error("unknown auth_method reported valid")
	}
	// an invalid method falls back to the default
	if got := NewIdentity("1", "2", AuthMethod("bogus")).AuthMethod; got != DefaultAuthMethod {
		t.Errorf("invalid method = %s, want default %s", got, DefaultAuthMethod)
	}
	// b2-011: live "consumer" auth_method must survive NewIdentity and UserAgent.
	cid := NewIdentity("1.5.15", "1027820220", Consumer)
	if cid.AuthMethod != Consumer {
		t.Errorf("consumer method overwritten to %q", cid.AuthMethod)
	}
	if !strings.HasSuffix(cid.UserAgent(), "auth_method=consumer)") {
		t.Errorf("UserAgent lost consumer auth_method: %q", cid.UserAgent())
	}
}

func TestScanChangelist(t *testing.T) {
	data := []byte("...noise... changelist 98765432 with baseline cl/... more")
	cl, ok := ScanChangelist(data)
	if !ok || cl != "98765432" {
		t.Errorf("ScanChangelist = %q,%v, want 98765432,true", cl, ok)
	}
	if _, ok := ScanChangelist([]byte("no stamp here")); ok {
		t.Error("ScanChangelist found a changelist in nothing")
	}
}

func TestScanCreds(t *testing.T) {
	id := "123456789012-abcdefghijklmnopqrstuvwxyz0123.apps.googleusercontent.com"
	s1 := "GOCSPX-abcdefghijklmnopqrstuv"
	s2 := "GOCSPX-zyxwvutsrqponmlkjihgfe"
	data := []byte("x " + id + " y " + s1 + " z " + s2 + " " + id + " end") // dup id
	creds := ScanCreds(data)
	if len(creds) != 2 { // 1 unique id × 2 secrets
		t.Fatalf("got %d creds, want 2: %+v", len(creds), creds)
	}
	for _, c := range creds {
		if c.ClientID != id {
			t.Errorf("client id = %q", c.ClientID)
		}
		if c.ClientSecret != s1 && c.ClientSecret != s2 {
			t.Errorf("unexpected secret %q", c.ClientSecret)
		}
	}
}

func TestScanBinary(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "agy")
	body := "ELFjunk changelist 11112222 with baseline " +
		"123456789012-abcdefghijklmnopqrstuvwxyz0123.apps.googleusercontent.com " +
		"GOCSPX-abcdefghijklmnopqrstuv tail"
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	info, err := ScanBinary(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Changelist != "11112222" {
		t.Errorf("changelist = %q, want 11112222", info.Changelist)
	}
	if len(info.Creds) != 1 {
		t.Fatalf("creds = %+v, want 1", info.Creds)
	}
	// second scan returns the same (cache path) and isolates slice mutations (b2-014).
	info.Creds[0].ClientID = "mutated"
	info2, err := ScanBinary(path)
	if err != nil {
		t.Fatal(err)
	}
	if info2.Changelist != info.Changelist || len(info2.Creds) != len(info.Creds) {
		t.Error("cached scan disagreed with the first")
	}
	if info2.Creds[0].ClientID == "mutated" {
		t.Fatal("mutating returned Creds corrupted scanCache")
	}
	info2.Creds[0].ClientID = "mutated-again"
	info3, err := ScanBinary(path)
	if err != nil {
		t.Fatal(err)
	}
	if info3.Creds[0].ClientID == "mutated-again" {
		t.Fatal("mutating cache-hit Creds corrupted scanCache")
	}

	// b2-014: non-regular file (directory) must be rejected.
	if _, err := ScanBinary(dir); err == nil {
		t.Error("ScanBinary should reject non-regular file")
	}

	// b2-014: oversized file must be rejected without reading it all.
	oldMax := maxScanBinaryBytes
	maxScanBinaryBytes = 32
	defer func() { maxScanBinaryBytes = oldMax }()
	bigPath := filepath.Join(dir, "huge-agy")
	if err := os.WriteFile(bigPath, []byte(strings.Repeat("x", 64)), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := ScanBinary(bigPath); err == nil {
		t.Error("ScanBinary should reject file exceeding maxScanBinaryBytes")
	}
}

func TestParseVersion(t *testing.T) {
	cases := map[string]string{
		"agy version 1.5.14\nbuild info": "1.5.14",
		"1.2.3":                          "1.2.3",
		"v2.0.0-rc1":                     "2.0.0",
		"dev":                            "dev",
	}
	for in, want := range cases {
		if got := ParseVersion(in); got != want {
			t.Errorf("ParseVersion(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestReadVersionMissingBinary(t *testing.T) {
	_, err := ReadVersion(context.Background(), filepath.Join(t.TempDir(), "nope"))
	if err == nil {
		t.Error("ReadVersion of a missing binary should error")
	}
}

func TestPKCE(t *testing.T) {
	p, err := NewPKCE()
	if err != nil {
		t.Fatal(err)
	}
	if p.Verifier == "" || p.Challenge == "" {
		t.Fatal("empty PKCE")
	}
	sum := sha256.Sum256([]byte(p.Verifier))
	want := base64.RawURLEncoding.EncodeToString(sum[:])
	if p.Challenge != want {
		t.Errorf("challenge is not S256(verifier): %q vs %q", p.Challenge, want)
	}
	p2, _ := NewPKCE()
	if p2.Verifier == p.Verifier {
		t.Error("two PKCE verifiers were identical")
	}
}

func TestAuthorizeURL(t *testing.T) {
	u := AuthorizeURL("client-123", "http://127.0.0.1:1234/auth/callback", "state-abc", "chal-xyz", nil)
	parsed, err := url.Parse(u)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Scheme != "https" || parsed.Host != "accounts.google.com" {
		t.Errorf("unexpected endpoint: %s", u)
	}
	q := parsed.Query()
	checks := map[string]string{
		"client_id":             "client-123",
		"response_type":         "code",
		"code_challenge":        "chal-xyz",
		"code_challenge_method": "S256",
		"state":                 "state-abc",
		"access_type":           "offline",
	}
	for k, want := range checks {
		if q.Get(k) != want {
			t.Errorf("query %s = %q, want %q", k, q.Get(k), want)
		}
	}
	if !strings.Contains(q.Get("scope"), "cloud-platform") {
		t.Errorf("scope missing cloud-platform: %q", q.Get("scope"))
	}
}

func TestTokenForms(t *testing.T) {
	c := Cred{ClientID: "cid", ClientSecret: "csec"}
	ex := TokenExchangeForm(c, "the-code", "http://cb", "the-verifier")
	if ex.Get("grant_type") != "authorization_code" || ex.Get("code_verifier") != "the-verifier" {
		t.Errorf("bad exchange form: %v", ex)
	}
	rf := RefreshForm(c, "refresh-tok")
	if rf.Get("grant_type") != "refresh_token" || rf.Get("refresh_token") != "refresh-tok" {
		t.Errorf("bad refresh form: %v", rf)
	}
}
