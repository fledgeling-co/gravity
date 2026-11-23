package eval

import "fmt"

// Suites for 1.0 (EVAL-3), the long-horizon suite (EVAL-4), and the
// infrastructure held constant within a comparison (EVAL-5). This file is the
// harness side: the suite registry, the long-horizon session model and its
// replay over context policies, and the infra manifest the runner pins. Live
// baselines need metered/subscription access (M0); the definitions and the
// replay/pinning logic are exercised here without it, the same way the transport
// code is exercised without a live backend.

// SuiteKind distinguishes a one-shot task suite from the long-horizon suite.
type SuiteKind string

const (
	SuiteSWE         SuiteKind = "swe"          // SWE-style single-task repair
	SuiteTerminal    SuiteKind = "terminal"     // Terminal-Bench via Harbor
	SuiteLongHorizon SuiteKind = "long-horizon" // EVAL-4 dependent multi-request
)

// Suite is one eval suite Gravity runs for 1.0 (EVAL-3).
type Suite struct {
	ID      string
	Kind    SuiteKind
	Version string // the exact release of the benchmark, pinned for comparability
	Adapter string // how Gravity plugs in (a provider adapter, a Harbor runner)
	Primary bool   // the private suite is primary; public ones guard against contamination
}

// Suites1_0 is the suite set for 1.0 (EVAL-3): the private diolog-swe-bench
// through a `gravity` provider adapter, the current Terminal-Bench through its
// Harbor runner, and the long-horizon suite (EVAL-4).
var Suites1_0 = []Suite{
	{ID: "diolog-swe-bench", Kind: SuiteSWE, Version: "current",
		Adapter: "packages/harness/src/adapters/gravity (OpenAI-compatible gateway, MODEL-10)", Primary: true},
	{ID: "terminal-bench", Kind: SuiteTerminal, Version: "4.1",
		Adapter: "Harbor runner"},
	{ID: "terminal-bench-2.0", Kind: SuiteTerminal, Version: "2.0",
		Adapter: "Harbor runner"},
	{ID: "gravity-long-horizon", Kind: SuiteLongHorizon, Version: "1",
		Adapter: "internal replay (EVAL-4)"},
}

// LookupSuite returns a suite by id (EVAL-3).
func LookupSuite(id string) (Suite, bool) {
	for _, s := range Suites1_0 {
		if s.ID == id {
			return s, true
		}
	}
	return Suite{}, false
}

// PrimarySuite returns the primary suite, the private one used as the headline
// number because public suites risk contamination (EVAL-3, §24 risk table).
func PrimarySuite() Suite {
	for _, s := range Suites1_0 {
		if s.Primary {
			return s
		}
	}
	return Suite{}
}

// LongHorizonStep is one request in a long-horizon session (EVAL-4). A step may
// plant a requirement that a later step depends on, change a file, or record a
// previously failed approach, so the suite measures whether the agent carries
// state across a multi-hour session rather than solving one prompt.
type LongHorizonStep struct {
	Index             int
	Prompt            string
	PlantsRequirement string // a requirement introduced here that a later step checks
	ChangesFile       string // a file this step changes, which a later step must respect
	FailedApproach    string // an approach recorded as already tried and rejected
	DependsOnStep     int    // the step whose planted requirement this one verifies (0 = none)
}

// LongHorizonSession is a dependent multi-request session (EVAL-4).
type LongHorizonSession struct {
	ID    string
	Steps []LongHorizonStep
}

// Validate checks a session is well-formed (EVAL-4): every dependency points at
// an earlier step that actually planted a requirement, so the suite cannot
// silently contain an unsatisfiable or trivial dependency.
func (s LongHorizonSession) Validate() error {
	planted := map[int]bool{}
	for _, st := range s.Steps {
		if st.PlantsRequirement != "" {
			planted[st.Index] = true
		}
	}
	for _, st := range s.Steps {
		if st.DependsOnStep == 0 {
			continue
		}
		if st.DependsOnStep >= st.Index {
			return fmt.Errorf("step %d depends on a later-or-same step %d", st.Index, st.DependsOnStep)
		}
		if !planted[st.DependsOnStep] {
			return fmt.Errorf("step %d depends on step %d, which plants no requirement", st.Index, st.DependsOnStep)
		}
	}
	return nil
}

// ContextPolicy names a context-management policy a long-horizon session is
// replayed under (EVAL-4, CTX-4): the compaction trigger the run uses.
type ContextPolicy struct {
	Name           string
	CompactTrigger int // working-view token budget that triggers compaction (CTX-4)
}

// ReplayPolicies are the context policies EVAL-4 compares (CTX-4: 64k, 128k,
// 50%-of-window), so the suite measures continuation correctness and billed
// cache behaviour under each.
var ReplayPolicies = []ContextPolicy{
	{Name: "64k", CompactTrigger: 64_000},
	{Name: "128k", CompactTrigger: 128_000},
	{Name: "half-window", CompactTrigger: 0}, // 0 = 50% of the model's context window
}

// ReplayPlan is one (session × policy) cell the harness will run (EVAL-4).
type ReplayPlan struct {
	Session string
	Policy  string
}

// PlanReplays enumerates every session × policy cell for a replay (EVAL-4). The
// harness runs each cell; the measurement needs live access, the enumeration
// does not.
func PlanReplays(sessions []LongHorizonSession, policies []ContextPolicy) []ReplayPlan {
	var out []ReplayPlan
	for _, s := range sessions {
		for _, p := range policies {
			out = append(out, ReplayPlan{Session: s.ID, Policy: p.Name})
		}
	}
	return out
}

// Infra is the infrastructure held constant within a comparison (EVAL-5):
// machine class, resource limits and container image. Anthropic measured a
// 6-point swing from resource limits alone with model and harness fixed, so a
// comparison that lets these vary is not a comparison.
type Infra struct {
	MachineClass   string
	CPULimit       string
	MemLimitGB     int
	ContainerImage string // pinned by digest, not a floating tag
}

// SameAs reports whether two runs' infrastructure matches (EVAL-5). A comparison
// whose two arms disagree on any field is rejected rather than reported.
func (i Infra) SameAs(o Infra) bool {
	return i.MachineClass == o.MachineClass && i.CPULimit == o.CPULimit &&
		i.MemLimitGB == o.MemLimitGB && i.ContainerImage == o.ContainerImage
}

// ValidateComparison refuses a comparison whose arms ran on different infra
// (EVAL-5), naming the first field that differs so the mismatch is actionable.
func ValidateComparison(a, b Infra) error {
	switch {
	case a.MachineClass != b.MachineClass:
		return fmt.Errorf("machine class differs: %q vs %q", a.MachineClass, b.MachineClass)
	case a.CPULimit != b.CPULimit:
		return fmt.Errorf("CPU limit differs: %q vs %q", a.CPULimit, b.CPULimit)
	case a.MemLimitGB != b.MemLimitGB:
		return fmt.Errorf("memory limit differs: %dGB vs %dGB", a.MemLimitGB, b.MemLimitGB)
	case a.ContainerImage != b.ContainerImage:
		return fmt.Errorf("container image differs: %q vs %q", a.ContainerImage, b.ContainerImage)
	}
	return nil
}
