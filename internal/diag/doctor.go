package diag

// Doctor is the gty doctor diagnostic (LOG-3): one pass/fail line per check with
// a fix for each failure, spending no model tokens. The bug-report bundle (LOG-4)
// collects the diagnostics into one archive whose contents are stated.

// CheckResult is one check's outcome (LOG-3).
type CheckResult struct {
	Name   string
	Pass   bool
	Detail string
	Fix    string // shown only on failure or a warning
	// Warn marks a passing check that still needs attention (⚠): it does not
	// fail the run but carries its fix.
	Warn bool
	// Optional marks a check whose failure does not fail gty doctor — a tool only
	// some features need.
	Optional bool
}

// Check is a named diagnostic check. Run reads the environment; it never calls a
// model.
type Check struct {
	Name string
	Run  func() CheckResult
}

// StandardChecks are the checks gty doctor performs (LOG-3): sandbox,
// credentials and account, backend reachability, MCP servers, terminal
// capabilities, and the agy binary for the subscription path.
var StandardChecks = []string{"sandbox", "account", "agy-binary", "backend", "mcp", "terminal", "api-key"}

// Doctor runs a set of checks.
type Doctor struct {
	checks []Check
}

// NewDoctor builds a doctor from checks.
func NewDoctor(checks ...Check) *Doctor { return &Doctor{checks: checks} }

// Run executes every check and returns the results in order (LOG-3).
func (d *Doctor) Run() []CheckResult {
	out := make([]CheckResult, 0, len(d.checks))
	for _, c := range d.checks {
		out = append(out, c.Run())
	}
	return out
}

// Summary counts passes and failures.
func Summary(results []CheckResult) (pass, fail int) {
	for _, r := range results {
		if r.Pass || r.Optional {
			pass++
		} else {
			fail++
		}
	}
	return pass, fail
}

// BundleContents lists what gty doctor --bundle collects, so nothing leaves the
// machine unseen (LOG-4). The config is included redacted (LOG-2).
var BundleContents = []string{
	"diagnostic log",
	"doctor output",
	"versions (gty, go, os)",
	"redacted config",
}
