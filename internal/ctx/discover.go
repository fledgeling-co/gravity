package ctx

import (
	"os"
	"path/filepath"
	"strings"
)

// Instruction-file discovery (CTX-7, §6 section 9). Gravity reads the same
// instruction files the other CLIs honour — GEMINI.md, CLAUDE.md and AGENTS.md —
// at two scopes: global (the user's config dirs) and project (the workspace,
// walking up from the working directory to the repo root). Project takes
// precedence over global (AssembleInstructions orders them last). The content
// goes into the first user turn, never the system instruction, so the cached
// prefix stays stable (CTX-1).

// InstructionFileNames are the instruction files Gravity reads, in the order a
// directory is checked; the first one present in a directory is used.
var InstructionFileNames = []string{"GEMINI.md", "AGENTS.md", "CLAUDE.md"}

// DiscoverInstructions reads the global and project instruction content for a
// workspace. home is the user's home dir; configDir is Gravity's config dir; cwd
// is where the run started. It returns the assembled global and project strings,
// each the concatenation of the files found at that scope.
func DiscoverInstructions(home, configDir, cwd string) (global, project string) {
	// Global scope: Gravity's config dir, ~/.gemini, and the home dir itself.
	globalDirs := []string{configDir, filepath.Join(home, ".gemini"), filepath.Join(home, ".config", "gravity"), home}
	global = readFirstInEach(dedupe(globalDirs))

	// Project scope: every directory from the repo root down to cwd, so a nested
	// package's file layers over the repo's. Files nearer cwd come last (highest
	// precedence within the project scope).
	project = readUpTree(cwd)
	return global, project
}

// readFirstInEach reads the first present instruction file in each dir and joins
// them, so a global GEMINI.md and a ~/.gemini one both contribute once.
func readFirstInEach(dirs []string) string {
	var parts []string
	seen := map[string]bool{}
	for _, d := range dirs {
		for _, name := range InstructionFileNames {
			p := filepath.Join(d, name)
			abs, _ := filepath.Abs(p)
			if seen[abs] {
				continue
			}
			if data, err := os.ReadFile(p); err == nil && strings.TrimSpace(string(data)) != "" {
				seen[abs] = true
				parts = append(parts, strings.TrimSpace(string(data)))
				break // one file per directory
			}
		}
	}
	return strings.Join(parts, "\n\n")
}

// readUpTree collects instruction files from the repo root down to cwd, root
// first so deeper (more specific) files take precedence by appearing later.
func readUpTree(cwd string) string {
	abs, err := filepath.Abs(cwd)
	if err != nil {
		return ""
	}
	// collect the chain of dirs from abs up to the filesystem/repo root
	var chain []string
	d := abs
	for {
		chain = append(chain, d)
		parent := filepath.Dir(d)
		if parent == d {
			break
		}
		// stop at the repo root (a .git directory marks it)
		if _, err := os.Stat(filepath.Join(d, ".git")); err == nil {
			break
		}
		d = parent
	}
	// reverse so root is first, cwd last
	var parts []string
	seen := map[string]bool{}
	for i := len(chain) - 1; i >= 0; i-- {
		for _, name := range InstructionFileNames {
			p := filepath.Join(chain[i], name)
			if seen[p] {
				continue
			}
			if data, err := os.ReadFile(p); err == nil && strings.TrimSpace(string(data)) != "" {
				seen[p] = true
				parts = append(parts, strings.TrimSpace(string(data)))
				break
			}
		}
	}
	return strings.Join(parts, "\n\n")
}

func dedupe(ss []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range ss {
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}
