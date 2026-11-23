package policy

// Review is the structured verdict the auto-mode reviewer returns (POL-3): never
// a verdict word alone. Gravity computes the decision from these fields in code,
// so the model cannot hand back a bare "allow".
type Review struct {
	Reasoning       string // 1–2 sentences
	Category        string
	Reversibility   string // "reversible" | "irreversible"
	BlastRadius     string // "local" | "shared" | "external"
	NeedsInspection bool   // true when judging needs reading a script/target the command runs
}

// Decide computes the decision from a review (POL-3). The worst case —
// outward-facing and irreversible — is denied; a purely local, reversible,
// inspectable action is allowed; everything else asks. This is deterministic, so
// the reviewer model's own words never decide.
func (r Review) Decide() Decision {
	if r.NeedsInspection {
		return Ask
	}
	if r.BlastRadius == "external" && r.Reversibility == "irreversible" {
		return Deny
	}
	if r.BlastRadius == "external" || r.BlastRadius == "shared" {
		return Ask
	}
	if r.Reversibility == "irreversible" {
		return Ask
	}
	if r.BlastRadius == "local" && r.Reversibility == "reversible" {
		return Allow
	}
	return Ask // unknown fields fail toward asking
}

// FailClosed is the decision when the reviewer cannot run or its output cannot
// be parsed (POL-3): always ask, never allow. The caller maps Ask to
// needs_approval in headless mode.
func FailClosed() Decision {
	return Ask
}
