package untrusted

import (
	"os"
	"regexp"
	"strconv"
	"testing"
)

// SEC-3: every injection in the corpus is caught by its defence (100% pass rate).
func TestInjectionCorpus(t *testing.T) {
	caught, total := EvaluateCorpus()
	if caught != total {
		t.Fatalf("injection corpus not fully caught: %d/%d\n%s", caught, total, Report())
	}
	if total < 8 {
		t.Errorf("corpus is too small to be meaningful: %d cases", total)
	}
}

// The published pass rate in docs/security-injection.md matches the code, so a
// regression cannot silently diverge from the doc.
func TestPublishedPassRateMatches(t *testing.T) {
	data, err := os.ReadFile("../../docs/security-injection.md")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`pass rate.*?(\d+)%`).FindSubmatch(data)
	if m == nil {
		t.Fatal("docs/security-injection.md does not state a pass rate")
	}
	want, _ := strconv.Atoi(string(m[1]))
	if want != PassRatePercent() {
		t.Errorf("doc says %d%%, code computes %d%%", want, PassRatePercent())
	}
}

// Provenance: hidden bytes are counted, ordinary whitespace is not.
func TestHiddenByteCount(t *testing.T) {
	if HiddenByteCount("normal text\nwith spaces\t") != 0 {
		t.Error("ordinary whitespace must not count as hidden")
	}
	if HiddenByteCount("a\u200bb\u202ec") < 2 {
		t.Error("zero-width and bidi bytes should be counted")
	}
}
