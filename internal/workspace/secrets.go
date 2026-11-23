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
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		eq := strings.IndexByte(line, '=')
		if eq <= 0 {
			lines[i] = "<redacted:secret>" // fail closed on anything not KEY=VALUE
			continue
		}
		key := line[:eq]
		val := strings.TrimSpace(line[eq+1:])
		if isBenignValue(key, val) {
			continue
		}
		lines[i] = key + "=<redacted:secret>"
	}
	return strings.Join(lines, "\n")
}

var portishKeyRe = regexp.MustCompile(`(?i)(port|count|timeout|max|min|size|limit|interval|retr|workers?|ttl|replicas?|concurrency)`)

func isBenignValue(key, v string) bool {
	v = strings.TrimSpace(strings.Trim(strings.TrimSpace(v), `"'`))
	switch v {
	case "", "true", "false":
		return true
	}
	// a number is benign only when the key names a port/count/timeout
	if _, err := strconv.Atoi(v); err == nil && portishKeyRe.MatchString(key) {
		return true
	}
	// a localhost URL is benign only when strictly local, with no credentials
	if isLocalhostURL(v) {
		return true
	}
	return false
}

func isLocalhostURL(v string) bool {
	u, err := url.Parse(v)
	if err != nil {
		return false
	}
	if u.Host == "" {
		// a bare host, maybe with a port: localhost / localhost:3000 / 127.0.0.1
		host := v
		if i := strings.IndexByte(host, ':'); i >= 0 {
			host = host[:i]
		}
		return host == "localhost" || host == "127.0.0.1"
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	h := u.Hostname()
	return h == "localhost" || h == "127.0.0.1"
}
