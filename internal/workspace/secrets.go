package workspace

import (
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// Secret-file handling (WS-6): a .env file or a file matching a secret pattern is
// readable in every mode, but its values are redacted — the agent sees keys,
// structure and typed placeholders, never the values. Redaction is FAIL-CLOSED:
// anything not recognised as a plainly benign primitive is redacted, a line that
// does not parse as KEY=VALUE is redacted whole, and a raw key file (not
// KEY=VALUE shaped) is replaced entirely.

var envStyleHints = []string{"credential", "secret"}
var rawKeyHints = []string{".pem", ".key", ".keystore", ".p12", ".pfx", "id_rsa", "id_dsa", "id_ecdsa", "id_ed25519", "htpasswd"}

// RawKeyFile reports whether a file is raw key material rather than KEY=VALUE
// config (WS-6): its whole content is sensitive.
func RawKeyFile(name string) bool {
	base := strings.ToLower(filepath.Base(name))
	for _, h := range rawKeyHints {
		if strings.Contains(base, h) {
			return true
		}
	}
	return false
}

// IsSecretFile reports whether a file is secret-bearing (WS-6).
func IsSecretFile(name string) bool {
	base := strings.ToLower(filepath.Base(name))
	if base == ".env" || strings.HasPrefix(base, ".env.") || strings.HasSuffix(base, ".env") {
		return true
	}
	if RawKeyFile(name) {
		return true
	}
	for _, h := range envStyleHints {
		if strings.Contains(base, h) {
			return true
		}
	}
	return false
}

// RedactSecretFile redacts a secret file by name and content (WS-6): a raw key
// file becomes a single placeholder; a KEY=VALUE file is redacted line by line.
func RedactSecretFile(name, content string) string {
	if RawKeyFile(name) {
		return "<redacted:secret key material in " + filepath.Base(name) + ">"
	}
	return RedactSecretFileContent(content)
}

// RedactSecretFileContent redacts the values in a KEY=VALUE secret file, keeping
// keys and structure (WS-6), fail-closed: a non-comment line that does not parse
// as KEY=VALUE is redacted whole, and only a benign primitive value is kept.
func RedactSecretFileContent(content string) string {
	lines := strings.Split(content, "\n")
	for _, e := range parseDotenv(content) {
		if !e.Parsed {
			lines[e.Start] = "<redacted:secret>" // fail closed on anything not KEY=VALUE
			continue
		}
		if isBenignValue(e.Key, e.Value) {
			continue
		}
		lines[e.Start] = e.Prefix + "=<redacted:secret>"
		// the continuation lines of a multi-line value: one placeholder each, so line
		// positions hold and Rehydrate can restore them in place
		for i := e.Start + 1; i <= e.End; i++ {
			lines[i] = "<redacted:secret>"
		}
	}
	return strings.Join(lines, "\n")
}

var portishTokens = map[string]bool{
	"port": true, "count": true, "timeout": true, "max": true, "min": true, "size": true,
	"limit": true, "interval": true, "retries": true, "retry": true, "workers": true,
	"worker": true, "ttl": true, "replicas": true, "replica": true, "concurrency": true,
}

var secretKeyTokens = []string{"pass", "pin", "token", "secret", "key", "account", "credential", "auth", "private"}

var bareLocalRe = regexp.MustCompile(`^(localhost|127\.0\.0\.1)(:\d{1,5})?$`)

func splitKey(k string) []string {
	return strings.FieldsFunc(strings.ToLower(k), func(r rune) bool { return r == '_' || r == '-' || r == '.' })
}

// benignNumericKey reports whether a numeric value under this key may be kept: a
// whole key token must be a port/count/timeout word, and no token may look like a
// secret (PASS/PIN/TOKEN/SECRET/KEY/ACCOUNT…).
func benignNumericKey(key string) bool {
	kl := strings.ToLower(key)
	for _, s := range secretKeyTokens {
		if strings.Contains(kl, s) {
			return false
		}
	}
	for _, tok := range splitKey(kl) {
		if portishTokens[tok] {
			return true
		}
	}
	return false
}

func isBenignValue(key, v string) bool {
	v = strings.TrimSpace(strings.Trim(strings.TrimSpace(v), `"'`))
	switch v {
	case "", "true", "false":
		return true
	}
	// a number is benign only under a port/count/timeout key, bounded in length
	if _, err := strconv.Atoi(v); err == nil && len(v) <= 7 && benignNumericKey(key) {
		return true
	}
	// a strictly-local URL with no credentials, query, fragment or path
	if isLocalhostURL(v) {
		return true
	}
	return false
}

func isLocalhostURL(v string) bool {
	u, err := url.Parse(v)
	if err != nil || u.Host == "" {
		return bareLocalRe.MatchString(v)
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	if u.Path != "" && u.Path != "/" {
		return false
	}
	h := u.Hostname()
	return h == "localhost" || h == "127.0.0.1"
}
