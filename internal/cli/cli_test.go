package cli

import "testing"

// CLI-1: GROUP COMMAND positionals and flags.
func TestParse(t *testing.T) {
	inv, err := Parse([]string{"sessions", "list", "--format=json", "--quiet", "--no-color", "extra"})
	if err != nil {
		t.Fatal(err)
	}
	if inv.Group != "sessions" || inv.Command != "list" {
		t.Errorf("group/command = %s/%s", inv.Group, inv.Command)
	}
	if inv.Flags["format"] != "json" {
		t.Errorf("format flag = %q", inv.Flags["format"])
	}
	if !inv.Bools["quiet"] {
		t.Error("quiet should be true")
	}
	if inv.Bools["color"] != false {
		t.Error("--no-color should set color false")
	}
	if len(inv.Positionals) != 1 || inv.Positionals[0] != "extra" {
		t.Errorf("positionals = %v", inv.Positionals)
	}
	if _, ok := inv.Bools["color"]; !ok {
		t.Error("color should be present as a bool")
	}
}

func TestParseShortFlagRejected(t *testing.T) {
	if _, err := Parse([]string{"auth", "login", "-x"}); err == nil {
		t.Error("a short flag should be rejected")
	}
}

// CLI-2: global flags are recognised.
func TestGlobalFlags(t *testing.T) {
	for _, f := range []string{"format", "quiet", "verbosity", "project", "location", "config"} {
		if !IsGlobalFlag(f) {
			t.Errorf("%s should be a global flag", f)
		}
	}
	if IsGlobalFlag("nonsense") {
		t.Error("nonsense is not a global flag")
	}
}

// CLI-3: --format spec parsing.
func TestParseFormat(t *testing.T) {
	f, err := ParseFormat("table[box](id, started.date(), cost)")
	if err != nil {
		t.Fatal(err)
	}
	if f.Name != "table" || f.Attributes != "box" || f.Projection != "id, started.date(), cost" {
		t.Errorf("parsed format = %+v", f)
	}
	if _, err := ParseFormat("value(id)"); err != nil {
		t.Errorf("value(id) should parse: %v", err)
	}
	if _, err := ParseFormat("json"); err != nil {
		t.Errorf("json should parse: %v", err)
	}
	if _, err := ParseFormat("bogus"); err == nil {
		t.Error("an unknown format should error")
	}
}

// CLI-7: the help sections are the gcloud man-page layout.
func TestHelpSections(t *testing.T) {
	want := []string{"NAME", "SYNOPSIS", "DESCRIPTION", "FLAGS", "GLOBAL FLAGS", "EXAMPLES"}
	if len(HelpSections) != len(want) {
		t.Fatalf("help sections = %v", HelpSections)
	}
	for i := range want {
		if HelpSections[i] != want[i] {
			t.Errorf("section %d = %s, want %s", i, HelpSections[i], want[i])
		}
	}
}
