package runtime

import (
	"fmt"
	"strings"

	"github.com/fledgeling-co/gravity/internal/ctx"
	"github.com/fledgeling-co/gravity/internal/model"
)

// Working-view compaction in the loop (CTX-4, CTX-5). The loop accumulates the
// conversation as []model.Content; this is the bridge that keeps that view under
// the token budget. When the estimated view exceeds the budget, the oldest part
// of the transcript is replaced with one structured snapshot turn and the most
// recent KeepRecentFraction is kept verbatim, as CTX-5 requires. The ctx package
// owns the thresholds and the split; this owns the model.Content mapping.

// estimateViewTokens is the rough token estimate for the working view (~4 chars /
// token), matching prompt.EstimateTokens.
func estimateViewTokens(contents []model.Content) int {
	n := 0
	for _, c := range contents {
		for _, p := range c.Parts {
			n += len(p.Text)
			if p.InlineData != nil {
				n += 258 * 4
			}
			if p.FunctionCall != nil {
				n += len(p.FunctionCall.Name) + 64
			}
			if p.FunctionResponse != nil {
				n += len(fmt.Sprint(p.FunctionResponse.Response))
			}
		}
	}
	return (n + 3) / 4
}

// compactIfNeeded compacts the working view when it exceeds the budget (CTX-4). It
// always keeps the first turn (the goal and instructions) and the most recent
// KeepRecentFraction verbatim, and replaces the middle with one snapshot turn. It
// returns the (possibly) compacted contents and whether it compacted.
// ForceCompact compacts a conversation now, whatever its size (the /compact
// command, CTX-5): it keeps the first turn and the most recent portion and
// replaces the middle with one structured state turn, returning the new
// conversation and how many turns it dropped.
func ForceCompact(contents []model.Content) ([]model.Content, int) {
	if len(contents) <= 2 {
		return contents, 0
	}
	head := contents[0]
	rest := contents[1:]
	replace, _ := ctx.CompactionSplit(len(rest), ctx.KeepRecentFraction)
	replace = safeCompactionSplit(head, rest, replace)
	if replace <= 0 {
		return contents, 0
	}
	replaced, kept := rest[:replace], rest[replace:]
	out := make([]model.Content, 0, 1+len(kept))
	out = append(out, headWithSnapshot(head, snapshotContent(head, replaced)))
	out = append(out, kept...)
	return out, len(contents) - len(out)
}

func compactIfNeeded(contents []model.Content, budget int) ([]model.Content, bool) {
	if !ctx.ShouldCompact(estimateViewTokens(contents), budget) {
		return contents, false
	}
	if len(contents) <= 2 {
		return contents, false // nothing to compact beyond the first turn
	}
	// The first turn carries the goal + instructions; never replace it.
	head := contents[0]
	rest := contents[1:]
	replace, _ := ctx.CompactionSplit(len(rest), ctx.KeepRecentFraction)
	replace = safeCompactionSplit(head, rest, replace)
	if replace <= 0 {
		return contents, false
	}
	replaced, kept := rest[:replace], rest[replace:]
	out := make([]model.Content, 0, 1+len(kept))
	out = append(out, headWithSnapshot(head, snapshotContent(head, replaced)))
	out = append(out, kept...)
	return out, true
}

// headWithSnapshot attaches the <compacted_context> snapshot to the first turn
// as an extra part instead of a separate turn, so the compacted view keeps
// strict user/model alternation (MODEL-4). The head's parts are copied, never
// mutated in place, because the caller's history still references them.
func headWithSnapshot(head, snapshot model.Content) model.Content {
	parts := make([]model.Part, 0, len(head.Parts)+len(snapshot.Parts))
	parts = append(parts, head.Parts...)
	parts = append(parts, snapshot.Parts...)
	return model.Content{Role: head.Role, Parts: parts}
}

// safeCompactionSplit adjusts the split index so the kept tail (1) never starts
// on an orphaned functionResponse whose preceding model functionCall was
// compacted away (CTX-5), and (2) prefers starting on a turn whose role differs
// from head.Role so head (carrying the snapshot) and the kept tail maintain
// strict user/model alternation (MODEL-4). If the history is degenerate and has
// no opposite-role turn anywhere after rest[0], it falls back to the nearest
// non-functionResponse split so /compact can still shrink it.
func safeCompactionSplit(head model.Content, rest []model.Content, replace int) int {
	if replace <= 0 || replace >= len(rest) {
		return 0
	}
	// First choice: walk backward to a valid opposite-role boundary.
	for r := replace; r > 0; r-- {
		if !hasFunctionResponse(rest[r]) && rest[r].Role != head.Role {
			return r
		}
	}
	// Second choice: walk forward to a valid opposite-role boundary (keeping at least 1 turn).
	for r := replace + 1; r < len(rest); r++ {
		if !hasFunctionResponse(rest[r]) && rest[r].Role != head.Role {
			return r
		}
	}
	// Degenerate single-role history (e.g. synthetic test fixture): keep call/response safety only.
	for r := replace; r > 0; r-- {
		if !hasFunctionResponse(rest[r]) {
			return r
		}
	}
	return 0
}

