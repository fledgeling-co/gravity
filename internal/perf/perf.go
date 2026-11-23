// Package perf holds Gravity's performance budgets (PRD §19): the targets this
// document sets for startup, memory, latency and binary size, the soft Go memory
// limit (PERF-8), and the CI regression check that fails a merge beyond 10%
// (PERF-9). The live measurements are taken in CI; this package is the budget
// table and the enforcement logic.
package perf

import "runtime/debug"

// MiB is a mebibyte.
const MiB int64 = 1 << 20

// Budget targets (§19). The measurable subset is checked in CI (CIGates).
const (
	VersionMaxMedianMS   = 15  // PERF-1: gty --version
	VersionMaxRSSMiB     = 15  // PERF-1
	LaunchToFrameMaxMS   = 100 // PERF-2
	IdleMaxProcesses     = 1   // PERF-3
	IdleMaxRSSMiB        = 40  // PERF-3
	ActiveMaxRSSMiB      = 150 // PERF-4: 100-turn session, no subagents
	SubagentMaxRSSMiB    = 10  // PERF-5: each additional subagent, 0 processes
	StreamKeystrokeMaxMS = 50  // PERF-6: keystroke to screen, p95
	BinaryMaxMiB         = 60  // PERF-7: macOS arm64 binary
)

// Budget is one row of the §19 table.
type Budget struct {
	ID      string
	Measure string
	Value   string
}

// Budgets is the §19 budget table.
var Budgets = []Budget{
	{"PERF-1", "gty --version", "≤15ms median, ≤15MiB RSS"},
	{"PERF-2", "launch to first interactive frame", "≤100ms"},
	{"PERF-3", "idle TUI, no MCP used", "1 process, ≤40MiB RSS"},
	{"PERF-4", "active session, 100 turns, no subagents", "≤150MiB RSS"},
	{"PERF-5", "each additional subagent", "≤10MiB RSS, 0 processes"},
	{"PERF-6", "keystroke to screen while streaming", "≤50ms p95"},
	{"PERF-7", "binary size, macOS arm64", "≤60MiB"},
}

// DefaultGoMemLimitBytes is the soft Go memory limit (PERF-8): 256 MiB, which
// bounds GC headroom — the one memory cost inherent to the language.
const DefaultGoMemLimitBytes = 256 * MiB

// ApplyMemLimit sets the Go runtime soft memory limit (PERF-8). A non-positive
// value leaves it unset.
func ApplyMemLimit(bytes int64) {
	if bytes > 0 {
		debug.SetMemoryLimit(bytes)
	}
}

// RegressionTolerance is how far a CI measurement may exceed its budget before
// failing a merge (PERF-9): 10%.
const RegressionTolerance = 0.10

// WithinBudget reports whether a measured value is within budget plus the
// regression tolerance (PERF-9). A non-positive budget is treated as unbounded.
func WithinBudget(measured, budget float64) bool {
	return budget <= 0 || measured <= budget*(1+RegressionTolerance)
}

// CIGates are the budgets measured on every merge to main (PERF-9).
var CIGates = []string{"PERF-1", "PERF-3", "PERF-7"}
