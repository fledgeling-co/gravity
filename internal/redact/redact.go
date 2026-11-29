// Package redact removes secrets from anything Gravity writes for humans or logs
// (SEC-2, LOG-2): values matching known key/token shapes, plus literal values the
// policy names (a token, or the contents of a named environment variable). It is
// the single definition of "looks like a secret", shared by config's write-time
// refusal (CFG-5) and the log/trace scrubber.
package redact

import (
	"regexp"
	"sort"
	"strings"
	"sync"
)

// Mask replaces a redacted span.
const Mask = "[redacted]"

// DefaultPatterns are the secret shapes Gravity always redacts.
var DefaultPatterns = []*regexp.Regexp{
	regexp.MustCompile(`GOCSPX-[A-Za-z0-9_-]{20,}`),                                                        // Google OAuth client secret
	regexp.MustCompile(`AIza[0-9A-Za-z_\-]{35}`),                                                           // Google API key
	regexp.MustCompile(`ya29\.[0-9A-Za-z._\-]{20,}`),                                                       // Google OAuth access token (including multi-dot ya29.c...)
	regexp.MustCompile(`\b1//[0-9A-Za-z_\-]{20,}`),                                                         // Google OAuth refresh token
	regexp.MustCompile(`\bsk-ant-[A-Za-z0-9_-]{20,}\b`),                                                    // Anthropic API key
	regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{20,}`),                                                          // OpenAI-style key
	regexp.MustCompile(`\b(?:ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{20,}\b`),                                     // GitHub classic token
	regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{20,}\b`),                                                 // GitHub fine-grained token
	regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`),                                                             // AWS access key ID
	regexp.MustCompile(`(?i)bearer\s+[A-Za-z0-9._~+/=-]{20,}`),                                             // RFC 6750 / Base64 bearer token
	regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----[\s\S]*?-----END [A-Z0-9 ]*PRIVATE KEY-----`), // complete PEM private key block
	regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----[\s\S]*`),                                     // truncated PEM private key without END footer
}

// patternSpec pairs a compiled regex with an optional mathematically necessary
// fast prefilter. Whenever mayMatch is non-nil and returns false, re is
// guaranteed not to match s (avoiding byte-by-byte RE2 NFA scans for patterns
// that begin with \b or (?i) and therefore have no regexp.LiteralPrefix).
type patternSpec struct {
	re       *regexp.Regexp
	mayMatch func(string) bool
}

var defaultPatternSpecs = []patternSpec{
	{re: DefaultPatterns[0], mayMatch: func(s string) bool { return strings.Contains(s, "GOCSPX-") }},
	{re: DefaultPatterns[1], mayMatch: func(s string) bool { return strings.Contains(s, "AIza") }},
	{re: DefaultPatterns[2], mayMatch: func(s string) bool { return strings.Contains(s, "ya29.") }},
	{re: DefaultPatterns[3], mayMatch: func(s string) bool { return strings.Contains(s, "1//") }},
	{re: DefaultPatterns[4], mayMatch: func(s string) bool { return strings.Contains(s, "sk-ant-") }},
	{re: DefaultPatterns[5], mayMatch: func(s string) bool { return strings.Contains(s, "sk-") }},
	{re: DefaultPatterns[6], mayMatch: containsGitHubClassicPrefix},
	{re: DefaultPatterns[7], mayMatch: func(s string) bool { return strings.Contains(s, "github_pat_") }},
	{re: DefaultPatterns[8], mayMatch: func(s string) bool { return strings.Contains(s, "AKIA") }},
	{re: DefaultPatterns[9], mayMatch: containsBearer},
	{re: DefaultPatterns[10], mayMatch: func(s string) bool { return strings.Contains(s, "-----BEGIN ") }},
	{re: DefaultPatterns[11], mayMatch: func(s string) bool { return strings.Contains(s, "-----BEGIN ") }},
}

func containsGitHubClassicPrefix(s string) bool {
	if !strings.Contains(s, "gh") {
		return false
	}
	return strings.Contains(s, "ghp_") ||
		strings.Contains(s, "gho_") ||
		strings.Contains(s, "ghu_") ||
		strings.Contains(s, "ghs_") ||
		strings.Contains(s, "ghr_")
}

// containsBearer reports whether s contains ASCII "bearer" in any letter case.
// None of b/e/a/r have non-ASCII Unicode case-fold equivalents, so this is a
// mathematically necessary condition for (?i)bearer\s+... while scanning via
// assembly strings.IndexByte.
func containsBearer(s string) bool {
	if len(s) < 6 {
		return false
	}
	for _, first := range [...]byte{'b', 'B'} {
		for off := 0; off <= len(s)-6; {
			idx := strings.IndexByte(s[off:], first)
			if idx < 0 {
				break
			}
			p := off + idx
			if p+6 <= len(s) &&
				(s[p+1]|0x20) == 'e' &&
				(s[p+2]|0x20) == 'a' &&
				(s[p+3]|0x20) == 'r' &&
				(s[p+4]|0x20) == 'e' &&
				(s[p+5]|0x20) == 'r' {
				return true
			}
			off = p + 1
		}
	}
	return false
}

func prefilterForDefault(i int, re *regexp.Regexp) func(string) bool {
	if i >= 0 && i < len(defaultPatternSpecs) && defaultPatternSpecs[i].re == re {
		return defaultPatternSpecs[i].mayMatch
	}
	return nil
}

// Matches reports whether s contains a default secret shape (CFG-5).
func Matches(s string) bool {
	for i, re := range DefaultPatterns {
		if fn := prefilterForDefault(i, re); fn != nil && !fn(s) {
			continue
		}
		if re.MatchString(s) {
			return true
		}
	}
	return false
}

// Redactor scrubs strings. Patterns start from DefaultPatterns; literals are
// exact values (tokens, named env contents) the policy adds (SEC-2). It is safe
// for concurrent use: tool calls run in parallel (LOOP-2) while a rescan adds the
// values of a secret file that just changed.
type Redactor struct {
	mu       sync.RWMutex
	patterns []patternSpec
	literals []string
	seen     map[string]bool
}

// New returns a redactor seeded with the default patterns.
func New() *Redactor {
	p := make([]patternSpec, len(DefaultPatterns))
	for i, re := range DefaultPatterns {
		p[i] = patternSpec{re: re, mayMatch: prefilterForDefault(i, re)}
	}
	return &Redactor{patterns: p}
}

// AddPattern adds a redaction pattern.
func (r *Redactor) AddPattern(re *regexp.Regexp) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.patterns = append(r.patterns, patternSpec{re: re})
}

// AddLiteral adds an exact value to redact (SEC-2: a token, or a named env var's
// contents). Empty and very short values are ignored so they cannot blank a log.
// Literals are kept longest first, so a value that contains a shorter one is
// replaced whole rather than leaving its tail behind.
func (r *Redactor) AddLiteral(s string) {
	if len(s) < 6 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.seen == nil {
		r.seen = map[string]bool{}
	}
	if r.seen[s] {
		return
	}
	r.seen[s] = true
	r.literals = append(r.literals, s)
	sort.SliceStable(r.literals, func(i, j int) bool { return len(r.literals[i]) > len(r.literals[j]) })
}

// Redact returns s with every known secret replaced by Mask. Literals are
// replaced first so a token embedded in a larger match still goes.
func (r *Redactor) Redact(s string) string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, lit := range r.literals {
		s = strings.ReplaceAll(s, lit, Mask)
	}
	for _, ps := range r.patterns {
		if ps.mayMatch != nil && !ps.mayMatch(s) {
			continue
		}
		s = ps.re.ReplaceAllString(s, Mask)
	}
	return s
}

// Redact scrubs s with the default patterns only.
func Redact(s string) string {
	for i, re := range DefaultPatterns {
		if fn := prefilterForDefault(i, re); fn != nil && !fn(s) {
			continue
		}
		s = re.ReplaceAllString(s, Mask)
	}
	return s
}
