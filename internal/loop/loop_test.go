package loop

import (
	"testing"
	"time"
)

func TestDeterministicNextSpeaker(t *testing.T) {
	if DeterministicNextSpeaker(true, "anything", false) != SpeakerModel {
		t.Error("after a tool result the model continues")
	}
	if DeterministicNextSpeaker(false, "", false) != SpeakerModel {
		t.Error("an empty message continues to the model")
	}
	if DeterministicNextSpeaker(false, "Shall I proceed?", true) != SpeakerUser {
		t.Error("a question to the user yields to the user")
	}
	if DeterministicNextSpeaker(false, "I changed the file.", false) != SpeakerAmbiguous {
		t.Error("a plain statement is ambiguous")
	}
}

func TestBudgetExceeded(t *testing.T) {
	b := Budget{MaxTurns: 10, MaxTokens: 1000, MaxDollars: 1.0, MaxWall: time.Minute}
	if b.Exceeded(Spent{Turns: 5, Tokens: 500}) != "" {
		t.Error("within budget should return empty")
	}
	if b.Exceeded(Spent{Turns: 10}) != "turns" {
		t.Error("turns budget")
	}
	if b.Exceeded(Spent{Tokens: 1000}) != "tokens" {
		t.Error("tokens budget")
	}
	if b.Exceeded(Spent{Dollars: 1.5}) != "dollars" {
		t.Error("dollars budget")
	}
	if b.Exceeded(Spent{Wall: 2 * time.Minute}) != "wall-clock" {
		t.Error("wall budget")
	}
	// zero fields are unlimited
	if (Budget{}).Exceeded(Spent{Turns: 1e6, Tokens: 1e9}) != "" {
		t.Error("zero budget is unlimited")
	}
}

func TestIdenticalCalls(t *testing.T) {
	calls := []Call{{"grep", "x"}, {"grep", "x"}, {"grep", "x"}, {"grep", "x"}, {"grep", "x"}}
	if !IdenticalCalls(calls, 5) {
		t.Error("five identical calls should be detected")
	}
	calls[2] = Call{"read", "y"}
	if IdenticalCalls(calls, 5) {
		t.Error("a differing call breaks the loop")
	}
	if IdenticalCalls([]Call{{"a", "b"}}, 5) {
		t.Error("too few calls")
	}
}

func TestRepeatedChunk(t *testing.T) {
	text := ""
	for i := 0; i < 10; i++ {
		text += "0123456789012345678901234567890123456789012345678\n" // 50 chars
	}
	if !RepeatedChunk(text, 50, 10) {
		t.Error("a 50-char chunk repeated 10 times should be detected")
	}
	if RepeatedChunk("abcabcabc", 50, 10) {
		t.Error("short text should not trigger")
	}
}

func TestCompletionGate(t *testing.T) {
	var g Gate
	if !g.Verified() {
		t.Error("a run with no edits is verified")
	}
	g.RecordEdit()
	if g.Verified() {
		t.Error("an unverified edit should block done")
	}
	g.RecordVerification()
	if !g.Verified() {
		t.Error("a verification after the edit should allow done")
	}
	g.RecordEdit()
	if g.Verified() {
		t.Error("a later edit re-blocks done")
	}
}