func hasFunctionResponse(c model.Content) bool {
	for _, p := range c.Parts {
		if p.FunctionResponse != nil {
			return true
		}
	}
	return false
}

// snapshotContent renders the replaced portion as one structured state turn
// (CTX-5): the goal from the first turn, the files touched and the tool actions in
// the replaced span, so the model keeps the thread without the full transcript.
func snapshotContent(head model.Content, replaced []model.Content) model.Content {
	var filesTouched, actions []string
	seen := map[string]bool{}
	for _, c := range replaced {
		for _, p := range c.Parts {
			if p.FunctionCall == nil {
				continue
			}
			name := p.FunctionCall.Name
			actions = append(actions, name)
			if path, ok := p.FunctionCall.Args["path"].(string); ok && path != "" && !seen[path] {
				seen[path] = true
				filesTouched = append(filesTouched, path)
			}
		}
	}
	goal := firstText(head)
	var b strings.Builder
	b.WriteString("<compacted_context>\n")
	b.WriteString("Earlier turns were compacted to stay within the working-view budget (CTX-5). State so far:\n")
	if goal != "" {
		b.WriteString("- Goal: " + oneLine(goal, 500) + "\n")
	}
	if len(filesTouched) > 0 {
		b.WriteString("- Files touched: " + strings.Join(dedupeCap(filesTouched, 40), ", ") + "\n")
	}
	if len(actions) > 0 {
		b.WriteString(fmt.Sprintf("- %d earlier tool actions (%s)\n", len(actions), strings.Join(dedupeCap(actions, 12), ", ")))
	}
	b.WriteString("The most recent turns follow verbatim.\n")
	b.WriteString("</compacted_context>")
	return model.Content{Role: model.RoleUser, Parts: []model.Part{{Text: b.String()}}}
}

func firstText(c model.Content) string {
	for _, p := range c.Parts {
		if p.Text != "" {
			return p.Text
		}
	}
	return ""
}

func oneLine(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > max {
		s = s[:max] + "…"
	}
	return s
}

func dedupeCap(xs []string, max int) []string {
	seen := map[string]bool{}
	var out []string
	for _, x := range xs {
		if seen[x] {
			continue
		}
		seen[x] = true
		out = append(out, x)
		if len(out) >= max {
			break
		}
	}
	return out
}

// maskOldObservations applies CTX-3 batched observation masking to the working
// view: old tool results (function responses) beyond the most recent ones become
// a one-line placeholder, in batches, keeping reasoning and the recent tail
// intact. It bridges the loop's []model.Content to ctx.MaskBatch (the policy) and
// applies the masks back onto the parts. It returns how many it masked.
func maskOldObservations(contents []model.Content) int {
	// Index every function-response part in order, as observations.
	type ref struct{ ci, pi int }
	var refs []ref
	var obs []ctx.Observation
	for ci := range contents {
		for pi := range contents[ci].Parts {
			p := contents[ci].Parts[pi]
			if p.FunctionResponse == nil {
				continue
			}
			refs = append(refs, ref{ci, pi})
			obs = append(obs, ctx.Observation{
				Kind: ctx.KindObservation,
				Tool: p.FunctionResponse.Name,
				Size: len(fmt.Sprint(p.FunctionResponse.Response)),
			})
		}
	}
	n := ctx.MaskBatch(obs)
	if n == 0 {
		return 0
	}
	// contents is a shallow copy of the loop's history: its Parts slices and
	// FunctionResponse pointers are shared with l.History (and any rollback
	// snapshot). Copy-on-write each touched content's parts and response so
	// masking never rewrites a turn some other holder still references.
	copied := map[int]bool{}
	for i, o := range obs {
		if !o.Masked {
			continue
		}
		r := refs[i]
		if contents[r.ci].Parts[r.pi].FunctionResponse == nil {
			continue
		}
		if !copied[r.ci] {
			contents[r.ci].Parts = append([]model.Part(nil), contents[r.ci].Parts...)
			copied[r.ci] = true
		}
		part := &contents[r.ci].Parts[r.pi]
		fr := *part.FunctionResponse
		fr.Response = map[string]any{"masked": o.Placeholder()}
		part.FunctionResponse = &fr
	}
	return n
}
