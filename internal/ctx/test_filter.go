package ctx

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Smart passing-test output collapsing (CTX-12).
//
// When a recognized test runner exits 0 with verbose passing output and zero
// failure/panic/error lines, CollapsePassingTestOutput replaces the verbose
// passing lines with a compact summary pointing at the saved full-log artifact
// while ALWAYS preserving warnings and stderr verbatim.

const (
	minCollapseLines = 12
	minCollapseBytes = 800
)

type testRunnerKind string

const (
	runnerUnknown testRunnerKind = ""
	runnerGo      testRunnerKind = "go test"
	runnerPytest  testRunnerKind = "pytest"
	runnerJest    testRunnerKind = "jest"
	runnerVitest  testRunnerKind = "vitest"
	runnerCargo   testRunnerKind = "cargo test"
	runnerPNPM    testRunnerKind = "pnpm test"
	runnerNPM     testRunnerKind = "npm test"
)

var (
	ansiColorRe = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)

	// Failure / panic / race / fatal patterns that ALWAYS inhibit collapsing.
	// Case-sensitive markers prevent false positives on harmless lowercase log
	// prose (e.g. "fail fast enabled") while catching all real test failures.
	failureLineStrictRe = regexp.MustCompile(`(?:--- FAIL:|^FAIL(?:\t|\s+\S|$)|^FAILURES\b|test result:\s*FAILED|^\s*[×✗]\s|DATA RACE|npm ERR!|ELIFECYCLE)`)
	failureLineInsensRe = regexp.MustCompile(`(?i)(?:panic:|fatal error:|\[build failed\]|\[setup failed\]|AssertionError\b|Traceback \(most recent call last\)|error\[E\d+\]|Test failed\b)`)
	failedCountRe       = regexp.MustCompile(`(?i)\b([1-9]\d*)\s+failed\b`)

	// Warning lines preserved verbatim alongside the summary.
	warningLineRe = regexp.MustCompile(`(?i)(?:^|\s)(?:warning:|deprecationwarning:|pytestwarning:|warn\b)`)

	// Runner-specific passing parsers.
	goPassTestRe   = regexp.MustCompile(`^\s*--- PASS:\s+\S+`)
	goSkipTestRe   = regexp.MustCompile(`^\s*--- SKIP:\s+\S+`)
	goPkgOKRe      = regexp.MustCompile(`^ok\s+\S+\s+(?:([0-9.]+)s|\(cached\))`)
	pytestSumRe    = regexp.MustCompile(`(?i)(\d+)\s+passed(?:,\s*(\d+)\s+skipped)?.*?\bin\s+([0-9.]+s)`)
	pytestSimpleRe = regexp.MustCompile(`(?i)(\d+)\s+passed\b`)
	jestTestsRe    = regexp.MustCompile(`(?i)Tests:\s+(?:(\d+)\s+skipped,\s*)?(\d+)\s+passed`)
	jestTimeRe     = regexp.MustCompile(`(?i)Time:\s+([0-9.]+\s*m?s)`)
	vitestTestsRe  = regexp.MustCompile(`(?i)Tests\s+(\d+)\s+passed(?:\s+\|\s+(\d+)\s+skipped)?`)
	vitestDurRe    = regexp.MustCompile(`(?i)Duration\s+([0-9.]+\s*m?s)`)
	cargoSumRe     = regexp.MustCompile(`test result:\s+ok\.\s+(\d+)\s+passed;\s+(\d+)\s+failed;\s+(\d+)\s+ignored;.*?finished in\s+([0-9.]+s)`)
	mochaPassRe    = regexp.MustCompile(`(?i)(\d+)\s+passing\s*\(([^)]+)\)`)
	nodeTestPassRe = regexp.MustCompile(`(?i)^(?:#\s*)?pass\s+(\d+)\s*$`)
	nodeTestDurRe  = regexp.MustCompile(`(?i)^(?:#\s*)?duration_ms\s+([0-9.]+)\s*$`)
)

