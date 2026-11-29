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

// WS-6 / b1-016: Rehydrate must preserve multi-line dotenv secrets intact even
// when lines are inserted or deleted above them, when continuation lines
// contain '=', or when export/unparsed lines shift.
func TestRehydrateShiftedMultiLineSecrets(t *testing.T) {
	real := strings.Join([]string{
		`# header`,
		`API_KEY=real_api_key_value`,
		`export PRIVATE_KEY="-----BEGIN KEY-----`,
		`API_KEY=inside_cert_body_not_a_key`,
		`line3_secret_body`,
		`-----END KEY-----"`,
		`UNPARSED_RAW_SECRET_LINE`,
		`PORT=3000`,
	}, "\n")

	red := RedactSecretFileContent(real)
	// Insert two lines above the multi-line secret and change PORT=3000 -> PORT=4000.
	edited := "# added line 1\nNEW_VAR=hello\n" + strings.Replace(red, "PORT=3000", "PORT=4000", 1)
	got := Rehydrate(edited, real)

	want := strings.Join([]string{
		`# added line 1`,
		`NEW_VAR=hello`,
		`# header`,
		`API_KEY=real_api_key_value`,
		`export PRIVATE_KEY="-----BEGIN KEY-----`,
		`API_KEY=inside_cert_body_not_a_key`,
		`line3_secret_body`,
		`-----END KEY-----"`,
		`UNPARSED_RAW_SECRET_LINE`,
		`PORT=4000`,
	}, "\n")
	if got != want {
		t.Fatalf("Rehydrate after line insertion corrupted file:\ngot:\n%s\n\nwant:\n%s", got, want)
	}

	// Delete the header line above the multi-line secret (shift upward) and replace API_KEY with a new literal.
	redLines := strings.Split(red, "\n")
	// Drop `# header` (line 0) and change API_KEY line (line 1) to a new value.
	shiftedUp := strings.Join(append([]string{"API_KEY=new_literal_val"}, redLines[2:]...), "\n")
	gotUp := Rehydrate(shiftedUp, real)
	wantUp := strings.Join([]string{
		`API_KEY=new_literal_val`,
		`export PRIVATE_KEY="-----BEGIN KEY-----`,
		`API_KEY=inside_cert_body_not_a_key`,
		`line3_secret_body`,
		`-----END KEY-----"`,
		`UNPARSED_RAW_SECRET_LINE`,
		`PORT=3000`,
	}, "\n")
	if gotUp != wantUp {
		t.Fatalf("Rehydrate after upward shift corrupted file:\ngot:\n%s\n\nwant:\n%s", gotUp, wantUp)
	}
}
