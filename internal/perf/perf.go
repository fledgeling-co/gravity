// Package perf holds Gravity's performance budgets (PRD §19): the targets this
// document sets for startup, memory, latency and binary size, the soft Go memory
// limit (PERF-8), and the CI regression check that fails a merge beyond 10%
// (PERF-9). The live measurements are taken in CI; this package is the budget
// table and the enforcement logic.
package perf

import (
	"bufio"
	"fmt"
	"io"
	"math"
	"runtime/debug"
	"strconv"
	"strings"
)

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

// CIGates are the budgets measured live on every merge to main (PERF-9) by
// scripts/perf-check.sh. It must list exactly the gates covered by CIMetrics.
var CIGates = []string{"PERF-1", "PERF-2", "PERF-3", "PERF-7"}

// Metric names one live CI reading taken by scripts/perf-check.sh.
type Metric string

// The live CI readings. scripts/perf-check.sh emits one `<metric>=<value>`
// line per reading and internal/perf/perfgate judges them against CIMetrics.
const (
	MetricVersionMedianMS Metric = "perf1_version_median_ms"
	MetricVersionRSSMiB   Metric = "perf1_version_rss_mib"
	MetricFirstFrameMS    Metric = "perf2_first_frame_ms"
	MetricIdleRSSMiB      Metric = "perf3_idle_rss_mib"
	MetricIdleProcesses   Metric = "perf3_idle_processes"
	MetricBinaryMiB       Metric = "perf7_binary_mib"
)

// CIMetric binds a live reading to its §19 gate and budget.
type CIMetric struct {
	Metric Metric
	Gate   string
	Budget float64
	Unit   string
}

// CIMetrics is the single source of the CI budget table: every limit
// scripts/perf-check.sh enforces comes from these constants.
var CIMetrics = []CIMetric{
	{MetricVersionMedianMS, "PERF-1", VersionMaxMedianMS, "ms"},
	{MetricVersionRSSMiB, "PERF-1", VersionMaxRSSMiB, "MiB"},
	{MetricFirstFrameMS, "PERF-2", LaunchToFrameMaxMS, "ms"},
	{MetricIdleRSSMiB, "PERF-3", IdleMaxRSSMiB, "MiB"},
	{MetricIdleProcesses, "PERF-3", IdleMaxProcesses, "processes"},
	{MetricBinaryMiB, "PERF-7", BinaryMaxMiB, "MiB"},
}

// Verdict is one judged CI reading.
type Verdict struct {
	CIMetric
	Measured float64
	Limit    float64 // Budget plus RegressionTolerance
	OK       bool
}

// ParseReadings reads `<metric>=<value>` lines (blank lines ignored) as emitted
// by scripts/perf-check.sh. A malformed line, a non-numeric value, or a metric
// reported twice is an error.
func ParseReadings(r io.Reader) (map[Metric]float64, error) {
	out := map[Metric]float64{}
	sc := bufio.NewScanner(r)
	line := 0
	for sc.Scan() {
		line++
		text := strings.TrimSpace(sc.Text())
		if text == "" {
			continue
		}
		name, raw, ok := strings.Cut(text, "=")
		if !ok || strings.TrimSpace(name) == "" {
			return nil, fmt.Errorf("perf: line %d: want <metric>=<value>, got %q", line, text)
		}
		v, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
		if err != nil {
			return nil, fmt.Errorf("perf: line %d: metric %q: %w", line, name, err)
		}
		m := Metric(strings.TrimSpace(name))
		if _, dup := out[m]; dup {
			return nil, fmt.Errorf("perf: line %d: metric %q reported twice", line, m)
		}
		out[m] = v
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("perf: read readings: %w", err)
	}
	return out, nil
}

// Evaluate judges a full set of live CI readings against CIMetrics using
// WithinBudget (PERF-9). Every CI metric must be present and no unknown metric
// may appear, so a measurement the script forgot to take fails the gate instead
// of passing silently. Verdicts are returned in CIMetrics order.
func Evaluate(measured map[Metric]float64) ([]Verdict, error) {
	known := make(map[Metric]bool, len(CIMetrics))
	for _, m := range CIMetrics {
		known[m.Metric] = true
	}
	for name := range measured {
		if !known[name] {
			return nil, fmt.Errorf("perf: unknown CI metric %q", name)
		}
	}
	out := make([]Verdict, 0, len(CIMetrics))
	for _, m := range CIMetrics {
		v, ok := measured[m.Metric]
		if !ok {
			return nil, fmt.Errorf("perf: missing CI metric %q (%s)", m.Metric, m.Gate)
		}
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
			return nil, fmt.Errorf("perf: invalid value %v for CI metric %q", v, m.Metric)
		}
		out = append(out, Verdict{
			CIMetric: m,
			Measured: v,
			Limit:    m.Budget * (1 + RegressionTolerance),
			OK:       WithinBudget(v, m.Budget),
		})
	}
	return out, nil
}
