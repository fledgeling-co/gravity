package loop

import (
	"strings"
	"testing"
	"time"
)

func TestTurnSteps(t *testing.T) {
	if len(TurnSteps) != 5 || TurnSteps[0] != "assemble context" {
		t.Errorf("turn steps = %v", TurnSteps)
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
