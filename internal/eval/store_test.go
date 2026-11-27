package eval

import (
	"path/filepath"
	"testing"
)

func TestFileStoreRoundTripAndSuiteFilter(t *testing.T) {
	p := filepath.Join(t.TempDir(), "evals", "runs.jsonl")
	st := NewFileStore(p)
	if len(st.All()) != 0 {
		t.Fatalf("empty store should return 0 runs")
	}
	r1 := Run{Suite: "diolog-swe-bench", TaskID: "t1", ConfigHash: "c1", PromptHash: "p1", Model: "gemini-4-argon", Outcome: "done", Verified: true}
	r2 := Run{Suite: "terminal-bench-2.0", TaskID: "t2", ConfigHash: "c2", PromptHash: "p1", Model: "gemini-4-neon", Outcome: "done_unverified", Verified: false}
	if err := st.Save(r1); err != nil {
		t.Fatalf("Save r1: %v", err)
	}
	if err := st.Save(r2); err != nil {
		t.Fatalf("Save r2: %v", err)
	}
	if got := len(st.All()); got != 2 {
		t.Fatalf("All() = %d, want 2", got)
	}
	swe := st.BySuite("diolog-swe-bench")
	if len(swe) != 1 || swe[0].TaskID != "t1" || !swe[0].Verified {
		t.Fatalf("BySuite = %+v, want [t1 verified]", swe)
	}
}
