// Command perfgate judges the live §19 readings taken by scripts/perf-check.sh
// against the budgets in internal/perf (PERF-9), so the script and the Go budget
// table can never drift. It reads `<metric>=<value>` lines on stdin, prints one
// verdict per CI metric, and exits 1 if any reading exceeds its budget plus the
// 10% regression tolerance, or 2 if the input is malformed or incomplete.
package main

import (
	"fmt"
	"io"
	"os"

	"github.com/fledgeling-co/gravity/internal/perf"
)

func main() {
	os.Exit(run(os.Stdin, os.Stdout, os.Stderr))
}

func run(in io.Reader, out, errOut io.Writer) int {
	measured, err := perf.ParseReadings(in)
	if err != nil {
		fmt.Fprintf(errOut, "perfgate: %v\n", err)
		return 2
	}
	verdicts, err := perf.Evaluate(measured)
	if err != nil {
		fmt.Fprintf(errOut, "perfgate: %v\n", err)
		return 2
	}
	failed := false
	for _, v := range verdicts {
		state := "ok"
		if !v.OK {
			state = "FAIL"
			failed = true
		}
		fmt.Fprintf(out, "%-6s %-24s %10.2f %-9s (budget %g %s, limit %.2f) %s\n",
			v.Gate, v.Metric, v.Measured, v.Unit, v.Budget, v.Unit, v.Limit, state)
	}
	if failed {
		fmt.Fprintln(out, "perfgate: FAILED — a §19 budget regressed beyond +10%")
		return 1
	}
	fmt.Fprintf(out, "perfgate: PASS (%v within budget +10%%)\n", perf.CIGates)
	return 0
}
