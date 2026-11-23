package workspace

import (
	"path/filepath"
	"strconv"
	"strings"
)

// Secret-file handling (WS-6): a .env file or a file matching a secret pattern is
// readable in every mode, but its values are redacted — the agent sees keys,
// structure and typed placeholders, never the values. This is fail-closed: every
// value is redacted except plainly benign primitives.

var secretFileHints = []string{"credentials", "secret", "id_rsa", ".pem", ".key", ".keystore", "htpasswd"}

// IsSecretFile reports whether a file is secret-bearing (WS-6).
func IsSecretFile(name string) bool {
	base := strings.ToLower(filepath.Base(name))
	if base == ".env" || strings.HasPrefix(base, ".env.") || strings.HasSuffix(base, ".env") {
		return true
	}
	for _, h := range secretFileHints {
		if strings.Contains(base, h) {
			return true
		}
	}
	return false
}

// RedactSecretFileContent redacts the values in a KEY=VALUE secret file, keeping
// keys and structure (WS-6). A benign primitive (boolean, small integer, port,
// localhost URL) is kept; everything else becomes <redacted:secret>.
func RedactSecretFileContent(content string) string {
	lines := strings.Split(content, "\n")
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		eq := strings.IndexByte(line, '=')
		if eq <= 0 {
			continue
		}
		val := strings.TrimSpace(line[eq+1:])
		if isBenignValue(val) {
			continue
		}
		lines[i] = line[:eq] + "=<redacted:secret>"
	}
	return strings.Join(lines, "\n")
}

func isBenignValue(v string) bool {
	v = strings.TrimSpace(strings.Trim(strings.TrimSpace(v), `"'`))
	switch {
	case v == "" || v == "true" || v == "false":
		return true
	case strings.HasPrefix(v, "localhost") || strings.HasPrefix(v, "http://localhost") ||
		strings.HasPrefix(v, "https://localhost") || strings.HasPrefix(v, "127.0.0.1"):
		return true
	}
	if n, err := strconv.Atoi(v); err == nil && n >= 0 && n <= 65535 {
		return true // a small integer or a port
	}
	return false
}
