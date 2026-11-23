package plan

// Per-model plan offering (PLAN-2), agy-compatible artifacts (PLAN-3), and the
// plan-mode flow (PLAN-4).

// Offering decides whether update_plan is offered, per model (PLAN-2): the
// Gemini 4 default is set by an M2 ablation.
type Offering struct {
	byModel map[string]bool
	def     bool
}

// NewOffering builds an offering with a default.
func NewOffering(def bool) *Offering {
	return &Offering{byModel: map[string]bool{}, def: def}
}

// Set overrides the offering for a model.
func (o *Offering) Set(model string, on bool) { o.byModel[model] = on }

// Offer reports whether update_plan is offered for a model (PLAN-2).
func (o *Offering) Offer(model string) bool {
	if v, ok := o.byModel[model]; ok {
		return v
	}
	return o.def
}

// Artifacts are the agy-compatible plan files written on request (PLAN-3).
var Artifacts = []string{"task.md", "implementation_plan.md", "walkthrough.md"}

// PlanModeStages are the plan-then-implement flow (PLAN-4): read-only
// exploration, a proposed plan, approval before edits, then implementation.
var PlanModeStages = []string{"explore (read-only)", "propose plan", "await approval", "implement"}
