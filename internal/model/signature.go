package model

import "github.com/fledgeling-co/gravity/internal/errs"

// ValidateSignatures enforces MODEL-3: the first function-call part of a model
// step must carry a thought signature, or Gemini returns a 400. Only the first
// call of the step must carry it; Gravity preserves it exactly where it arrived.
func ValidateSignatures(modelParts []Part) error {
	for _, p := range modelParts {
		if p.IsCall() {
			if p.ThoughtSignature == "" {
				return errs.New(errs.ReasonThoughtSignatureMissing,
					"the first function call of a model step is missing its thought signature",
					map[string]string{"function": p.FunctionCall.Name})
			}
			return nil // the first call carried it; the rest need not
		}
	}
	return nil // no calls in this step
}

// ValidateNoInterleave enforces MODEL-3's parallel rule: in a sequence of parts,
// all function calls come before all function responses. A call appearing after
// a response is interleaving, which Gemini rejects.
func ValidateNoInterleave(parts []Part) error {
	seenResult := false
	for _, p := range parts {
		if p.IsResult() {
			seenResult = true
			continue
		}
		if p.IsCall() && seenResult {
			return errs.New(errs.ReasonToolCallsInterleaved,
				"tool calls and results are interleaved", nil)
		}
	}
	return nil
}
