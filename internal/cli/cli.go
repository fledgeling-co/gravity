// Package cli parses Gravity's gcloud-shaped command line (PRD §15.3):
// `gty GROUP COMMAND [POSITIONAL...] [--flag=value ...]`, boolean `--flag` /
// `--no-flag` (CLI-1), the global flags every command takes (CLI-2), and the
// `--format=NAME[ATTRIBUTES](PROJECTION)` spec (CLI-3). Help sections follow
// gcloud's man-page layout (CLI-7).
package cli

import (
	"fmt"
	"strings"
)

// Invocation is a parsed command line (CLI-1).
type Invocation struct {
	Group       string
	Command     string
	Positionals []string
	Flags       map[string]string // --flag=value
	Bools       map[string]bool   // --flag / --no-flag
}

// Parse parses args (without the program name) into an Invocation (CLI-1). A
// `--flag=value` sets a string flag; a bare `--flag` sets a bool true and
// `--no-flag` sets it false. The first two non-flag tokens are the group and
// command; the rest are positionals.
func Parse(args []string) (Invocation, error) {
	inv := Invocation{Flags: map[string]string{}, Bools: map[string]bool{}}
	for _, a := range args {
		switch {
		case strings.HasPrefix(a, "--no-"):
			inv.Bools[strings.TrimPrefix(a, "--no-")] = false
		case strings.HasPrefix(a, "--"):
			body := strings.TrimPrefix(a, "--")
			if i := strings.IndexByte(body, '='); i >= 0 {
				inv.Flags[body[:i]] = body[i+1:]
			} else {
				inv.Bools[body] = true
			}
		case strings.HasPrefix(a, "-"):
			return inv, fmt.Errorf("unknown short flag %q (gty uses --long flags)", a)
		default:
			switch {
			case inv.Group == "":
				inv.Group = a
			case inv.Command == "":
				inv.Command = a
			default:
				inv.Positionals = append(inv.Positionals, a)
			}
		}
	}
	return inv, nil
}

// GlobalFlags are the flags every command accepts (CLI-2).
var GlobalFlags = []string{"format", "quiet", "verbosity", "project", "location", "config"}

// IsGlobalFlag reports whether name is a global flag.
func IsGlobalFlag(name string) bool {
	for _, f := range GlobalFlags {
		if f == name {
			return true
		}
	}
	return false
}

// ValidFormats are the --format names (CLI-3).
var ValidFormats = map[string]bool{"json": true, "yaml": true, "table": true, "value": true, "csv": true, "none": true}

// Format is a parsed --format spec (CLI-3).
type Format struct {
	Name       string
	Attributes string // the [ ... ] part
	Projection string // the ( ... ) part
}

// ParseFormat parses NAME[ATTRIBUTES](PROJECTION) (CLI-3).
func ParseFormat(s string) (Format, error) {
	f := Format{}
	rest := s
	// projection: trailing ( ... )
	if i := strings.IndexByte(rest, '('); i >= 0 {
		if !strings.HasSuffix(rest, ")") {
			return f, fmt.Errorf("malformed projection in %q", s)
		}
		f.Projection = rest[i+1 : len(rest)-1]
		rest = rest[:i]
	}
	// attributes: [ ... ]
	if i := strings.IndexByte(rest, '['); i >= 0 {
		if !strings.HasSuffix(rest, "]") {
			return f, fmt.Errorf("malformed attributes in %q", s)
		}
		f.Attributes = rest[i+1 : len(rest)-1]
		rest = rest[:i]
	}
	f.Name = rest
	if !ValidFormats[f.Name] {
		return f, fmt.Errorf("unknown format %q", f.Name)
	}
	return f, nil
}

// HelpSections are the man-page sections gty help prints (CLI-7).
var HelpSections = []string{"NAME", "SYNOPSIS", "DESCRIPTION", "FLAGS", "GLOBAL FLAGS", "EXAMPLES"}