// CollapsePassingTestOutput collapses verbose passing output from recognized
// test runners (`go test`, `pytest`, `jest`, `vitest`, `cargo test`,
// `pnpm test`, `npm test`) into a compact summary with an artifact pointer
// (CTX-12).
//
// It returns (summary, true) ONLY when:
//   - exitCode == 0
//   - cmd invokes a recognized test runner
//   - stdout is verbose enough to warrant collapsing
//   - neither stdout nor stderr contains failure/panic/race/error markers
//   - a positive pass count (or passing package count for go test) was parsed
//
// Warnings from stdout and any non-empty stderr are ALWAYS preserved verbatim.
func CollapsePassingTestOutput(cmd string, exitCode int, stdout, stderr, artifactPath string) (string, bool) {
	if exitCode != 0 {
		return "", false
	}
	runner := detectTestRunner(cmd)
	if runner == runnerUnknown {
		return "", false
	}

	plainOut := stripANSISeqs(stdout)
	plainErr := stripANSISeqs(stderr)
	outLines := strings.Split(strings.ReplaceAll(plainOut, "\r\n", "\n"), "\n")

	if len(plainOut) < minCollapseBytes && len(outLines) < minCollapseLines {
		return "", false
	}

	// Safety gate: never collapse if ANY failure, panic, race, or non-zero failed
	// count appears anywhere in stdout or stderr.
	if hasFailureSignal(plainOut) || hasFailureSignal(plainErr) {
		return "", false
	}

	passed, skipped, dur, unit, ok := parsePassingSummary(runner, outLines)
	if !ok || passed <= 0 {
		return "", false
	}

	warnings := collectWarnings(outLines)

	var b strings.Builder
	if unit == "" {
		unit = "passed"
	}
	fmt.Fprintf(&b, "✓ %d %s", passed, unit)
	if skipped > 0 {
		fmt.Fprintf(&b, " (%d skipped)", skipped)
	}
	if dur != "" {
		fmt.Fprintf(&b, " in %s", dur)
	}
	if strings.TrimSpace(artifactPath) != "" {
		fmt.Fprintf(&b, " — full log: %s", strings.TrimSpace(artifactPath))
	}

	if len(warnings) > 0 {
		b.WriteString("\nwarnings:\n")
		for _, w := range warnings {
			b.WriteString(w)
			b.WriteByte('\n')
		}
	}
	if trimmedErr := strings.TrimRight(stderr, "\n"); trimmedErr != "" {
		if len(warnings) == 0 {
			b.WriteByte('\n')
		}
		b.WriteString("stderr:\n")
		b.WriteString(trimmedErr)
	}

	return strings.TrimRight(b.String(), "\n"), true
}

func detectTestRunner(cmd string) testRunnerKind {
	// Refuse compound commands that could mix non-test output or mask exit codes
	// (pipes, `;`, `||`, newlines, redirections, command substitutions).
	if strings.ContainsAny(cmd, ";|\n><`") || strings.Contains(cmd, "$(") {
		return runnerUnknown
	}
	// Only allow `&&` when every preceding segment is a benign `cd <dir>`.
	parts := strings.Split(cmd, "&&")
	for i := 0; i < len(parts)-1; i++ {
		f := strings.Fields(parts[i])
		if len(f) != 2 || f[0] != "cd" {
			return runnerUnknown
		}
	}
	seg := parts[len(parts)-1]
	tokens := strings.Fields(seg)
	// Strip leading VAR=val env assignments.
	for len(tokens) > 0 && strings.Contains(tokens[0], "=") && !strings.HasPrefix(tokens[0], "-") {
		tokens = tokens[1:]
	}
	if len(tokens) == 0 {
		return runnerUnknown
	}

	base := baseToken(tokens[0])
	rest := tokens[1:]

	switch base {
	case "go":
		if len(rest) > 0 && rest[0] == "test" {
			return runnerGo
		}
	case "pytest", "py.test":
		return runnerPytest
	case "python", "python3":
		if len(rest) >= 2 && rest[0] == "-m" && rest[1] == "pytest" {
			return runnerPytest
		}
	case "uv", "poetry":
		if len(rest) >= 2 && rest[0] == "run" && baseToken(rest[1]) == "pytest" {
			return runnerPytest
		}
	case "jest":
		return runnerJest
	case "vitest":
		return runnerVitest
	case "cargo":
		if len(rest) > 0 && rest[0] == "test" {
			return runnerCargo
		}
	case "npx":
		for _, a := range rest {
			if strings.HasPrefix(a, "-") {
				continue
			}
			switch baseToken(a) {
			case "jest":
				return runnerJest
			case "vitest":
				return runnerVitest
			}
			break
		}
	case "pnpm":
		return matchJSPackageTest(rest, runnerPNPM)
	case "npm":
		return matchJSPackageTest(rest, runnerNPM)
	}
	return runnerUnknown
}

