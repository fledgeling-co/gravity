package edit

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fledgeling-co/gravity/internal/errs"
	"github.com/fledgeling-co/gravity/internal/workspace"
)

// EDIT-5: the line-ranged replace_file_content dialect.
func TestApplyLineEdits(t *testing.T) {
	src := "a\nb\nc\nd\n"
	out, err := ApplyLineEdits(src, []LineEdit{
		{StartLine: 2, EndLine: 3, TargetContent: "b\nc", ReplacementContent: "B"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if out != "a\nB\nd\n" {
		t.Errorf("got %q", out)
	}
}

func TestApplyLineEditsStale(t *testing.T) {
	_, err := ApplyLineEdits("a\nb\nc\n", []LineEdit{
		{StartLine: 2, EndLine: 2, TargetContent: "WRONG", ReplacementContent: "x"},
	})
	if err == nil {
		t.Fatal("stale TargetContent should fail")
	}
}

func TestApplyLineEditsBounds(t *testing.T) {
	if _, err := ApplyLineEdits("a\n", []LineEdit{{StartLine: 5, EndLine: 5}}); err == nil {
		t.Fatal("out-of-range line should fail")
	}
}

func TestApplyLineEditsMultipleBottomUp(t *testing.T) {
	src := "1\n2\n3\n4\n5\n"
	out, err := ApplyLineEdits(src, []LineEdit{
		{StartLine: 1, EndLine: 1, ReplacementContent: "one\nuno"},
		{StartLine: 5, EndLine: 5, ReplacementContent: "five"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if out != "one\nuno\n2\n3\n4\nfive\n" {
		t.Errorf("got %q", out)
	}
}

// b5-005: overlapping line edit ranges must be rejected without panic or corruption.
func TestApplyLineEditsRejectsOverlappingRanges(t *testing.T) {
	src := "1\n2\n3\n4\n5\n6\n"
	cases := [][]LineEdit{
		// Previously panicked with slice bounds out of range [5:3].
		{
			{StartLine: 2, EndLine: 5, ReplacementContent: "x"},
			{StartLine: 4, EndLine: 6, ReplacementContent: ""},
		},
		// Touching at a shared boundary line (line 3).
		{
			{StartLine: 1, EndLine: 3, ReplacementContent: "a"},
			{StartLine: 3, EndLine: 5, ReplacementContent: "b"},
		},
		// Identical start line.
		{
			{StartLine: 2, EndLine: 2, ReplacementContent: "a"},
			{StartLine: 2, EndLine: 4, ReplacementContent: "b"},
		},
	}
	for i, edits := range cases {
		_, err := ApplyLineEdits(src, edits)
		var ge *errs.Error
		if !errors.As(err, &ge) || ge.Reason != errs.ReasonEditTargetNotUnique {
			t.Errorf("case %d: got err=%v, want ReasonEditTargetNotUnique", i, err)
		}
	}
}

func TestDialectValid(t *testing.T) {
	if !DialectEdit.Valid() || !DialectReplaceFileContent.Valid() || Dialect("x").Valid() {
		t.Error("dialect validity wrong")
	}
}

// EDIT-6: the repair ladder.
func TestRepairExact(t *testing.T) {
	out, rungs, err := ApplyEditsRepair("foo bar baz", []Edit{{Target: "bar", Replacement: "QUX"}})
	if err != nil || out != "foo QUX baz" || rungs[0] != RepairExact {
		t.Fatalf("out=%q rungs=%v err=%v", out, rungs, err)
	}
}

func TestRepairNormalized(t *testing.T) {
	// target has different indentation and a trailing space vs the file
	content := "func x() {\n\treturn 1\n}\n"
	target := "  return 1" // wrong indent, no tab
	out, rungs, err := ApplyEditsRepair(content, []Edit{{Target: target, Replacement: "\treturn 2"}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "return 2") || rungs[0] != RepairNormalized {
		t.Fatalf("out=%q rungs=%v", out, rungs)
	}
}

func TestRepairAmbiguousFails(t *testing.T) {
	_, _, err := ApplyEditsRepair("x x x", []Edit{{Target: "x", Replacement: "y"}})
	if err == nil {
		t.Fatal("ambiguous target should fail without AllowMultiple")
	}
}

func TestRepairAnchored(t *testing.T) {
	content := "START\nmiddle drifted\nEND\n"
	target := "START\nmiddle ORIGINAL\nEND"
	out, rungs, err := ApplyEditsRepair(content, []Edit{{Target: target, Replacement: "REPLACED"}})
	if err != nil {
		t.Fatal(err)
	}
	if out != "REPLACED\n" || rungs[0] != RepairAnchored {
		t.Fatalf("out=%q rungs=%v", out, rungs)
	}
}

// EDIT-7: the syntax gate reports a newly-broken parse and spares an
// already-broken file.
func TestSyntaxGateNewlyBroken(t *testing.T) {
	before := []byte("package p\nfunc F() int { return 1 }\n")
	after := []byte("package p\nfunc F() int { return 1 \n") // missing brace
	r := CheckSyntax("x.go", before, after)
	if !r.Checked || !r.NewlyBroken || r.Line == 0 {
		t.Fatalf("expected newly-broken with a location, got %+v", r)
	}
}

func TestSyntaxGateAlreadyBroken(t *testing.T) {
	before := []byte("package p\nfunc F( {\n") // already broken
	after := []byte("package p\nfunc G( {\n")  // still broken
	r := CheckSyntax("x.go", before, after)
	if r.NewlyBroken {
		t.Error("an already-broken file must not be blamed on the edit")
	}
}

func TestSyntaxGateUnknownLang(t *testing.T) {
	r := CheckSyntax("x.txt", []byte("a"), []byte("b"))
	if r.Checked {
		t.Error("unknown language should be unchecked")
	}
}

func TestSyntaxGateJSON(t *testing.T) {
	r := CheckSyntax("c.json", []byte(`{"a":1}`), []byte(`{"a":1`))
	if !r.NewlyBroken {
		t.Error("broken JSON should be caught")
	}
}

// EDIT-9: auto-revert leaves the file untouched when an edit breaks syntax.
func TestAutoRevertOnSyntaxError(t *testing.T) {
	dir := t.TempDir()
	ws, err := workspace.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "m.go")
	orig := "package p\nfunc F() int { return 1 }\n"
	os.WriteFile(p, []byte(orig), 0o644)

	eng := NewEngine(ws, nil)
	eng.AutoRevertOnSyntaxError = true
	if _, err := eng.Read("m.go"); err != nil {
		t.Fatal(err)
	}
	res, err := eng.ApplyGated("m.go", []Edit{{Target: "return 1 }", Replacement: "return 1"}})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Syntax.NewlyBroken || !res.Reverted {
		t.Fatalf("expected a reverted syntax break, got %+v", res)
	}
	got, _ := os.ReadFile(p)
	if string(got) != orig {
		t.Errorf("file should be unchanged after revert, got %q", got)
	}
}

func TestApplyGatedWritesWhenClean(t *testing.T) {
	dir := t.TempDir()
	ws, _ := workspace.New(dir)
	p := filepath.Join(dir, "m.go")
	os.WriteFile(p, []byte("package p\nvar X = 1\n"), 0o644)
	eng := NewEngine(ws, nil)
	eng.Read("m.go")
	res, err := eng.ApplyGated("m.go", []Edit{{Target: "X = 1", Replacement: "X = 2"}})
	if err != nil || res.Syntax.NewlyBroken || res.Reverted {
		t.Fatalf("clean edit should apply: %+v err=%v", res, err)
	}
	got, _ := os.ReadFile(p)
	if string(got) != "package p\nvar X = 2\n" {
		t.Errorf("got %q", got)
	}
}
