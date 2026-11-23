package diag

import "testing"

// LOG-3: the doctor runs checks and summarises pass/fail with fixes.
func TestDoctor(t *testing.T) {
	d := NewDoctor(
		Check{Name: "sandbox", Run: func() CheckResult {
			return CheckResult{Name: "sandbox", Pass: true, Detail: "bubblewrap available"}
		}},
		Check{Name: "api-key", Run: func() CheckResult {
			return CheckResult{Name: "api-key", Pass: false, Detail: "none configured", Fix: "gty usage --explain"}
		}},
	)
	results := d.Run()
	if len(results) != 2 {
		t.Fatalf("results = %d", len(results))
	}
	pass, fail := Summary(results)
	if pass != 1 || fail != 1 {
		t.Errorf("summary pass=%d fail=%d, want 1/1", pass, fail)
	}
	// a failing check carries its fix
	if results[1].Fix == "" {
		t.Error("a failing check should carry a fix")
	}
}

// LOG-4: the bundle states its contents, including a redacted config.
func TestBundleContents(t *testing.T) {
	has := map[string]bool{}
	for _, c := range BundleContents {
		has[c] = true
	}
	if !has["redacted config"] || !has["doctor output"] {
		t.Errorf("bundle contents = %v", BundleContents)
	}
	if len(StandardChecks) < 5 {
		t.Error("expected the standard doctor checks")
	}
}