func matchJSPackageTest(rest []string, fallback testRunnerKind) testRunnerKind {
	for i := 0; i < len(rest); i++ {
		tok := rest[i]
		if strings.HasPrefix(tok, "-") {
			// Skip flag value for flags like --filter pkg or -C dir.
			if (tok == "--filter" || tok == "-F" || tok == "-C" || tok == "--dir" || tok == "--prefix") && i+1 < len(rest) {
				i++
			}
			continue
		}
		switch tok {
		case "test", "t":
			return fallback
		case "jest":
			return runnerJest
		case "vitest":
			return runnerVitest
		case "run":
			if i+1 < len(rest) && (rest[i+1] == "test" || strings.HasPrefix(rest[i+1], "test:")) {
				return fallback
			}
		}
		return runnerUnknown
	}
	return runnerUnknown
}

func baseToken(tok string) string {
	if i := strings.LastIndexByte(tok, '/'); i >= 0 {
		return tok[i+1:]
	}
	return tok
}

func stripANSISeqs(s string) string {
	if !strings.ContainsRune(s, 0x1b) {
		return s
	}
	return ansiColorRe.ReplaceAllString(s, "")
}

func hasFailureSignal(text string) bool {
	for _, raw := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if failureLineStrictRe.MatchString(line) || failureLineInsensRe.MatchString(line) {
			return true
		}
		if m := failedCountRe.FindStringSubmatch(line); len(m) > 1 {
			return true
		}
	}
	return false
}

func collectWarnings(lines []string) []string {
	var warnings []string
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if warningLineRe.MatchString(line) {
			warnings = append(warnings, line)
		}
	}
	return warnings
}

func parsePassingSummary(runner testRunnerKind, lines []string) (passed, skipped int, dur, unit string, ok bool) {
	switch runner {
	case runnerGo:
		return parseGoTest(lines)
	case runnerPytest:
		return parsePytest(lines)
	case runnerJest:
		return parseJest(lines)
	case runnerVitest:
		return parseVitest(lines)
	case runnerCargo:
		return parseCargoTest(lines)
	case runnerPNPM, runnerNPM:
		// pnpm/npm test commonly delegates to vitest, jest, mocha, or node:test.
		if p, s, d, u, ok := parseVitest(lines); ok {
			return p, s, d, u, true
		}
		if p, s, d, u, ok := parseJest(lines); ok {
			return p, s, d, u, true
		}
		return parseGenericJS(lines)
	default:
		return 0, 0, "", "", false
	}
}

func parseGoTest(lines []string) (passed, skipped int, dur, unit string, ok bool) {
	var testPass, testSkip, pkgOK int
	var totalSec float64
	hasDur := false
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if goPassTestRe.MatchString(line) {
			testPass++
			continue
		}
		if goSkipTestRe.MatchString(line) {
			testSkip++
			continue
		}
		if m := goPkgOKRe.FindStringSubmatch(line); m != nil {
			pkgOK++
			if m[1] != "" {
				if sec, err := strconv.ParseFloat(m[1], 64); err == nil {
					totalSec += sec
					hasDur = true
				}
			}
		}
	}
	if hasDur {
		dur = fmt.Sprintf("%.2fs", totalSec)
	}
	if testPass > 0 {
		return testPass, testSkip, dur, "passed", true
	}
	if pkgOK > 0 {
		return pkgOK, testSkip, dur, "packages passed", true
	}
	return 0, 0, "", "", false
}

