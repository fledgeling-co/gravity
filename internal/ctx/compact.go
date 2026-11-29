package ctx

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/fledgeling-co/gravity/internal/model"
)

// Working-view budget, configurable auto-compaction, and bucketed token
// accounting (CTX-4, CTX-5, CTX-11).

// DefaultViewBudgetTokens is the working-view target, even on a larger window
// (CTX-4). Compaction triggers when the view would exceed it.
const DefaultViewBudgetTokens = 128_000

// DefaultCompactThresholdPct is the default working-view fill percentage that
// triggers auto-compaction (CTX-11).
const DefaultCompactThresholdPct = 80

// KeepRecentFraction is how much of the working view compaction keeps verbatim
// (CTX-5): the most recent 30%.
const KeepRecentFraction = 0.30

// CompactOptions configures working-view compaction behavior (CTX-11).
type CompactOptions struct {
	AutoCompact       bool
	ThresholdPct      int     // 1..100; defaults to 80 when <= 0
	WorkingViewTokens int     // working-view token budget; defaults to DefaultViewBudgetTokens when <= 0
	KeepRecentFrac    float64 // verbatim tail fraction; defaults to KeepRecentFraction when <= 0 or >= 1
}

// DefaultCompactOptions returns the default CTX-11 compaction settings.
func DefaultCompactOptions() CompactOptions {
	return CompactOptions{
		AutoCompact:       true,
		ThresholdPct:      DefaultCompactThresholdPct,
		WorkingViewTokens: DefaultViewBudgetTokens,
		KeepRecentFrac:    KeepRecentFraction,
	}
}

// EffectiveBudget returns the normalized working-view budget in tokens.
func (o CompactOptions) EffectiveBudget() int {
	if o.WorkingViewTokens <= 0 {
		return DefaultViewBudgetTokens
	}
	return o.WorkingViewTokens
}

// EffectiveThresholdPct returns the normalized trigger percentage in [1, 100].
func (o CompactOptions) EffectiveThresholdPct() int {
	if o.ThresholdPct <= 0 {
		return DefaultCompactThresholdPct
	}
	if o.ThresholdPct > 100 {
		return 100
	}
	return o.ThresholdPct
}

// EffectiveKeepFraction returns the normalized verbatim tail fraction.
func (o CompactOptions) EffectiveKeepFraction() float64 {
	if o.KeepRecentFrac <= 0 || o.KeepRecentFrac >= 1 {
		return KeepRecentFraction
	}
	return o.KeepRecentFrac
}

// TriggerTokens returns the token threshold at which auto-compaction fires.
func (o CompactOptions) TriggerTokens() int {
	budget := o.EffectiveBudget()
	pct := o.EffectiveThresholdPct()
	trigger := (budget * pct) / 100
	if trigger < 1 {
		return 1
	}
	return trigger
}

// ShouldCompact reports whether auto-compaction should trigger for usedTokens
// under these options (CTX-11). Returns false when AutoCompact is disabled.
func (o CompactOptions) ShouldCompact(usedTokens int) bool {
	if !o.AutoCompact {
		return false
	}
	return usedTokens >= o.TriggerTokens()
}

// ShouldCompact reports whether the working view needs compaction against an
// explicit token budget (CTX-4, preserved for existing runtime callers).
func ShouldCompact(estimatedTokens, budget int) bool {
	if budget <= 0 {
		budget = DefaultViewBudgetTokens
	}
	return estimatedTokens > budget
}

// ShouldCompactWithOptions reports whether auto-compaction should trigger for
// usedTokens under opts (CTX-11).
func ShouldCompactWithOptions(usedTokens int, opts CompactOptions) bool {
	return opts.ShouldCompact(usedTokens)
}

// CompactionSplit returns how many of n entries to replace with a snapshot and
// how many most-recent entries to keep verbatim (CTX-5). At least one entry is
// kept when any exist.
func CompactionSplit(n int, keepFraction float64) (replace, keep int) {
	if n <= 0 {
		return 0, 0
	}
	keep = int(float64(n)*keepFraction + 0.5)
	if keep < 1 {
		keep = 1
	}
	if keep > n {
		keep = n
	}
	return n - keep, keep
}

// CompactWithOptions compacts conversation history when forced or when
// ShouldCompactWithOptions triggers (CTX-5, CTX-11). It preserves:
//   - contents[0] (the initial goal + turn-0 instructions)
//   - balanced functionCall / functionResponse pairs (MODEL-2), including
//     response turns carrying additional user steering text
//   - verbatim Thought and ThoughtSignature fields on every kept part (MODEL-3)
//
// It returns the compacted slice (or original slice unchanged) and the number
// of turns removed.
func CompactWithOptions(contents []model.Content, opts CompactOptions, force bool) ([]model.Content, int) {
	if len(contents) <= 2 {
		return contents, 0
	}
	if !force && !ShouldCompactWithOptions(EstimateHistoryTokens(contents), opts) {
		return contents, 0
	}
	head := cloneContent(contents[0])
	rest := contents[1:]
	replace, _ := CompactionSplit(len(rest), opts.EffectiveKeepFraction())
	replace = safeHistorySplit(rest, replace)
	if replace <= 0 {
		return contents, 0
	}
	replaced := rest[:replace]
	kept := rest[replace:]

	out := make([]model.Content, 0, 2+len(kept))
	out = append(out, head, buildCompactionSnapshot(head, replaced))
	for _, c := range kept {
		out = append(out, cloneContent(c))
	}
	return out, len(contents) - len(out)
}

