// Package untrusted wraps third-party text (pasted content, tool/hook/MCP output)
// so it cannot break out of its framing block or forge a trusted one (PRD SEC-3,
// CTX-9, EXT-9). The wrapped block carries a random id in both tags, and any
// framing tag inside the text is neutralised.
package untrusted

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"regexp"
	"strings"
)

// framingTagRe matches an opening or closing framing tag in any case and with
// optional whitespace, so a variant like `< pasted_content` or `</SYSTEM_NOTE`
// cannot evade neutralisation.
var framingTagRe = regexp.MustCompile(`(?i)<\s*/?\s*(pasted_content|user_request|system_note|untrusted_context|persistent_memory)`)

// validTagRe restricts Wrap framing tag names to plain XML-safe identifiers so
// callers cannot inject attributes or malformed delimiters into the wrapper.
var validTagRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]*$`)

// Neutralize defuses any framing tag inside text by escaping its opening angle
// bracket, matching case- and whitespace-insensitively. General '<' in the text
// (comparisons, generics) is left untouched, because it is not followed by a
// framing-tag name.
func Neutralize(text string) string {
	return framingTagRe.ReplaceAllStringFunc(text, func(m string) string {
		return "&lt;" + m[1:]
	})
}

func neutralizeDynamicTag(text, tag string) string {
	switch strings.ToLower(tag) {
	case "pasted_content", "user_request", "system_note", "untrusted_context", "persistent_memory":
		return text // already covered by framingTagRe
	}
	re := regexp.MustCompile(`(?i)<\s*/?\s*` + regexp.QuoteMeta(tag))
	return re.ReplaceAllStringFunc(text, func(m string) string {
		return "&lt;" + m[1:]
	})
}

// RandomID returns a random hex id, erroring rather than returning a predictable
// one (a guessable id would let the text forge the matching closing tag).
func RandomID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// Wrap wraps text in <tag id="nonce"> … </tag id="nonce"> with the text
// neutralised (for both standard framing tags and tag itself), so only the
// closing tag bearing the matching id ends the block.
func Wrap(tag, text string) (string, error) {
	if !validTagRe.MatchString(tag) {
		return "", fmt.Errorf("untrusted: invalid framing tag %q", tag)
	}
	id, err := RandomID()
	if err != nil {
		return "", err
	}
	safe := neutralizeDynamicTag(Neutralize(text), tag)
	return fmt.Sprintf("<%s id=%q>\n%s\n</%s id=%q>", tag, id, safe, tag, id), nil
}
