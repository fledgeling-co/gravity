package ctx

// Working-view budget and compaction (CTX-4, CTX-5).

// DefaultViewBudgetTokens is the working-view target, even on a larger window
// (CTX-4). Compaction triggers when the view would exceed it.
const DefaultViewBudgetTokens = 128_000

// KeepRecentFraction is how much of the working view compaction keeps verbatim
// (CTX-5): the most recent 30%.
const KeepRecentFraction = 0.30

// ShouldCompact reports whether the working view needs compaction (CTX-4).
func ShouldCompact(estimatedTokens, budget int) bool {
	if budget <= 0 {
		budget = DefaultViewBudgetTokens
	}
	return estimatedTokens > budget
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
