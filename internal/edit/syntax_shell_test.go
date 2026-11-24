package edit

import "testing"

func TestShellChecker(t *testing.T) {
	c := shellChecker{}
	if ok, _, _, _ := c.Check([]byte("echo hi\nfor x in 1 2; do echo $x; done\n")); !ok {
		t.Error("a valid shell script should parse")
	}
	ok, line, _, msg := c.Check([]byte("echo hi\nif [ -z \"$x\" ; then echo y\n")) // missing ] and fi
	if ok {
		t.Error("a broken shell script should not parse")
	}
	if line < 1 || msg == "" {
		t.Errorf("a parse error should carry a line and message, got line=%d msg=%q", line, msg)
	}
}

// EDIT-7: the gate now covers shell via the in-process mvdan.cc/sh parser.
func TestCheckSyntaxShell(t *testing.T) {
	good := []byte("echo ok\n")
	bad := []byte("if [ -z \"$x\" ; then echo y\n")
	r := CheckSyntax("deploy.sh", good, bad)
	if !r.Checked || !r.NewlyBroken {
		t.Errorf("a newly-broken shell edit should be flagged: %+v", r)
	}
	if r2 := CheckSyntax("deploy.sh", good, good); !r2.Checked || r2.NewlyBroken {
		t.Errorf("an unbroken shell edit should pass: %+v", r2)
	}
}
