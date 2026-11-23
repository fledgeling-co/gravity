package loop

import (
	"strings"
	"testing"
	"time"
)

func TestTurnStepsAndPartition(t *testing.T) {
	if len(TurnSteps) != 5 || TurnSteps[0] != "assemble context" {
		t.Errorf("turn steps = %v", TurnSteps)
	}
	calls := []Call{{"grep", "x"}, {"edit", "f"}, {"read", "y"}}
	ro := func(c Call) bool { return c.Tool == "grep" || c.Tool == "read" }
	conc, ord := PartitionCalls(calls, ro)
	if len(conc) != 2 || len(ord) != 1 || ord[0].Tool != "edit" {
		t.Errorf("partition: concurrent %v ordered %v", conc, ord)
	}
}

func TestEnvSnapshot(t *testing.T) {
	cmd := EnvSnapshotCommand()
	for _, want := range []string{"pwd", "head -20", "git rev-parse", "go version", "node --version"} {
		if !strings.Contains(cmd, want) {
			t.Errorf("env snapshot missing %q", want)
		}
	}
	if EnvSnapshotTimeout != 15*time.Second {
		t.Error("env snapshot timeout should be 15s")
	}
}

func TestPhaseThinking(t *testing.T) {
	pt := DefaultPhaseThinking()
	if pt[PhasePlan] != "high" || pt[PhaseAct] != "medium" || pt[PhaseVerify] != "high" {
		t.Errorf("phase thinking = %v", pt)
	}
}

func TestTimeSignal(t *testing.T) {
	if TimeSignal(time.Second, 0) != "" {
		t.Error("no budget → no signal")
	}
	s := TimeSignal(5*time.Second, time.Minute)
	if !strings.Contains(s, "elapsed") || !strings.Contains(s, "5s") {
		t.Errorf("time signal = %q", s)
	}
	if TimeSignalsDefault {
		t.Error("time signals off by default")
	}
}
