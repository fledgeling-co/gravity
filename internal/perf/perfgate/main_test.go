package main

import (
	"bytes"
	"strings"
	"testing"
)

const passing = `perf1_version_median_ms=7.2
perf1_version_rss_mib=14.1
perf2_first_frame_ms=44.0
perf3_idle_rss_mib=20.3
perf3_idle_processes=1
perf7_binary_mib=14.0
`

func TestRunPass(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run(strings.NewReader(passing), &out, &errOut); code != 0 {
		t.Fatalf("exit = %d, out=%s err=%s", code, out.String(), errOut.String())
	}
	for _, g := range []string{"PERF-1", "PERF-2", "PERF-3", "PERF-7", "perfgate: PASS"} {
		if !strings.Contains(out.String(), g) {
			t.Errorf("output missing %q:\n%s", g, out.String())
		}
	}
}

func TestRunRegressionFails(t *testing.T) {
	in := strings.Replace(passing, "perf2_first_frame_ms=44.0", "perf2_first_frame_ms=111", 1)
	var out, errOut bytes.Buffer
	if code := run(strings.NewReader(in), &out, &errOut); code != 1 {
		t.Fatalf("exit = %d, want 1; out=%s", code, out.String())
	}
	if !strings.Contains(out.String(), "FAIL") {
		t.Errorf("output should mark the failing gate:\n%s", out.String())
	}
}

func TestRunIncompleteInputIsUsageError(t *testing.T) {
	in := strings.Replace(passing, "perf7_binary_mib=14.0\n", "", 1)
	var out, errOut bytes.Buffer
	if code := run(strings.NewReader(in), &out, &errOut); code != 2 {
		t.Fatalf("exit = %d, want 2", code)
	}
	if !strings.Contains(errOut.String(), "perf7_binary_mib") {
		t.Errorf("stderr should name the missing metric: %s", errOut.String())
	}
	if code := run(strings.NewReader("garbage\n"), &out, &errOut); code != 2 {
		t.Fatalf("malformed exit = %d, want 2", code)
	}
}
