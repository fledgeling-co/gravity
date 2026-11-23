package loop

import (
	"strings"
	"time"
)

// Turn structure (LOOP-2), the turn-0 environment snapshot (LOOP-7), effort per
// phase (LOOP-8), and time signals (LOOP-9).

// TurnSteps is the fixed sequence of a turn (LOOP-2).
var TurnSteps = []string{
	"assemble context",
	"call the model (streaming)",
	"validate and dispatch tool calls",
	"record observations",
	"decide whether to continue",
}

// PartitionCalls splits a turn's tool calls into those that can run concurrently
// (independent read-only calls) and those that must run in emission order (writes
// and workspace-touching commands) (LOOP-2). Results are returned to the model
// all together after the step, in emission order.
func PartitionCalls(calls []Call, readOnly func(Call) bool) (concurrent, ordered []Call) {
	for _, c := range calls {
		if readOnly(c) {
			concurrent = append(concurrent, c)
		} else {
			ordered = append(ordered, c)
		}
	}
	return concurrent, ordered
}

// EnvSnapshotTimeout caps the turn-0 environment snapshot (LOOP-7).
const EnvSnapshotTimeout = 15 * time.Second

// EnvSnapshotCommand is the one compound, read-only command run before the first
// model call (LOOP-7): working directory, a capped listing, git state, tool
// versions, package managers and free memory. It fails silently.
func EnvSnapshotCommand() string {
	parts := []string{
		"pwd",
		"ls -1A 2>/dev/null | head -20",
		"git rev-parse --abbrev-ref HEAD 2>/dev/null",
		"git status --porcelain 2>/dev/null | head -20",
		"go version 2>/dev/null",
		"python3 --version 2>/dev/null",
		"node --version 2>/dev/null",
		"java -version 2>&1 | head -1",
		"rustc --version 2>/dev/null",
		"gcc --version 2>/dev/null | head -1",
		"g++ --version 2>/dev/null | head -1",
		"command -v pnpm npm yarn pip cargo go 2>/dev/null",
	}
	return strings.Join(parts, "; ")
}

// Phase is a loop phase for per-phase effort (LOOP-8).
type Phase string

const (
	PhasePlan   Phase = "plan"
	PhaseAct    Phase = "act"
	PhaseVerify Phase = "verify"
)

// DefaultPhaseThinking is the starting per-phase thinking level (LOOP-8): higher
// for planning and verification, lower for execution. Measured in M2.
func DefaultPhaseThinking() map[Phase]string {
	return map[Phase]string{PhasePlan: "high", PhaseAct: "medium", PhaseVerify: "high"}
}

// TimeSignalsDefault is whether elapsed-time signals are appended to tool results
// (LOOP-9): off by default, unmeasured on Gemini.
const TimeSignalsDefault = false

// TimeSignal renders the elapsed/total signal appended to a tool result when a
// wall-clock budget is set (LOOP-9).
func TimeSignal(elapsed, budget time.Duration) string {
	if budget <= 0 {
		return ""
	}
	return "elapsed " + dur(elapsed) + " / " + dur(budget)
}

func dur(d time.Duration) string {
	return d.Round(time.Second).String()
}
