// Package ctx holds Gravity's context-assembly rules (PRD §13): batched masking
// of old tool observations into one-line placeholders (CTX-3), and the tagging
// of user-pasted text so the model treats it as possibly-hostile data (CTX-9).
// The session log keeps the full record; this governs only the model's view.
package ctx

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"
)

// Kind is what an entry in the working view is. Only observations are masked;
// reasoning and actions are never masked (CTX-3, MODEL-3).
type Kind string

const (
	KindReasoning   Kind = "reasoning"
	KindAction      Kind = "action"
	KindObservation Kind = "observation"
)

// Observation is one entry in the working view.
type Observation struct {
	Kind     Kind
	Tool     string
	Args     string
	Size     int
	Artifact string
	Masked   bool
}

// Placeholder is the one-line form a masked observation becomes (CTX-3).
func (o Observation) Placeholder() string {
	return fmt.Sprintf("[%s(%s) → %d bytes, artifact %s]", o.Tool, o.Args, o.Size, o.Artifact)
}

// recentKept is how many of the most recent observations are always kept verbatim.
const recentKept = 10

// batchSize is how many old observations are masked in one step.
const batchSize = 10

// maskTrigger is how many unmasked observations beyond the recent ones trigger a
// masking batch: "when 20 have accumulated beyond the most recent 10" (CTX-3).
const maskTrigger = 20

// MaskBatch masks the oldest batch of observations when enough have accumulated
// (CTX-3): when there are more than recentKept+maskTrigger unmasked observations,
// the oldest batchSize are masked in one step, keeping the most recent recentKept
// untouched. Reasoning and actions are never masked. It mutates obs and returns
// how many it masked.
func MaskBatch(obs []Observation) int {
	var idx []int
	for i, o := range obs {
		if o.Kind == KindObservation && !o.Masked {
			idx = append(idx, i)
		}
	}
	if len(idx) < recentKept+maskTrigger {
		return 0
	}
	n := 0
	for k := 0; k < batchSize && k < len(idx)-recentKept; k++ {
		obs[idx[k]].Masked = true
		n++
	}
	return n
}

// RandomID returns a random hex id for a pasted-content block (CTX-9). It errors
// rather than returning a predictable id, because a guessable id would let pasted
// text forge the matching closing tag.
func RandomID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// controlTags are the framing tags pasted text must not be able to forge or close.
var controlTags = []string{"pasted_content", "user_request", "system_note", "untrusted_context"}

// neutralize defuses any framing tag inside pasted text by escaping its opening
// angle bracket, so the text cannot close its own block early or forge a trusted
// one. General '<' in pasted code is left untouched.
func neutralize(text string) string {
	reps := make([]string, 0, len(controlTags)*4)
	for _, tag := range controlTags {
		reps = append(reps, "<"+tag, "&lt;"+tag, "</"+tag, "&lt;/"+tag)
	}
	return strings.NewReplacer(reps...).Replace(text)
}

// WrapPasted wraps user-pasted text in a tagged block whose random id appears in
// both the opening and closing tags (CTX-9). The model is told (via the system
// prompt) that only the closing tag with the matching id ends the block, and the
// text's own framing tags are neutralised, so pasted content cannot break out.
func WrapPasted(text string) (string, error) {
	id, err := RandomID()
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("<pasted_content id=%q>\n%s\n</pasted_content id=%q>", id, neutralize(text), id), nil
}
