package eval

import (
	"math"
	"testing"
)

func TestConfigHash(t *testing.T) {
	a := ConfigHash("gemini-4-argon", "medium", "subscription", "p1")
	b := ConfigHash("gemini-4-argon", "medium", "subscription", "p1")
	c := ConfigHash("gemini-4-argon", "high", "subscription", "p1")
	if a != b {
		t.Error("same config should hash the same")
	}
	if a == c {
		t.Error("different thinking level should hash differently")
	}
}

func TestMemStore(t *testing.T) {
	var s Store = &MemStore{}
	s.Save(Run{Model: "gemini-4-argon", Outcome: "done"})
	s.Save(Run{Model: "gemini-4-argon", Outcome: "error"})
	if len(s.All()) != 2 {
		t.Errorf("store has %d runs, want 2", len(s.All()))
	}
}

// EVAL-2: paired difference mean and interval.
func TestPaired(t *testing.T) {
	// identical arms → mean 0
	ps := Paired([]float64{0, 0, 0, 0})
	if ps.Mean != 0 || ps.N != 4 {
		t.Errorf("zero diffs: %+v", ps)
	}
	// a consistent +5 difference, small variance → interval around 5
	ps = Paired([]float64{5, 5, 4, 6, 5})
	if math.Abs(ps.Mean-5) > 0.01 {
		t.Errorf("mean = %v, want 5", ps.Mean)
	}
	if ps.Lower >= ps.Mean || ps.Upper <= ps.Mean {
		t.Errorf("interval does not bracket the mean: %+v", ps)
	}
	if Paired(nil).N != 0 {
		t.Error("empty input → zero stats")
	}
}

// EVAL-7: a publishable number carries every field.
func TestReportHeaderComplete(t *testing.T) {
	h := ReportHeader{SuiteVersion: "diolog-swe-bench@1", GravityVersion: "0.0.0", PromptHash: "abc",
		Model: "gemini-4-argon", ThinkingLevel: "medium", Backend: "subscription", RunCount: 3, Date: "2026-11-23"}
	if !h.Complete() {
		t.Error("a full header should be complete")
	}
	h.PromptHash = ""
	if h.Complete() {
		t.Error("a header missing the prompt hash is not publishable")
	}
}

// EVAL-8: a deterministic dev/held-out split.
func TestSplit(t *testing.T) {
	tasks := []string{"a", "b", "c", "d", "e", "f", "g", "h", "i", "j"}
	dev, held := Split(tasks, 0.3, 42)
	if len(held) != 3 || len(dev) != 7 {
		t.Errorf("split sizes: dev %d held %d", len(dev), len(held))
	}
	// deterministic for a seed
	dev2, held2 := Split(tasks, 0.3, 42)
	if len(dev2) != len(dev) || held2[0] != held[0] {
		t.Error("split not deterministic for a seed")
	}
	// no overlap
	inHeld := map[string]bool{}
	for _, h := range held {
		inHeld[h] = true
	}
	for _, d := range dev {
		if inHeld[d] {
			t.Errorf("%s in both sets", d)
		}
	}
}

// EVAL-6: a trace that contains the answer is flagged.
func TestScanForLeak(t *testing.T) {
	trace := "git show HEAD~1 ... the fix is return x+1 ..."
	if got := ScanForLeak(trace, []string{"return x+1"}); len(got) != 1 {
		t.Errorf("leak not flagged: %v", got)
	}
	if got := ScanForLeak("clean trace", []string{"secret fix"}); len(got) != 0 {
		t.Errorf("false positive: %v", got)
	}
}
