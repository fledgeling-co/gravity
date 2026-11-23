package workspace

import (
	"path/filepath"
	"strings"
)

// Ignore matching for grep_search, find_by_name and list_dir (WS-1): .gitignore
// and .gravityignore patterns exclude paths by default, so node_modules, build
// output and vendored trees do not bury the signal. A --no-ignore escape is the
// caller's choice; this is the matcher.

type ignorePattern struct {
	raw      string
	negate   bool
	anchored bool // contains a slash → match the full path, else any component
	dirOnly  bool
}

// Ignorer holds parsed ignore patterns.
type Ignorer struct {
	patterns []ignorePattern
}

// NewIgnorer parses .gitignore-style lines (comments and blanks skipped).
func NewIgnorer(lines ...string) *Ignorer {
	ig := &Ignorer{}
	for _, l := range lines {
		l = strings.TrimRight(l, " \t")
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		p := ignorePattern{raw: l}
		if strings.HasPrefix(l, "!") {
			p.negate = true
			l = l[1:]
		}
		if strings.HasSuffix(l, "/") {
			p.dirOnly = true
			l = strings.TrimSuffix(l, "/")
		}
		hadLeadingSlash := strings.HasPrefix(l, "/")
		l = strings.TrimPrefix(l, "/")
		p.anchored = hadLeadingSlash || strings.Contains(l, "/")
		p.raw = l
		ig.patterns = append(ig.patterns, p)
	}
	return ig
}

// Match reports whether relPath (slash-separated, workspace-relative) is ignored
// (WS-1). Later patterns override earlier ones, so a negation can re-include.
func (ig *Ignorer) Match(relPath string, isDir bool) bool {
	relPath = filepath.ToSlash(relPath)
	ignored := false
	for _, p := range ig.patterns {
		if p.dirOnly && !isDir {
			continue
		}
		if p.matches(relPath) {
			ignored = !p.negate
		}
	}
	return ignored
}

func (p ignorePattern) matches(relPath string) bool {
	if p.anchored {
		ok, _ := filepath.Match(p.raw, relPath)
		return ok
	}
	// unanchored: match any path component
	for _, comp := range strings.Split(relPath, "/") {
		if ok, _ := filepath.Match(p.raw, comp); ok {
			return true
		}
	}
	return false
}
