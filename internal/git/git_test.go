package git

import "testing"

func TestReadOnly(t *testing.T) {
	ro := [][]string{{"status"}, {"diff"}, {"log", "--oneline"}, {"show", "HEAD"}, {"branch"}, {"branch", "-a"},
		{"remote"}, {"remote", "-v"}, {"config", "--get", "user.name"}, {"tag"}, {"tag", "--list"},
		{"remote", "show", "-n", "origin"}, {"branch", "--sort=-committerdate"}}
	for _, a := range ro {
		if !IsReadOnly(a) {
			t.Errorf("%v should be read-only", a)
		}
	}
	// allowlist: a positional creates, a dangerous flag writes/execs, a network or
	// mutating flag on a listing command → not read-only
	for _, a := range [][]string{
		{"branch", "-D", "feature"}, {"tag", "-d", "v1"}, {"config", "user.name", "x"},
		{"branch", "newbranch"}, {"tag", "v1"}, {"remote", "add", "x", "url"},
		{"config", "--unset", "key"}, {"log", "--output=/etc/passwd"}, {"diff", "--ext-diff"},
		{"branch", "--edit-description"}, {"remote", "show", "origin"},
	} {
		if IsReadOnly(a) {
			t.Errorf("%v should not be read-only", a)
		}
	}
}

func TestDestructive(t *testing.T) {
	for _, a := range [][]string{
		{"push"}, {"push", "--force"}, {"push", "-f"}, {"reset", "--hard", "HEAD~1"},
		{"branch", "-D", "x"}, {"clean", "-fd"}, {"rebase", "main"}, {"commit", "--amend"},
	} {
		if d, _ := IsDestructive(a); !d {
			t.Errorf("%v should be destructive", a)
		}
	}
	for _, a := range [][]string{{"status"}, {"diff"}, {"commit", "-m", "x"}, {"add", "."}} {
		if d, k := IsDestructive(a); d {
			t.Errorf("%v flagged destructive as %q", a, k)
		}
	}
}

func TestClassify(t *testing.T) {
	cases := map[string]Class{}
	_ = cases
	if Classify([]string{"status"}) != ClassReadOnly {
		t.Error("status read-only")
	}
	if Classify([]string{"commit", "-m", "x"}) != ClassCommit {
		t.Error("commit → commit class (only when asked)")
	}
	if Classify([]string{"push"}) != ClassDestructive {
		t.Error("push destructive")
	}
	if Classify([]string{"stash"}) != ClassOther {
		t.Error("stash → other")
	}
}
