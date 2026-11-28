package model

import (
	"errors"
	"testing"

	"github.com/fledgeling-co/gravity/internal/errs"
)

func TestThinkingLevel(t *testing.T) {
	if !ThinkingLow.PublicAPIValid() || !ThinkingMedium.PublicAPIValid() || !ThinkingHigh.PublicAPIValid() {
		t.Error("low/medium/high should be public-API valid")
	}
	if ThinkingXHigh.PublicAPIValid() {
		t.Error("xhigh is not valid on the public API")
	}
	if !ThinkingXHigh.Valid() {
		t.Error("xhigh is a valid level (subscription)")
	}
	if ThinkingXHigh.SubscriptionValue() != "100" {
		t.Errorf("xhigh subscription value = %q, want 100", ThinkingXHigh.SubscriptionValue())
	}
	if ThinkingHigh.SubscriptionValue() != "high" {
		t.Errorf("high subscription value = %q, want high", ThinkingHigh.SubscriptionValue())
	}
	if ThinkingLevel("ludicrous").Valid() {
		t.Error("unknown level reported valid")
	}
}

func TestRequestValidate(t *testing.T) {
	// MODEL-4: a request may not end with a model turn
	req := Request{Contents: []Content{
		{Role: RoleUser, Parts: []Part{{Text: "hi"}}},
		{Role: RoleModel, Parts: []Part{{Text: "hello"}}},
	}}
	assertReason(t, req.Validate(), errs.ReasonModelPrefillUnsupported)

	// MODEL-5: unknown thinking level
	bad := Request{
		Contents: []Content{{Role: RoleUser, Parts: []Part{{Text: "hi"}}}},
		Config:   GenerationConfig{Thinking: ThinkingLevel("max")},
	}
	assertReason(t, bad.Validate(), errs.ReasonInvalidThinkingLevel)

	// empty request is an error (plain)
	if (Request{}).Validate() == nil {
		t.Error("empty request should not validate")
	}

	// a well-formed request validates and gets the default output cap
	ok := Request{
		Contents: []Content{{Role: RoleUser, Parts: []Part{{Text: "hi"}}}},
		Config:   GenerationConfig{Thinking: ThinkingHigh},
	}
	if err := ok.Validate(); err != nil {
		t.Fatalf("valid request rejected: %v", err)
	}
	if ok.WithDefaults().Config.MaxOutputTokens != DefaultMaxOutputTokens {
		t.Errorf("WithDefaults did not set the output cap")
	}
}

func TestValidateSignatures(t *testing.T) {
	sig := "sig-abc"
	// first call missing its signature
	parts := []Part{{Text: "thinking"}, {FunctionCall: &FunctionCall{Name: "grep"}}}
	assertReason(t, ValidateSignatures(parts), errs.ReasonThoughtSignatureMissing)

	// first call carries the signature → ok (second need not)
	parts = []Part{
		{FunctionCall: &FunctionCall{Name: "grep"}, ThoughtSignature: sig},
		{FunctionCall: &FunctionCall{Name: "read"}},
	}
	if err := ValidateSignatures(parts); err != nil {
		t.Errorf("signed first call rejected: %v", err)
	}
	// no calls → nothing to check
	if err := ValidateSignatures([]Part{{Text: "just text"}}); err != nil {
		t.Errorf("text-only step rejected: %v", err)
	}
}

func TestValidateNoInterleave(t *testing.T) {
	// all calls then all results → ok
	ok := []Part{
		{FunctionCall: &FunctionCall{Name: "a"}},
		{FunctionCall: &FunctionCall{Name: "b"}},
		{FunctionResponse: &FunctionResponse{Name: "a"}},
		{FunctionResponse: &FunctionResponse{Name: "b"}},
	}
	if err := ValidateNoInterleave(ok); err != nil {
		t.Errorf("all-calls-then-results rejected: %v", err)
	}
	// a call after a result → interleaved
	bad := []Part{
		{FunctionCall: &FunctionCall{Name: "a"}},
		{FunctionResponse: &FunctionResponse{Name: "a"}},
		{FunctionCall: &FunctionCall{Name: "b"}},
	}
	assertReason(t, ValidateNoInterleave(bad), errs.ReasonToolCallsInterleaved)
}

func assertReason(t *testing.T, err error, want errs.Reason) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error with reason %s, got nil", want)
	}
	var ge *errs.Error
	if !errors.As(err, &ge) {
		t.Fatalf("error is not *errs.Error: %v", err)
	}
	if ge.Reason != want {
		t.Errorf("reason = %s, want %s", ge.Reason, want)
	}
}
