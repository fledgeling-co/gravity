package runtime

import (
	"strings"
	"testing"

	"github.com/fledgeling-co/gravity/internal/model"
)

// CTX-4/5: a working view over budget is compacted — the first turn and the most
// recent portion are kept verbatim, the middle becomes one snapshot turn.
func TestCompactIfNeeded(t *testing.T) {
	big := strings.Repeat("x", 4000) // ~1000 tokens each
	var contents []model.Content
	contents = append(contents, model.Content{Role: model.RoleUser, Parts: []model.Part{{Text: "GOAL: build the thing. " + big}}})
	for i := 0; i < 40; i++ {
		contents = append(contents, model.Content{Role: model.RoleModel, Parts: []model.Part{
			{FunctionCall: &model.FunctionCall{Name: "view_file", Args: map[string]any{"path": "f" + string(rune('a'+i%26)) + ".go"}}},
		}})
		contents = append(contents, model.Content{Role: model.RoleUser, Parts: []model.Part{{Text: big}}})
	}
	before := len(contents)

	out, did := compactIfNeeded(contents, 20_000)
	if !did {
		t.Fatalf("a %d-token view over a 20k budget should compact", estimateViewTokens(contents))
	}
	if len(out) >= before {
		t.Errorf("compaction should shrink the turn count: %d -> %d", before, len(out))
	}
	// first turn kept verbatim (the goal)
	if !strings.Contains(out[0].Parts[0].Text, "GOAL: build the thing") {
		t.Error("the first turn (goal) must be kept verbatim")
	}
	// the structured snapshot rides on the first turn as its last part, so the
	// view keeps strict user/model alternation (MODEL-4)
	snap := out[0].Parts[len(out[0].Parts)-1].Text
	if !strings.Contains(snap, "<compacted_context>") || !strings.Contains(snap, "Goal:") {
		t.Errorf("the first turn should carry the structured snapshot: %q", snap[:min(120, len(snap))])
	}
	// the snapshot names files touched in the replaced span
	if !strings.Contains(snap, "Files touched") {
		t.Error("the snapshot should list files touched in the replaced span")
	}
	assertAlternates(t, out)
	if len(contents[0].Parts) != 1 {
		t.Errorf("compaction mutated the caller's head turn: %d parts", len(contents[0].Parts))
	}
	// the most recent turn is kept verbatim (not the snapshot)
	last := out[len(out)-1]
	if last.Parts[0].Text == "" || strings.Contains(last.Parts[0].Text, "<compacted_context>") {
		t.Error("the most recent turn must be kept verbatim")
	}

	// a small view is untouched
	small := contents[:3]
	if _, did := compactIfNeeded(small, 20_000); did {
		t.Error("a small view under budget must not compact")
	}
}

// CTX-3: old tool observations are masked to placeholders in batches; the recent
// tail and non-observation parts are untouched.
func TestMaskOldObservations(t *testing.T) {
	var contents []model.Content
	// 35 tool-result turns: beyond recent 10 + trigger 20, the oldest batch masks.
	for i := 0; i < 35; i++ {
		contents = append(contents, model.Content{Role: model.RoleUser, Parts: []model.Part{
			{FunctionResponse: &model.FunctionResponse{Name: "view_file", Response: map[string]any{"content": "big output here"}}},
		}})
	}
	n := maskOldObservations(contents)
	if n == 0 {
		t.Fatal("with 35 observations beyond the recent window, a batch should mask")
	}
	// the oldest is masked (placeholder), the most recent is not
	if _, masked := contents[0].Parts[0].FunctionResponse.Response["masked"]; !masked {
		t.Error("the oldest observation should be masked")
	}
	if _, masked := contents[len(contents)-1].Parts[0].FunctionResponse.Response["masked"]; masked {
		t.Error("the most recent observation must not be masked")
	}
}

// CTX-5: compacting a call/response-interleaved transcript must never open the
// kept window on an orphaned functionResponse whose functionCall was dropped.
func TestCompactionPreservesCallResponsePairs(t *testing.T) {
	big := strings.Repeat("y", 4000)
	checkBalanced := func(t *testing.T, label string, out []model.Content) {
		t.Helper()
		for i, c := range out {
			if hasFunctionResponse(c) {
				if i == 0 || len(out[i-1].Parts) == 0 || !out[i-1].Parts[0].IsCall() {
					t.Fatalf("%s: orphaned FunctionResponse at index %d (prev role=%v)", label, i, out[i-1].Role)
				}
			}
		}
	}
	// Sweep several pair counts so both even and odd CompactionSplit positions are tested.
	for pairs := 4; pairs <= 15; pairs++ {
		contents := []model.Content{{Role: model.RoleUser, Parts: []model.Part{{Text: "GOAL: test pairing"}}}}
		for i := 0; i < pairs; i++ {
			contents = append(contents,
				model.Content{Role: model.RoleModel, Parts: []model.Part{{FunctionCall: &model.FunctionCall{Name: "view_file", Args: map[string]any{"path": "a.go"}}}}},
				model.Content{Role: model.RoleUser, Parts: []model.Part{{FunctionResponse: &model.FunctionResponse{Name: "view_file", Response: map[string]any{"output": big}}}}},
			)
		}
		contents = append(contents, model.Content{Role: model.RoleModel, Parts: []model.Part{{Text: "summary"}}})
		if out, did := compactIfNeeded(contents, 4000); did {
			checkBalanced(t, "compactIfNeeded", out)
		}
		if out, dropped := ForceCompact(contents); dropped > 0 {
			checkBalanced(t, "ForceCompact", out)
			assertAlternates(t, out)
		}
	}
}

func assertAlternates(t *testing.T, contents []model.Content) {
	t.Helper()
	for i := 1; i < len(contents); i++ {
		if contents[i].Role == contents[i-1].Role {
			t.Fatalf("adjacent turns %d and %d share role %q (MODEL-4 violation)", i-1, i, contents[i].Role)
		}
	}
}
