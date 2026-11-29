package perf

import (
	"math"
	"runtime/debug"
	"strings"
	"testing"
)

// PERF-9: a measurement within budget plus the 10% tolerance passes.
func TestWithinBudget(t *testing.T) {
	if !WithinBudget(60, 60) {
		t.Error("exactly at budget should pass")
	}
	if !WithinBudget(66, 60) {
		t.Error("within the 10% tolerance should pass")
	}
	if WithinBudget(67, 60) {
		t.Error("beyond the tolerance should fail")
	}
	if !WithinBudget(1e9, 0) {
		t.Error("a zero budget is unbounded")
	}
}

// PERF-8: ApplyMemLimit sets the Go soft memory limit.
func TestApplyMemLimit(t *testing.T) {
	orig := debug.SetMemoryLimit(-1)
	defer debug.SetMemoryLimit(orig)

	ApplyMemLimit(DefaultGoMemLimitBytes)
	if got := debug.SetMemoryLimit(-1); got != DefaultGoMemLimitBytes {
		t.Errorf("mem limit = %d, want %d", got, DefaultGoMemLimitBytes)
	}
	// a non-positive value leaves it unchanged
	cur := debug.SetMemoryLimit(-1)
	ApplyMemLimit(0)
	if got := debug.SetMemoryLimit(-1); got != cur {
		t.Error("ApplyMemLimit(0) should not change the limit")
	}
}

func TestBudgetsAndGates(t *testing.T) {
	if len(Budgets) != 7 {
		t.Errorf("budgets = %d, want 7", len(Budgets))
	}
	has := map[string]bool{}
	for _, g := range CIGates {
		has[g] = true
	}
	for _, g := range []string{"PERF-1", "PERF-2", "PERF-3", "PERF-7"} {
		if !has[g] {
			t.Errorf("CI gates missing %s", g)
		}
	}
}

// PERF-9: CIGates lists exactly the gates scripts/perf-check.sh measures via
// CIMetrics, and every CI metric's budget is the §19 constant.
func TestCIGatesMatchCIMetrics(t *testing.T) {
	fromMetrics := map[string]bool{}
	for _, m := range CIMetrics {
		fromMetrics[m.Gate] = true
		if m.Budget <= 0 {
			t.Errorf("%s has non-positive budget %v", m.Metric, m.Budget)
		}
	}
	if len(fromMetrics) != len(CIGates) {
		t.Fatalf("CIGates = %v, CIMetrics cover %v", CIGates, fromMetrics)
	}
	for _, g := range CIGates {
		if !fromMetrics[g] {
			t.Errorf("CIGates lists %s but no CI metric measures it", g)
		}
	}
	want := map[Metric]float64{
		MetricVersionMedianMS: VersionMaxMedianMS,
		MetricVersionRSSMiB:   VersionMaxRSSMiB,
		MetricFirstFrameMS:    LaunchToFrameMaxMS,
		MetricIdleRSSMiB:      IdleMaxRSSMiB,
		MetricIdleProcesses:   IdleMaxProcesses,
		MetricBinaryMiB:       BinaryMaxMiB,
	}
	for _, m := range CIMetrics {
		if want[m.Metric] != m.Budget {
			t.Errorf("%s budget = %v, want %v", m.Metric, m.Budget, want[m.Metric])
		}
	}
}

func goodReadings() map[Metric]float64 {
	return map[Metric]float64{
		MetricVersionMedianMS: 7,
		MetricVersionRSSMiB:   14,
		MetricFirstFrameMS:    40,
		MetricIdleRSSMiB:      20,
		MetricIdleProcesses:   1,
		MetricBinaryMiB:       14,
	}
}

func TestEvaluate(t *testing.T) {
	vs, err := Evaluate(goodReadings())
	if err != nil {
		t.Fatal(err)
	}
	if len(vs) != len(CIMetrics) {
		t.Fatalf("verdicts = %d, want %d", len(vs), len(CIMetrics))
	}
	for _, v := range vs {
		if !v.OK {
			t.Errorf("%s unexpectedly failed: %+v", v.Metric, v)
		}
	}

	// Within tolerance passes; beyond it fails.
	r := goodReadings()
	r[MetricFirstFrameMS] = 110
	r[MetricIdleProcesses] = 2
	vs, err = Evaluate(r)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range vs {
		switch v.Metric {
		case MetricFirstFrameMS:
			if !v.OK || math.Abs(v.Limit-110) > 1e-9 {
				t.Errorf("110ms first frame should pass at limit 110: %+v", v)
			}
		case MetricIdleProcesses:
			if v.OK {
				t.Errorf("2 idle processes must fail PERF-3: %+v", v)
			}
		}
	}

	// Missing, unknown, and invalid readings are errors, never a pass.
	r = goodReadings()
	delete(r, MetricBinaryMiB)
	if _, err := Evaluate(r); err == nil {
		t.Error("missing metric should error")
	}
	r = goodReadings()
	r["perf9_bogus"] = 1
	if _, err := Evaluate(r); err == nil {
		t.Error("unknown metric should error")
	}
	r = goodReadings()
	r[MetricIdleRSSMiB] = -1
	if _, err := Evaluate(r); err == nil {
		t.Error("negative reading should error")
	}
}

func TestParseReadings(t *testing.T) {
	got, err := ParseReadings(strings.NewReader("perf1_version_median_ms=7.5\n\n perf7_binary_mib = 14 \n"))
	if err != nil {
		t.Fatal(err)
	}
	if got[MetricVersionMedianMS] != 7.5 || got[MetricBinaryMiB] != 14 || len(got) != 2 {
		t.Errorf("readings = %v", got)
	}
	for _, bad := range []string{"novalue\n", "=3\n", "perf7_binary_mib=abc\n", "perf7_binary_mib=1\nperf7_binary_mib=2\n"} {
		if _, err := ParseReadings(strings.NewReader(bad)); err == nil {
			t.Errorf("ParseReadings(%q) should error", bad)
		}
	}
}
