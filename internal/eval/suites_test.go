package eval

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// EVAL-3: the 1.0 suite set includes the private primary, Terminal-Bench and the
// long-horizon suite, and the private one is primary.
func TestSuites1_0(t *testing.T) {
	if _, ok := LookupSuite("diolog-swe-bench"); !ok {
		t.Error("diolog-swe-bench missing")
	}
	if _, ok := LookupSuite("terminal-bench"); !ok {
		t.Error("terminal-bench missing")
	}
	if _, ok := LookupSuite("gravity-long-horizon"); !ok {
		t.Error("long-horizon suite missing")
	}
	if PrimarySuite().ID != "diolog-swe-bench" {
		t.Errorf("primary should be the private suite, got %q", PrimarySuite().ID)
	}
}

// EVAL-4: a well-formed long-horizon session validates; a forward or empty
// dependency is rejected.
func TestLongHorizonValidate(t *testing.T) {
	good := LongHorizonSession{ID: "s1", Steps: []LongHorizonStep{
		{Index: 1, Prompt: "add a config key", PlantsRequirement: "key telemetry exists"},
		{Index: 2, Prompt: "change a file", ChangesFile: "config.go"},
		{Index: 3, Prompt: "verify the key still defaults off", DependsOnStep: 1},
	}}
	if err := good.Validate(); err != nil {
		t.Errorf("good session rejected: %v", err)
	}

	forward := LongHorizonSession{ID: "s2", Steps: []LongHorizonStep{
		{Index: 1, Prompt: "x", DependsOnStep: 2},
		{Index: 2, Prompt: "y", PlantsRequirement: "z"},
	}}
	if forward.Validate() == nil {
		t.Error("a forward dependency should be rejected")
	}

	dangling := LongHorizonSession{ID: "s3", Steps: []LongHorizonStep{
		{Index: 1, Prompt: "x"},
		{Index: 2, Prompt: "y", DependsOnStep: 1},
	}}
	if dangling.Validate() == nil {
		t.Error("a dependency on a step that plants nothing should be rejected")
	}
}

// EVAL-4: a replay enumerates every session × policy cell.
func TestPlanReplays(t *testing.T) {
	sessions := []LongHorizonSession{{ID: "a"}, {ID: "b"}}
	plans := PlanReplays(sessions, ReplayPolicies)
	if len(plans) != len(sessions)*len(ReplayPolicies) {
		t.Fatalf("expected %d plans, got %d", len(sessions)*len(ReplayPolicies), len(plans))
	}
	if len(ReplayPolicies) != 3 {
		t.Errorf("EVAL-4 compares 3 policies, got %d", len(ReplayPolicies))
	}
}

// EVAL-5: a comparison whose arms ran on different infra is rejected.
func TestValidateComparison(t *testing.T) {
	a := Infra{MachineClass: "c7g.2xlarge", CPULimit: "8", MemLimitGB: 16, ContainerImage: "img@sha256:abc"}
	b := a
	if err := ValidateComparison(a, b); err != nil {
		t.Errorf("identical infra should compare: %v", err)
	}
	if !a.SameAs(b) {
		t.Error("SameAs should be true for identical infra")
	}
	b.MemLimitGB = 32
	if ValidateComparison(a, b) == nil {
		t.Error("different memory limit must be rejected (EVAL-5)")
	}
	b = a
	b.ContainerImage = "img@sha256:def"
	if ValidateComparison(a, b) == nil {
		t.Error("different image must be rejected (EVAL-5)")
	}
}

// EVAL-3: Harbor ACP manifest (eval/harbor/gravity-acp.json) parses and points
// to `gty acp`.
func TestHarborACPManifestValid(t *testing.T) {
	path := filepath.Join("..", "..", "eval", "harbor", "gravity-acp.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	var m struct {
		ID           string `json:"id"`
		Name         string `json:"name"`
		Version      string `json:"version"`
		License      string `json:"license"`
		Distribution struct {
			Local struct {
				Cmd  string            `json:"cmd"`
				Args []string          `json:"args"`
				Env  map[string]string `json:"env"`
			} `json:"local"`
		} `json:"distribution"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("unmarshal manifest: %v", err)
	}
	if m.ID != "gravity" || m.Distribution.Local.Cmd != "gty" {
		t.Fatalf("unexpected manifest identity/cmd: %+v", m)
	}
	if len(m.Distribution.Local.Args) == 0 || m.Distribution.Local.Args[0] != "acp" {
		t.Fatalf("manifest args = %v, want acp subcommand first", m.Distribution.Local.Args)
	}
}