func parsePytest(lines []string) (passed, skipped int, dur, unit string, ok bool) {
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if m := pytestSumRe.FindStringSubmatch(line); m != nil {
			p, _ := strconv.Atoi(m[1])
			s := 0
			if m[2] != "" {
				s, _ = strconv.Atoi(m[2])
			}
			return p, s, m[3], "passed", p > 0
		}
		if m := pytestSimpleRe.FindStringSubmatch(line); m != nil {
			p, _ := strconv.Atoi(m[1])
			if p > 0 {
				return p, 0, "", "passed", true
			}
		}
	}
	return 0, 0, "", "", false
}

func parseJest(lines []string) (passed, skipped int, dur, unit string, ok bool) {
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if dur == "" {
			if m := jestTimeRe.FindStringSubmatch(line); m != nil {
				dur = strings.ReplaceAll(m[1], " ", "")
			}
		}
		if passed == 0 {
			if m := jestTestsRe.FindStringSubmatch(line); m != nil {
				if m[1] != "" {
					skipped, _ = strconv.Atoi(m[1])
				}
				passed, _ = strconv.Atoi(m[2])
			}
		}
	}
	return passed, skipped, dur, "passed", passed > 0
}

func parseVitest(lines []string) (passed, skipped int, dur, unit string, ok bool) {
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if dur == "" {
			if m := vitestDurRe.FindStringSubmatch(line); m != nil {
				dur = strings.ReplaceAll(m[1], " ", "")
			}
		}
		if passed == 0 {
			if m := vitestTestsRe.FindStringSubmatch(line); m != nil {
				passed, _ = strconv.Atoi(m[1])
				if m[2] != "" {
					skipped, _ = strconv.Atoi(m[2])
				}
			}
		}
	}
	return passed, skipped, dur, "passed", passed > 0
}

func parseCargoTest(lines []string) (passed, skipped int, dur, unit string, ok bool) {
	var totalPass, totalSkip int
	var totalSec float64
	matched := false
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if m := cargoSumRe.FindStringSubmatch(line); m != nil {
			p, _ := strconv.Atoi(m[1])
			f, _ := strconv.Atoi(m[2])
			ign, _ := strconv.Atoi(m[3])
			if f > 0 {
				return 0, 0, "", "", false
			}
			totalPass += p
			totalSkip += ign
			if sec, err := strconv.ParseFloat(strings.TrimSuffix(m[4], "s"), 64); err == nil {
				totalSec += sec
			}
			matched = true
		}
	}
	if !matched || totalPass <= 0 {
		return 0, 0, "", "", false
	}
	return totalPass, totalSkip, fmt.Sprintf("%.2fs", totalSec), "passed", true
}

func parseGenericJS(lines []string) (passed, skipped int, dur, unit string, ok bool) {
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if m := mochaPassRe.FindStringSubmatch(line); m != nil {
			p, _ := strconv.Atoi(m[1])
			if p > 0 {
				return p, 0, strings.TrimSpace(m[2]), "passed", true
			}
		}
		if dur == "" {
			if m := nodeTestDurRe.FindStringSubmatch(line); m != nil {
				if ms, err := strconv.ParseFloat(m[1], 64); err == nil {
					dur = fmt.Sprintf("%.2fs", ms/1000.0)
				}
			}
		}
		if passed == 0 {
			if m := nodeTestPassRe.FindStringSubmatch(line); m != nil {
				passed, _ = strconv.Atoi(m[1])
			}
		}
	}
	return passed, 0, dur, "passed", passed > 0
}
