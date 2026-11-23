package strings

import "testing"

// COPY-4: the shipped catalogue passes its own lint.
func TestCatalogueClean(t *testing.T) {
	if fs := Lint(Catalogue); len(fs) != 0 {
		t.Fatalf("catalogue has violations: %+v", fs)
	}
}

// The lint catches each rule it claims to (proving it can fail).
func TestLintCatchesViolations(t *testing.T) {
	cases := []struct {
		e    Entry
		rule string
	}{
		{Entry{"a", Heading, "Welcome to Gravity."}, "COPY-1"}, // trailing full stop
		{Entry{"b", Button, "Start A New Session"}, "COPY-1"},  // Title Case
		{Entry{"c", Body, "All done!"}, "COPY-2"},              // exclamation
		{Entry{"d", Error, "Please try again"}, "COPY-2"},      // please in error
		{Entry{"e", Error, "Error: 422"}, "COPY-3"},            // leads with Error
		{Entry{"f", Error, "Something went wrong"}, "COPY-3"},  // vague
	}
	for _, c := range cases {
		fs := lintEntry(c.e)
		found := false
		for _, f := range fs {
			if f.Rule == c.rule {
				found = true
			}
		}
		if !found {
			t.Errorf("%q: expected %s, got %+v", c.e.Text, c.rule, fs)
		}
	}
}

func TestSentenceCaseAllowsProperNouns(t *testing.T) {
	if isTitleCase("Sign in with Google") {
		t.Error("a proper noun must not read as Title Case")
	}
	if isTitleCase("Import your agy login") {
		t.Error("sentence case misflagged")
	}
}
