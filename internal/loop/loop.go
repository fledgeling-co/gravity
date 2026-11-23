// Package loop holds the deterministic decisions of Gravity's agent loop (PRD
// §7): who speaks next (LOOP-3), budget enforcement (LOOP-4), loop detection
// (LOOP-5), and the completion gate (LOOP-6). The streaming model call and tool
// dispatch live in the runtime; this package is the pure logic it consults.
package loop

import "time"

// Speaker is who the loop lets act next (LOOP-3).
type Speaker string

const (
	SpeakerModel     Speaker = "model"     // the model continues
	SpeakerUser      Speaker = "user"      // control returns to the user
	SpeakerAmbiguous Speaker = "ambiguous" // the fast-model next-speaker check decides
)

// MaxAutoContinuations is how many automatic continuations a task gets before the
// run ends as stalled (LOOP-3).
const MaxAutoContinuations = 2

// DeterministicNextSpeaker applies LOOP-3's first stage: if the last message was
// a tool result or empty, the model continues; if the model ended by asking the
// user a question, the user speaks; otherwise the decision is ambiguous and the
// fast-model check decides.
func DeterministicNextSpeaker(lastWasToolResult bool, lastModelText string, endsWithUserQuestion bool) Speaker {
	if lastWasToolResult || lastModelText == "" {
		return SpeakerModel
	}
	if endsWithUserQuestion {
		return SpeakerUser
	}
	return SpeakerAmbiguous
}

// Budget bounds a run (LOOP-4). A zero field is unlimited.
type Budget struct {
	MaxTurns   int
	MaxTokens  int
	MaxDollars float64
	MaxWall    time.Duration
}

// Spent is what a run has used so far.
type Spent struct {
	Turns   int
	Tokens  int
	Dollars float64
	Wall    time.Duration
}

// Exceeded returns the name of the first exceeded budget, or "" (LOOP-4).
func (b Budget) Exceeded(s Spent) string {
	if b.MaxTurns > 0 && s.Turns >= b.MaxTurns {
		return "turns"
	}
	if b.MaxTokens > 0 && s.Tokens >= b.MaxTokens {
		return "tokens"
	}
	if b.MaxDollars > 0 && s.Dollars >= b.MaxDollars {
		return "dollars"
	}
	if b.MaxWall > 0 && s.Wall >= b.MaxWall {
		return "wall-clock"
	}
	return ""
}

// Call is a tool call, for loop detection (LOOP-5).
type Call struct {
	Tool string
	Args string
}

// IdenticalCalls reports whether the last n calls are all identical (LOOP-5:
// five identical consecutive tool calls is a loop).
func IdenticalCalls(calls []Call, n int) bool {
	if n <= 0 || len(calls) < n {
		return false
	}
	last := calls[len(calls)-n:]
	for _, c := range last[1:] {
		if c != last[0] {
			return false
		}
	}
	return true
}

// RepeatedChunk reports whether any chunk-length substring appears at least
// `times` times in text (LOOP-5: the same 50-character chunk repeated 10 times).
func RepeatedChunk(text string, chunk, times int) bool {
	if chunk <= 0 || times <= 1 || len(text) < chunk*times {
		return false
	}
	counts := map[string]int{}
	for i := 0; i+chunk <= len(text); i++ {
		s := text[i : i+chunk]
		counts[s]++
		if counts[s] >= times {
			return true
		}
	}
	return false
}

// IdleLimit is how many consecutive no-tool turns count as idle (LOOP-5).
const IdleLimit = 3

// Gate is the completion gate (LOOP-6): a task may finish `done` only if a
// verification command ran, with its exit recorded, since the last edit.
type Gate struct {
	pendingEdit bool // an edit has happened with no verification since
}

// RecordEdit notes a workspace edit.
func (g *Gate) RecordEdit() { g.pendingEdit = true }

// RecordVerification notes a verification command whose exit status was recorded.
func (g *Gate) RecordVerification() { g.pendingEdit = false }

// Verified reports whether the run may finish `done` (LOOP-6). When edits are
// unverified it returns false, and the run is `done_unverified` instead.
func (g *Gate) Verified() bool { return !g.pendingEdit }
