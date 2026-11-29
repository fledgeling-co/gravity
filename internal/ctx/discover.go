package ctx

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/fledgeling-co/gravity/internal/sandbox"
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
	global = readFirstInEach(dedupe(globalDirs), home)

	// Project scope: every directory from the repo root down to cwd, so a nested
	// package's file layers over the repo's. Files nearer cwd come last (highest
	// precedence within the project scope).
	project = readUpTree(cwd, home)
	return global, project
}

// instructionReadDenied reports whether real resolves into any SBX-3
// credential/keychain read-denied location under either the supplied home or
// the active OS home (checking both raw and symlink-resolved home paths so
// macOS /var -> /private/var aliases cannot bypass the prefix check).
func instructionReadDenied(real, home string) bool {
	checkHome := func(h string) bool {
		if h == "" {
			return false
		}
		if sandbox.ReadDenied(real, h) {
			return true
		}
		if rh, err := filepath.EvalSymlinks(h); err == nil && rh != "" && rh != h {
			if sandbox.ReadDenied(real, rh) {
				return true
			}
		}
		return false
	}
	if checkHome(home) {
		return true
	}
	if uh, err := os.UserHomeDir(); err == nil && uh != "" && uh != home {
		if checkHome(uh) {
			return true
		}
	}
	return false
}

// readSafeInstruction validates p with Lstat + EvalSymlinks, optionally
// enforces containment within containRoot, rejects SBX-3 read-denied targets
// and non-regular files (preventing FIFO hangs and device reads), and reads at
// most defaultMaxNestedInstructionBytes.
func readSafeInstruction(p, containRoot, home string, seen map[string]bool) (string, bool) {
	if _, err := os.Lstat(p); err != nil {
		return "", false
	}
	real, err := filepath.EvalSymlinks(p)
	if err != nil {
		return "", false
	}
	if seen[real] {
		return "", false
	}
	if containRoot != "" && !nestedWithinDir(containRoot, real) {
		return "", false
	}
	if instructionReadDenied(real, home) {
		return "", false
	}
	fi, err := os.Stat(real)
	if err != nil || !fi.Mode().IsRegular() {
		return "", false
	}
	body, err := readBoundedInstruction(real, defaultMaxNestedInstructionBytes)
	if err != nil || body == "" {
		return "", false
	}
	seen[real] = true
	return body, true
}

// readFirstInEach reads the first present instruction file in each dir and joins
// them, so a global GEMINI.md and a ~/.gemini one both contribute once.
func readFirstInEach(dirs []string, home string) string {
	var parts []string
	seen := map[string]bool{}
	for _, d := range dirs {
		for _, name := range InstructionFileNames {
			p := filepath.Join(d, name)
			if body, ok := readSafeInstruction(p, "", home, seen); ok {
				parts = append(parts, body)
				break // one file per directory
			}
		}
	}
	return strings.Join(parts, "\n\n")
}

// readUpTree collects instruction files from the repo root down to cwd, root
// first so deeper (more specific) files take precedence by appearing later.
// When no .git ancestor exists, the walk stops at cwd so parent directories
// like /tmp or / are never consulted.
func readUpTree(cwd, home string) string {
	if strings.TrimSpace(cwd) == "" {
		return ""
	}
	abs, err := filepath.Abs(cwd)
	if err != nil {
		return ""
	}
	realCwd, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return ""
	}
	// Collect the chain of canonical dirs from realCwd up to the repo root.
	var chain []string
	d := realCwd
	foundGit := false
	for {
		chain = append(chain, d)
		// Stop at the repo root (a .git directory or worktree file marks it).
		if _, err := os.Lstat(filepath.Join(d, ".git")); err == nil {
			foundGit = true
			break
		}
		parent := filepath.Dir(d)
		if parent == d {
			break
		}
		d = parent
	}
	if !foundGit {
		chain = []string{realCwd}
	}
	repoRoot := chain[len(chain)-1]

	// Reverse so root is first, cwd last.
	var parts []string
	seen := map[string]bool{}
	for i := len(chain) - 1; i >= 0; i-- {
		for _, name := range InstructionFileNames {
			p := filepath.Join(chain[i], name)
			if body, ok := readSafeInstruction(p, repoRoot, home, seen); ok {
				parts = append(parts, body)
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
