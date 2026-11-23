// Package redact removes secrets from anything Gravity writes for humans or logs
// (SEC-2, LOG-2): values matching known key/token shapes, plus literal values the
// policy names (a token, or the contents of a named environment variable). It is
// the single definition of "looks like a secret", shared by config's write-time
// refusal (CFG-5) and the log/trace scrubber.
package redact

import (
	"regexp"
	"strings"
)

// Mask replaces a redacted span.
const Mask = "[redacted]"

// DefaultPatterns are the secret shapes Gravity always redacts.
var DefaultPatterns = []*regexp.Regexp{
	regexp.MustCompile(`GOCSPX-[A-Za-z0-9_-]{20,}`),         // Google OAuth client secret
	regexp.MustCompile(`AIza[0-9A-Za-z_\-]{35}`),            // Google API key
	regexp.MustCompile(`ya29\.[0-9A-Za-z_\-]{20,}`),         // Google OAuth access token
	regexp.MustCompile(`\bsk-[A-Za-z0-9]{20,}`),             // OpenAI-style key
	regexp.MustCompile(`(?i)bearer\s+[A-Za-z0-9._\-]{20,}`), // a bearer token
}

// Matches reports whether s contains a default secret shape (CFG-5).
func Matches(s string) bool {
	for _, re := range DefaultPatterns {
		if re.MatchString(s) {
			return true
		}
	}
	return false
}

// Redactor scrubs strings. Patterns start from DefaultPatterns; literals are
// exact values (tokens, named env contents) the policy adds (SEC-2).
type Redactor struct {
	patterns []*regexp.Regexp
	literals []string
}

// New returns a redactor seeded with the default patterns.
func New() *Redactor {
	p := make([]*regexp.Regexp, len(DefaultPatterns))
	copy(p, DefaultPatterns)
	return &Redactor{patterns: p}
}

// AddPattern adds a redaction pattern.
func (r *Redactor) AddPattern(re *regexp.Regexp) { r.patterns = append(r.patterns, re) }

// AddLiteral adds an exact value to redact (SEC-2: a token, or a named env var's
// contents). Empty and very short values are ignored so they cannot blank a log.
func (r *Redactor) AddLiteral(s string) {
	if len(s) >= 6 {
		r.literals = append(r.literals, s)
	}
}

// Redact returns s with every known secret replaced by Mask. Literals are
// replaced first so a token embedded in a larger match still goes.
func (r *Redactor) Redact(s string) string {
	for _, lit := range r.literals {
		s = strings.ReplaceAll(s, lit, Mask)
	}
	for _, re := range r.patterns {
		s = re.ReplaceAllString(s, Mask)
	}
	return s
}

// Redact scrubs s with the default patterns only.
func Redact(s string) string { return New().Redact(s) }
