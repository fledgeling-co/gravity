// Package untrusted wraps third-party text (pasted content, tool/hook/MCP output)
// so it cannot break out of its framing block or forge a trusted one (PRD SEC-3,
// CTX-9, EXT-9). The wrapped block carries a random id in both tags, and any
// framing tag inside the text is neutralised.
package untrusted

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"
)

// controlTags are the framing tags untrusted text must not forge or close.
var controlTags = []string{"pasted_content", "user_request", "system_note", "untrusted_context"}

// Neutralize defuses any framing tag inside text by escaping its opening angle
// bracket. General '<' in the text is left untouched.
func Neutralize(text string) string {
	reps := make([]string, 0, len(controlTags)*4)
	for _, tag := range controlTags {
		reps = append(reps, "<"+tag, "&lt;"+tag, "</"+tag, "&lt;/"+tag)
	}
	return strings.NewReplacer(reps...).Replace(text)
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
// neutralised, so only the closing tag bearing the matching id ends the block.
func Wrap(tag, text string) (string, error) {
	id, err := RandomID()
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("<%s id=%q>\n%s\n</%s id=%q>", tag, id, Neutralize(text), tag, id), nil
}