// safeHistorySplit adjusts replace backward so the kept tail never starts on a
// turn carrying a FunctionResponse whose preceding model FunctionCall was
// compacted away (MODEL-2).
func safeHistorySplit(rest []model.Content, replace int) int {
	if replace <= 0 || replace >= len(rest) {
		return 0
	}
	for replace > 0 && contentHasFunctionResponse(rest[replace]) {
		replace--
	}
	return replace
}

func contentHasFunctionResponse(c model.Content) bool {
	for _, p := range c.Parts {
		if p.FunctionResponse != nil {
			return true
		}
	}
	return false
}

func cloneContent(c model.Content) model.Content {
	parts := make([]model.Part, len(c.Parts))
	for i, p := range c.Parts {
		cp := model.Part{
			Text:             p.Text,
			Thought:          p.Thought,
			ThoughtSignature: p.ThoughtSignature,
		}
		if p.InlineData != nil {
			cp.InlineData = &model.InlineData{
				MIMEType: p.InlineData.MIMEType,
				Data:     p.InlineData.Data,
			}
		}
		if p.FunctionCall != nil {
			fc := *p.FunctionCall
			if p.FunctionCall.Args != nil {
				args := make(map[string]any, len(p.FunctionCall.Args))
				for k, v := range p.FunctionCall.Args {
					args[k] = v
				}
				fc.Args = args
			}
			cp.FunctionCall = &fc
		}
		if p.FunctionResponse != nil {
			fr := *p.FunctionResponse
			if p.FunctionResponse.Response != nil {
				resp := make(map[string]any, len(p.FunctionResponse.Response))
				for k, v := range p.FunctionResponse.Response {
					resp[k] = v
				}
				fr.Response = resp
			}
			cp.FunctionResponse = &fr
		}
		parts[i] = cp
	}
	return model.Content{Role: c.Role, Parts: parts}
}

func buildCompactionSnapshot(head model.Content, replaced []model.Content) model.Content {
	var filesRead, filesChanged, actions []string
	seenRead := map[string]bool{}
	seenChanged := map[string]bool{}
	for _, c := range replaced {
		for _, p := range c.Parts {
			if p.FunctionCall == nil {
				continue
			}
			name := p.FunctionCall.Name
			actions = append(actions, name)
			path, _ := p.FunctionCall.Args["path"].(string)
			if path == "" {
				continue
			}
			switch name {
			case "edit", "write_to_file":
				if !seenChanged[path] {
					seenChanged[path] = true
					filesChanged = append(filesChanged, path)
				}
			default:
				if !seenRead[path] {
					seenRead[path] = true
					filesRead = append(filesRead, path)
				}
			}
		}
	}
	goal := ""
	for _, p := range head.Parts {
		if p.Text != "" {
			goal = p.Text
			break
		}
	}
	var b strings.Builder
	b.WriteString("<compacted_context>\n")
	b.WriteString("Earlier turns were compacted to stay within the working-view budget (CTX-5). State so far:\n")
	if goal != "" {
		g := strings.Join(strings.Fields(goal), " ")
		runes := []rune(g)
		if len(runes) > 500 {
			g = string(runes[:500]) + "…"
		}
		b.WriteString("- Goal: " + neutralizeContextBody(g) + "\n")
	}
	if len(filesChanged) > 0 {
		b.WriteString("- Files changed: " + strings.Join(sanitizeCompactionItems(capSlice(filesChanged, 40)), ", ") + "\n")
	}
	if len(filesRead) > 0 {
		b.WriteString("- Files read: " + strings.Join(sanitizeCompactionItems(capSlice(filesRead, 40)), ", ") + "\n")
	}
	if len(actions) > 0 {
		b.WriteString(fmt.Sprintf("- %d earlier tool actions (%s)\n", len(actions), strings.Join(sanitizeCompactionItems(dedupeLimited(actions, 12)), ", ")))
	}
	b.WriteString("The most recent turns follow verbatim.\n")
	b.WriteString("</compacted_context>")
	return model.Content{Role: model.RoleUser, Parts: []model.Part{{Text: b.String()}}}
}

func sanitizeCompactionItems(xs []string) []string {
	out := make([]string, len(xs))
	for i, x := range xs {
		out[i] = neutralizeContextBody(strings.Join(strings.Fields(x), " "))
	}
	return out
}

