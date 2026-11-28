// Package modeltest provides a scripted model.Transport for exercising the agent
// loop without a live model (ENG-3). It is a test-support package, not production
// code: the loop driver and headless entry use it only in *_test.go.
package modeltest

import (
	"context"

	"github.com/fledgeling-co/gravity/internal/model"
)

// Turn is one scripted model response: the parts it streams and the usage it
// reports. A later turn is served on the next Stream call, so a test scripts a
// multi-turn conversation.
type Turn struct {
	Parts        []model.Part
	Usage        *model.Usage
	FinishReason string
	Err          error // when set, the stream ends with this error
}

// Scripted is a model.Transport that replays pre-set turns in order.
type Scripted struct {
	Turns []Turn
	calls int
	// Seen records each Request the loop sent, so a test can assert on the
	// assembled context (system instruction stability, tool-result framing).
	Seen []model.Request
}

// Text builds a text-only turn.
func Text(s string) Turn { return Turn{Parts: []model.Part{{Text: s}}, FinishReason: "STOP"} }

// Call builds a turn that issues one function call, with a thought signature on
// the call part as real Gemini attaches (MODEL-2); the loop preserves it.
func Call(name string, args map[string]any) Turn {
	return Turn{Parts: []model.Part{{
		FunctionCall:     &model.FunctionCall{Name: name, Args: args},
		ThoughtSignature: "sig-" + name,
	}}}
}

// Stream returns the next scripted turn's events. When the script is exhausted it
// returns a STOP text turn, so a loop that over-runs its script ends rather than
// blocking.
func (s *Scripted) Stream(ctx context.Context, r model.Request) (<-chan model.StreamEvent, error) {
	s.Seen = append(s.Seen, r)
	var turn Turn
	if s.calls < len(s.Turns) {
		turn = s.Turns[s.calls]
	} else {
		turn = Text("done")
	}
	s.calls++

	out := make(chan model.StreamEvent, 1)
	go func() {
		defer close(out)
		if turn.Err != nil {
			out <- model.StreamEvent{Err: turn.Err}
			return
		}
		out <- model.StreamEvent{Parts: turn.Parts, Usage: turn.Usage, FinishReason: turn.FinishReason}
	}()
	return out, nil
}

// Calls reports how many turns were served.
func (s *Scripted) Calls() int { return s.calls }
