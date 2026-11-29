// Package policy is Gravity's permission model (PRD §12.2): the four modes and
// what each allows, allow/deny policy rules where deny always wins and the repo
// file can only narrow the user file (POL-1), the deterministic destructive
// classifier that runs before the reviewer in every mode (POL-4), compound AST
// shell evaluation with benign `cd` prefix precision (POL-7), the reviewer's
// field→decision computation (POL-3), and approval scopes (POL-6).
package policy

// Mode is a permission mode (§12.2).
type Mode string

const (
	ModePlan        Mode = "plan"
	ModeAsk         Mode = "ask"
	ModeAcceptEdits Mode = "accept-edits"
	ModeAuto        Mode = "auto"
)

// Valid reports whether m is a known mode.
func (m Mode) Valid() bool {
	switch m {
	case ModePlan, ModeAsk, ModeAcceptEdits, ModeAuto:
		return true
	}
	return false
}

// Decision is what to do with an action.
type Decision string

const (
	Allow Decision = "allow"
	Ask   Decision = "ask"
	Deny  Decision = "deny"
)

// Kind is the kind of action being judged.
type Kind string

const (
	KindRead    Kind = "read"
	KindEdit    Kind = "edit"
	KindCommand Kind = "command"
)

// Permit returns a mode's base decision for an action, before policy rules, the
// destructive check and the reviewer refine it (§12.2). readOnlyCommand marks a
// command the deterministic classifier judged read-only.
func (m Mode) Permit(kind Kind, readOnlyCommand bool) Decision {
	switch kind {
	case KindRead:
		return Allow // reads are allowed in every mode
	case KindEdit:
		switch m {
		case ModePlan:
			return Deny
		case ModeAsk:
			return Ask
		default: // accept-edits, auto
			return Allow
		}
	case KindCommand:
		switch m {
		case ModePlan:
			if readOnlyCommand {
				return Allow
			}
			return Deny
		case ModeAsk, ModeAcceptEdits:
			return Ask
		case ModeAuto:
			return Allow // the sandbox and reviewer decide anything crossing it
		}
	}
	return Ask
}

// PermitCommand evaluates a shell command against m and pol using compound AST
// precision (POL-1, POL-4, POL-7):
//   - Explicit policy Deny always wins.
//   - Destructive commands (including nested in &&, ||, ;, |, $(...), backticks,
//     `sh -c`, `eval`, or unparseable syntax) never auto-allow: Plan denies, all
//     other modes require approval (Ask).
//   - Benign relative `cd <subdir> && <cmd>` chains evaluate `<cmd>` in
//     `<subdir>` without falsely prompting on `cd`.
func (m Mode) PermitCommand(pol Policy, action Action) Decision {
	if dec, matched := pol.EvaluateCompound(action); matched {
		if dec == Deny {
			return Deny
		}
		if dec == Ask {
			if m == ModePlan {
				return Deny
			}
			return Ask
		}
		if dec == Allow {
			if destructive, _ := IsDestructiveCompound(action.Command); destructive {
				if m == ModePlan {
					return Deny
				}
				return Ask
			}
			return Allow
		}
	}
	if destructive, _ := IsDestructiveCompound(action.Command); destructive {
		if m == ModePlan {
			return Deny
		}
		return Ask
	}
	return m.Permit(KindCommand, IsReadOnlyCompound(action.Command))
}

// Scope is how far an approval reaches (POL-6).
type Scope string

const (
	ScopeOnce    Scope = "once"
	ScopeSession Scope = "session"
	ScopePolicy  Scope = "policy"
)

// DefaultScope is the approval scope offered first (POL-6).
const DefaultScope = ScopeOnce
