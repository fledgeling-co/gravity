package ctx

import (
	"fmt"
	"strings"
	"testing"
)

func makeVerboseGoTest(n int) string {
	var b strings.Builder
	for i := 0; i < n; i++ {
		fmt.Fprintf(&b, "=== RUN   TestCase%d\n--- PASS: TestCase%d (0.01s)\n", i, i)
	}
	b.WriteString("PASS\nok  \tgithub.com/example/pkg\t1.250s\n")
	return b.String()
}

// CTX-12: collapses verbose passing output across all 7 recognized test runners
// while pointing at the full-log artifact and preserving warnings + stderr.
func TestCollapsePassingTestOutputAllRunners(t *testing.T) {
	cases := []struct {
		name      string
		cmd       string
		stdout    string
		stderr    string
		wantParts []string
	}{
		{
			name:   "go test verbose with warning and stderr",
			cmd:    "cd apps/api && CGO_ENABLED=0 go test -v ./...",
			stdout: makeVerboseGoTest(25) + "WARNING: deprecated helper used\n",
			stderr: "go: downloading example.com/mod v1.0.0\n",
			wantParts: []string{
				"✓ 25 passed in 1.25s — full log: /tmp/art-go.log",
				"WARNING: deprecated helper used",
				"stderr:\ngo: downloading example.com/mod v1.0.0",
			},
		},
		{
			name: "pytest",
			cmd:  "pytest -v",
			stdout: strings.Repeat("tests/test_api.py::test_ok PASSED\n", 30) +
				"======== 30 passed, 2 skipped in 2.40s ========\n",
			wantParts: []string{"✓ 30 passed (2 skipped) in 2.40s — full log: /tmp/art-go.log"},
		},
		{
			name: "jest",
			cmd:  "npx jest --verbose",
			stdout: strings.Repeat("  ✓ handles input correctly (3 ms)\n", 30) +
				"Test Suites: 4 passed, 4 total\nTests:       42 passed, 42 total\nTime:        3.15 s\n",
			wantParts: []string{"✓ 42 passed in 3.15s — full log: /tmp/art-go.log"},
		},
		{
			name: "vitest",
			cmd:  "pnpm test",
			stdout: strings.Repeat(" ✓ src/app.test.ts (5 tests) 12ms\n", 25) +
				" Test Files  5 passed (5)\n      Tests  85 passed (85)\n   Duration  1.92s\n",
			wantParts: []string{"✓ 85 passed in 1.92s — full log: /tmp/art-go.log"},
		},
		{
			name: "cargo test workspace",
			cmd:  "cargo test",
			stdout: strings.Repeat("test engine::tests::works ... ok\n", 30) +
				"test result: ok. 20 passed; 0 failed; 1 ignored; 0 measured; 0 filtered out; finished in 0.40s\n" +
				"test result: ok. 14 passed; 0 failed; 0 ignored; 0 measured; 0 filtered out; finished in 0.25s\n",
			wantParts: []string{"✓ 34 passed (1 skipped) in 0.65s — full log: /tmp/art-go.log"},
		},
		{
			name: "npm test mocha",
			cmd:  "npm test",
			stdout: strings.Repeat("    ✓ validates payload\n", 30) +
				"\n  30 passing (410ms)\n",
			wantParts: []string{"✓ 30 passed in 410ms — full log: /tmp/art-go.log"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := CollapsePassingTestOutput(tc.cmd, 0, tc.stdout, tc.stderr, "/tmp/art-go.log")
			if !ok {
				t.Fatalf("expected output to collapse for %q", tc.cmd)
			}
			for _, w := range tc.wantParts {
				if !strings.Contains(got, w) {
					t.Errorf("collapsed output missing %q:\n%s", w, got)
				}
			}
		})
	}
}

// CTX-12 safety gate: NEVER collapse non-zero exits, failures, panics, data
// races, unrecognized commands, short outputs, or unparseable output.
func TestCollapsePassingTestOutputNeverHidesFailures(t *testing.T) {
	verboseOK := makeVerboseGoTest(25)

	// 1. Non-zero exit code.
	if _, ok := CollapsePassingTestOutput("go test -v ./...", 1, verboseOK, "", "/tmp/log"); ok {
		t.Error("non-zero exit code must never collapse")
	}

	// 2. Exit 0 but stdout contains a failure line (e.g. swallowed subshell failure).
	withFail := verboseOK + "--- FAIL: TestBroken (0.01s)\n"
	if _, ok := CollapsePassingTestOutput("go test -v ./...", 0, withFail, "", "/tmp/log"); ok {
		t.Error("output containing --- FAIL: must never collapse")
	}

	// 3. Exit 0 but stderr contains DATA RACE or panic.
	if _, ok := CollapsePassingTestOutput("go test -v ./...", 0, verboseOK, "WARNING: DATA RACE\n", "/tmp/log"); ok {
		t.Error("stderr containing DATA RACE must never collapse")
	}
	if _, ok := CollapsePassingTestOutput("go test -v ./...", 0, verboseOK, "panic: nil pointer\n", "/tmp/log"); ok {
		t.Error("stderr containing panic must never collapse")
	}

	// 4. Unrecognized command.
	if _, ok := CollapsePassingTestOutput("cat test.log", 0, verboseOK, "", "/tmp/log"); ok {
		t.Error("unrecognized command must never collapse")
	}

	// 5. Short output below collapse threshold.
	short := "ok  \tgithub.com/example/pkg\t0.10s\n"
	if _, ok := CollapsePassingTestOutput("go test ./...", 0, short, "", "/tmp/log"); ok {
		t.Error("short output should remain verbatim")
	}

	// 6. Long output with no recognizable pass summary.
	nonsense := strings.Repeat("just some log line without test results\n", 40)
	if _, ok := CollapsePassingTestOutput("go test ./...", 0, nonsense, "", "/tmp/log"); ok {
		t.Error("unparseable test output must not invent a pass count")
	}

	// 7. Compound commands mixing non-test output or masking exit codes must not collapse.
	for _, cmd := range []string{"go test ./... ; echo ok", "build_step && go test ./...", "go test ./... | cat"} {
		if _, ok := CollapsePassingTestOutput(cmd, 0, verboseOK, "", "/tmp/log"); ok {
			t.Errorf("compound/piped command %q must not collapse", cmd)
		}
	}
}
