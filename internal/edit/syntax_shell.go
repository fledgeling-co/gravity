package edit

import (
	"bytes"
	"errors"

	"mvdan.cc/sh/v3/syntax"
)

// shellChecker gates shell scripts (EDIT-7) using mvdan.cc/sh, which is already a
// direct dependency (the shell runner uses it), so this adds no dependency, runs
// in-process, and parses the script standalone without executing it — unlike
// shelling out to a compiler, which has side effects and conflates unresolved
// references with syntax errors.
type shellChecker struct{}

func (shellChecker) Langs() []string { return []string{".sh", ".bash"} }

func (shellChecker) Check(src []byte) (ok bool, line, col int, msg string) {
	_, err := syntax.NewParser().Parse(bytes.NewReader(src), "")
	if err == nil {
		return true, 0, 0, ""
	}
	var pe syntax.ParseError
	if errors.As(err, &pe) {
		return false, int(pe.Pos.Line()), int(pe.Pos.Col()), pe.Text
	}
	return false, 1, 1, err.Error()
}
