package plan

import "testing"

// PLAN-2: update_plan offering is per-model with a default.
func TestOffering(t *testing.T) {
	o := NewOffering(false)
	if o.Offer("gemini-4-argon") {
		t.Error("default off should not offer")
	}
	o.Set("gemini-4-argon", true)
	if !o.Offer("gemini-4-argon") {
		t.Error("per-model override on")
	}
	if o.Offer("gemini-4-carbon") {
		t.Error("another model keeps the default")
	}
}

// PLAN-3/PLAN-4: artifact names and the plan-mode flow.
func TestArtifactsAndStages(t *testing.T) {
	if len(Artifacts) != 3 || Artifacts[0] != "task.md" {
		t.Errorf("artifacts = %v", Artifacts)
	}
	if len(PlanModeStages) != 4 || PlanModeStages[len(PlanModeStages)-1] != "implement" {
		t.Errorf("plan stages = %v", PlanModeStages)
	}
}
