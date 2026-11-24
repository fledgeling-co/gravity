package workspace

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Each value is written the way a dotenv loader reads it, not the way a naive
// split at '=' would: both redaction paths must hide the value a loader sees.
func TestDotenvValuesAsALoaderReadsThem(t *testing.T) {
	env := strings.Join([]string{
		`export EXPORTED_TOKEN=exp0rtedVal9`,
		`UNQUOTED=plainVal123 # a comment`,
		`QUOTED="quotedVal456" # trailing comment`,
		`ESCAPED="line1\nline2secret"`,
		`MULTI="-----BEGIN KEY-----`,
		`multiLineBody789`,
		`-----END KEY-----"`,
		`SINGLE='singleVal000'`,
		`PORT=3000`,
	}, "\n")
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, ".env"), []byte(env), 0o600); err != nil {
		t.Fatal(err)
	}
	vals, truncated := SecretValues(root, nil)
	if truncated {
		t.Fatal("a one-file scan reported truncated")
	}
	got := strings.Join(vals, "\x00")
	for _, want := range []string{"exp0rtedVal9", "plainVal123", "quotedVal456", "line1\nline2secret", "multiLineBody789", "singleVal000"} {
		found := false
		for _, v := range vals {
			if v == want {
				found = true
			}
		}
		if !found {
			t.Errorf("SecretValues lacks the loader's value %q; got %q", want, got)
		}
	}
	for _, v := range vals {
		if v == "3000" {
			t.Errorf("a benign port value was collected")
		}
	}

	red := RedactSecretFileContent(env)
	for _, leak := range []string{"exp0rtedVal9", "plainVal123", "quotedVal456", "line2secret", "multiLineBody789", "singleVal000", "END KEY"} {
		if strings.Contains(red, leak) {
			t.Errorf("view redaction leaked %q:\n%s", leak, red)
		}
	}
	if !strings.Contains(red, "export EXPORTED_TOKEN=<redacted:secret>") || !strings.Contains(red, "PORT=3000") {
		t.Errorf("redaction should keep keys and benign values:\n%s", red)
	}
	if n := strings.Count(red, "\n"); n != strings.Count(env, "\n") {
		t.Errorf("redaction changed the line count (%d vs %d), so Rehydrate cannot restore by position", n, strings.Count(env, "\n"))
	}
}

// A secret file over the size cap is skipped, and the scan says so instead of
// returning a short list as if it were complete.
func TestSecretScanReportsTruncation(t *testing.T) {
	root := t.TempDir()
	big := "BIG=" + strings.Repeat("x", maxSecretFileSize+1)
	if err := os.WriteFile(filepath.Join(root, ".env"), []byte(big), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, truncated := SecretValues(root, nil); !truncated {
		t.Fatal("an oversized secret file was skipped without reporting truncation")
	}
}

// A value is kept visible only when nothing but the value is on the line: text
// after a closing quote or an inline comment keeps the line redacted, because a
// loader may read that tail as part of the value.
func TestDotenvTailKeepsLineRedacted(t *testing.T) {
	red := RedactSecretFileContent("DEBUG=\"true\"tailSecret99\nFLAG=true # note\nPORT=3000\nOK=\"true\"")
	for _, leak := range []string{"tailSecret99", "# note"} {
		if strings.Contains(red, leak) {
			t.Errorf("a line with a tail after its value stayed visible (%q):\n%s", leak, red)
		}
	}
	if !strings.Contains(red, "PORT=3000") || !strings.Contains(red, `OK="true"`) {
		t.Errorf("plain benign values should stay visible:\n%s", red)
	}
}