func capSlice(xs []string, max int) []string {
	if len(xs) <= max {
		return xs
	}
	return xs[:max]
}

func dedupeLimited(xs []string, max int) []string {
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

// BreakdownInput carries the per-bucket inputs for EstimateBreakdown (CTX-11).
type BreakdownInput struct {
	SystemPrompt string
	CoreToolJSON []string
	MCPToolJSON  []string
	SkillsText   string
	Instructions string
	History      []model.Content
	CachedTokens int
	PromptTokens int
	Options      CompactOptions
}

// TokenBreakdown is the bucketed working-view token accounting matching
// tui.ContextStats (CTX-11, TUI-28, TUI-29).
type TokenBreakdown struct {
	SystemTokens        int
	CoreToolTokens      int
	MCPToolTokens       int
	SkillTokens         int
	InstructionTokens   int
	HistoryTokens       int
	TotalTokens         int
	BudgetTokens        int
	CachedPct           int
	AutoCompact         bool
	CompactThresholdPct int
}

// EstimateTextTokens estimates token count for text (~4 UTF-8 bytes per token).
func EstimateTextTokens(s string) int {
	if len(s) == 0 {
		return 0
	}
	return (len(s) + 3) / 4
}

// inlineMediaTokenEstimate is a conservative per-attachment token estimate
// (~258 tokens, matching Gemini's fixed-tile image/media floor) so multimodal
// history triggers compaction instead of counting as zero tokens (MM-1, CTX-5).
const inlineMediaTokenEstimate = 258

// EstimateHistoryTokens estimates token count for a conversation history.
func EstimateHistoryTokens(contents []model.Content) int {
	chars := 0
	for _, c := range contents {
		for _, p := range c.Parts {
			chars += len(p.Text)
			if p.InlineData != nil {
				chars += inlineMediaTokenEstimate * 4
			}
			if p.FunctionCall != nil {
				chars += len(p.FunctionCall.Name) + 16
				if len(p.FunctionCall.Args) > 0 {
					if data, err := json.Marshal(p.FunctionCall.Args); err == nil {
						chars += len(data)
					} else {
						chars += len(fmt.Sprint(p.FunctionCall.Args))
					}
				}
			}
			if p.FunctionResponse != nil {
				chars += len(p.FunctionResponse.Name) + 16
				if len(p.FunctionResponse.Response) > 0 {
					if data, err := json.Marshal(p.FunctionResponse.Response); err == nil {
						chars += len(data)
					} else {
						chars += len(fmt.Sprint(p.FunctionResponse.Response))
					}
				}
			}
		}
	}
	if chars == 0 {
		return 0
	}
	return (chars + 3) / 4
}

// EstimateBreakdown computes exact per-bucket token estimates and cached ratio
// for `/context` and the persistent statusline (CTX-11).
func EstimateBreakdown(in BreakdownInput) TokenBreakdown {
	sysTok := EstimateTextTokens(in.SystemPrompt)
	coreTok := estimateSliceTokens(in.CoreToolJSON)
	mcpTok := estimateSliceTokens(in.MCPToolJSON)
	skillTok := EstimateTextTokens(in.SkillsText)
	instrTok := EstimateTextTokens(in.Instructions)
	histTok := EstimateHistoryTokens(in.History)
	total := sysTok + coreTok + mcpTok + skillTok + instrTok + histTok

	denom := in.PromptTokens
	if denom <= 0 {
		denom = total
	}
	cachedPct := 0
	if in.CachedTokens > 0 && denom > 0 {
		cachedPct = (in.CachedTokens * 100) / denom
		if cachedPct > 100 {
			cachedPct = 100
		}
	}

	return TokenBreakdown{
		SystemTokens:        sysTok,
		CoreToolTokens:      coreTok,
		MCPToolTokens:       mcpTok,
		SkillTokens:         skillTok,
		InstructionTokens:   instrTok,
		HistoryTokens:       histTok,
		TotalTokens:         total,
		BudgetTokens:        in.Options.EffectiveBudget(),
		CachedPct:           cachedPct,
		AutoCompact:         in.Options.AutoCompact,
		CompactThresholdPct: in.Options.EffectiveThresholdPct(),
	}
}

func estimateSliceTokens(items []string) int {
	chars := 0
	for _, s := range items {
		chars += len(s)
	}
	if chars == 0 {
		return 0
	}
	return (chars + 3) / 4
}

// Snapshot is the structured state the replaced portion becomes (CTX-5). The
// verbatim requirements and failed approaches are kept because generic
// compression hurt repository work in the cited study.
type Snapshot struct {
	Goal                 string
	RequirementsVerbatim string
	KeyKnowledge         []string
	FilesRead            []string
	FilesCreated         []string
	FilesChanged         []string
	Decisions            []string
	LastVerification     string
	FailedApproaches     []string
	RecentActions        []string
	Plan                 string
}
