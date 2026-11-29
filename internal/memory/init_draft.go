package memory

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/fledgeling-co/gravity/internal/redact"
	"github.com/fledgeling-co/gravity/internal/workspace"
)

// Deterministic /init repository analyzer and explicit-confirmation writer
// (MEM-2). Inspects real build manifests, directory layout, scripts, and
// existing instruction files to draft a concise, grounded AGENTS.md or
// GEMINI.md without inventing commands or silently overwriting existing files.

// RepoAnalysis captures grounded facts extracted from a repository on disk.
type RepoAnalysis struct {
	Root                 string
	RepoName             string
	ModuleName           string
	GoVersion            string
	Languages            []string
	PackageManager       string
	BuildManifests       []string
	TopDirs              []string
	Scripts              []string
	BuildCommands        []string
	TestCommands         []string
	LintCommands         []string
	ExistingInstructions []string
}

var ignoredTopDirs = map[string]bool{
	".git":         true,
	".gravity":     true,
	".local":       true,
	".venv":        true,
	"venv":         true,
	"node_modules": true,
	"dist":         true,
	"build":        true,
	"target":       true,
	"vendor":       true,
	".next":        true,
	"__pycache__":  true,
}

var knownInstructionFiles = []string{
	"AGENTS.md",
	"CLAUDE.md",
	"GEMINI.md",
	".github/copilot-instructions.md",
}

// AnalyzeRepo deterministically inspects root for build manifests, layout,
// scripts, test/lint commands, and existing instruction files (MEM-2).
func AnalyzeRepo(root string) (RepoAnalysis, error) {
	ws, err := workspace.New(root)
	if err != nil {
		return RepoAnalysis{}, err
	}
	fi, err := os.Stat(ws.Root)
	if err != nil {
		return RepoAnalysis{}, err
	}
	if !fi.IsDir() {
		return RepoAnalysis{}, fmt.Errorf("repository root %q is not a directory", root)
	}

	a := RepoAnalysis{
		Root:     ws.Root,
		RepoName: filepath.Base(ws.Root),
	}

	langSeen := map[string]bool{}
	addLang := func(lang string) {
		if lang != "" && !langSeen[lang] {
			langSeen[lang] = true
			a.Languages = append(a.Languages, lang)
		}
	}
	buildSeen := map[string]bool{}
	addBuild := func(cmd string) {
		if cmd != "" && !buildSeen[cmd] {
			buildSeen[cmd] = true
			a.BuildCommands = append(a.BuildCommands, cmd)
		}
	}
	testSeen := map[string]bool{}
	addTest := func(cmd string) {
		if cmd != "" && !testSeen[cmd] {
			testSeen[cmd] = true
			a.TestCommands = append(a.TestCommands, cmd)
		}
	}
	lintSeen := map[string]bool{}
	addLint := func(cmd string) {
		if cmd != "" && !lintSeen[cmd] {
			lintSeen[cmd] = true
			a.LintCommands = append(a.LintCommands, cmd)
		}
	}

	// 1. Inspect top-level directory layout.
	entries, err := os.ReadDir(ws.Root)
	if err != nil {
		return RepoAnalysis{}, err
	}
	for _, de := range entries {
		name := de.Name()
		if de.IsDir() {
			if ignoredTopDirs[name] || strings.HasPrefix(name, ".") {
				continue
			}
			a.TopDirs = append(a.TopDirs, name+"/")
		}
	}
	sort.Strings(a.TopDirs)

	// 2. Check existing instruction files.
	for _, rel := range knownInstructionFiles {
		if p, rerr := ws.Resolve(rel); rerr == nil {
			if st, serr := os.Stat(p); serr == nil && !st.IsDir() {
				a.ExistingInstructions = append(a.ExistingInstructions, rel)
			}
		}
	}

	// 3. Go (go.mod).
	if data, ok := readBoundedManifest(ws, "go.mod"); ok {
		a.BuildManifests = append(a.BuildManifests, "go.mod")
		addLang("Go")
		if a.PackageManager == "" {
			a.PackageManager = "go"
		}
		for _, line := range strings.Split(data, "\n") {
			t := strings.TrimSpace(line)
			if strings.HasPrefix(t, "module ") && a.ModuleName == "" {
				a.ModuleName = cleanHeaderField(redact.Redact(strings.TrimSpace(strings.TrimPrefix(t, "module "))))
			}
			if strings.HasPrefix(t, "go ") && a.GoVersion == "" {
				a.GoVersion = cleanHeaderField(strings.TrimSpace(strings.TrimPrefix(t, "go ")))
			}
		}
		addBuild("go build ./...")
		addTest("go test -race ./...")
		addLint("go vet ./...")
	}

	// 4. JavaScript / TypeScript (package.json).
	if data, ok := readBoundedManifest(ws, "package.json"); ok {
		a.BuildManifests = append(a.BuildManifests, "package.json")
		pm := detectNodePackageManager(ws)
		if a.PackageManager == "" {
			a.PackageManager = pm
		}
		if _, hasTS := readBoundedManifest(ws, "tsconfig.json"); hasTS {
			a.BuildManifests = append(a.BuildManifests, "tsconfig.json")
			addLang("TypeScript")
		} else {
			addLang("JavaScript")
		}
		var pkg struct {
			Name    string            `json:"name"`
			Scripts map[string]string `json:"scripts"`
		}
		if json.Unmarshal([]byte(data), &pkg) == nil {
			if a.ModuleName == "" && pkg.Name != "" {
				a.ModuleName = cleanHeaderField(redact.Redact(pkg.Name))
			}
			run := func(name string) string {
				if pm == "npm" {
					return "npm run " + name
				}
				return pm + " " + name
			}
			if _, ok := pkg.Scripts["build"]; ok {
				addBuild(run("build"))
			}
			if _, ok := pkg.Scripts["test"]; ok {
				addTest(run("test"))
			}
			if _, ok := pkg.Scripts["lint"]; ok {
				addLint(run("lint"))
			}
			if _, ok := pkg.Scripts["typecheck"]; ok {
				addLint(run("typecheck"))
			}
		}
	}

	// 5. Rust (Cargo.toml).
	if data, ok := readBoundedManifest(ws, "Cargo.toml"); ok {
		a.BuildManifests = append(a.BuildManifests, "Cargo.toml")
		addLang("Rust")
		if a.PackageManager == "" {
			a.PackageManager = "cargo"
		}
		if a.ModuleName == "" {
			if name := parseTOMLPackageName(data); name != "" {
				a.ModuleName = cleanHeaderField(redact.Redact(name))
			}
		}
		addBuild("cargo build")
		addTest("cargo test")
		addLint("cargo clippy --all-targets")
	}

	// 6. Python (pyproject.toml).
	if data, ok := readBoundedManifest(ws, "pyproject.toml"); ok {
		a.BuildManifests = append(a.BuildManifests, "pyproject.toml")
		addLang("Python")
		if a.PackageManager == "" {
			switch {
			case fileExistsInWS(ws, "uv.lock"):
				a.PackageManager = "uv"
			case fileExistsInWS(ws, "poetry.lock"):
				a.PackageManager = "poetry"
			default:
				a.PackageManager = "pip"
			}
		}
		if a.ModuleName == "" {
			if name := parseTOMLProjectName(data); name != "" {
				a.ModuleName = cleanHeaderField(redact.Redact(name))
			}
		}
		if strings.Contains(data, "pytest") {
			addTest("pytest")
		} else {
			addTest("python -m unittest")
		}
		if strings.Contains(data, "ruff") {
			addLint("ruff check .")
		}
	}

	// 7. Makefile targets.
	if data, ok := readBoundedManifest(ws, "Makefile"); ok {
		a.BuildManifests = append(a.BuildManifests, "Makefile")
		targets := parseMakeTargets(data)
		for _, t := range []string{"build", "all"} {
			if targets[t] {
				addBuild("make " + t)
				break
			}
		}
		if targets["test"] {
			addTest("make test")
		}
		for _, t := range []string{"lint", "check", "vet"} {
			if targets[t] {
				addLint("make " + t)
			}
		}
	}

	// 8. scripts/ helper scripts.
	if sdir, rerr := ws.Resolve("scripts"); rerr == nil {
		if sEntries, serr := os.ReadDir(sdir); serr == nil {
			for _, se := range sEntries {
				if se.IsDir() || strings.HasPrefix(se.Name(), ".") {
					continue
				}
				rel := "scripts/" + se.Name()
				a.Scripts = append(a.Scripts, rel)
				if se.Name() == "gate.sh" {
					addLint("./scripts/gate.sh")
				}
			}
			sort.Strings(a.Scripts)
		}
	}

	sort.Strings(a.BuildManifests)
	return a, nil
}

// sanitizeDraftCodeSpan removes backticks, control/newline/bidi characters,
// and redacts secrets so untrusted repo/directory/script/module names cannot
// break out of Markdown inline code spans or inject instructions into drafts.
func sanitizeDraftCodeSpan(s string) string {
	s = cleanHeaderField(redact.Redact(s))
	s = strings.ReplaceAll(s, "`", "")
	return strings.TrimSpace(s)
}

func sanitizeDraftSlice(xs []string) []string {
	out := make([]string, 0, len(xs))
	for _, x := range xs {
		if cleaned := sanitizeDraftCodeSpan(x); cleaned != "" {
			out = append(out, cleaned)
		}
	}
	return out
}

// DraftInstructions renders a concise, grounded AGENTS.md (or GEMINI.md) draft
// from analysis for user review before writing (MEM-2).
func DraftInstructions(a RepoAnalysis, targetFile string) string {
	target := normalizeInitTarget(targetFile)
	if target == "" {
		target = "AGENTS.md"
	}

	repoName := sanitizeDraftCodeSpan(a.RepoName)
	moduleName := sanitizeDraftCodeSpan(a.ModuleName)
	goVersion := sanitizeDraftCodeSpan(a.GoVersion)
	pkgMgr := sanitizeDraftCodeSpan(a.PackageManager)
	languages := sanitizeDraftSlice(a.Languages)
	manifests := sanitizeDraftSlice(a.BuildManifests)
	topDirs := sanitizeDraftSlice(a.TopDirs)
	scripts := sanitizeDraftSlice(a.Scripts)
	existingInstr := sanitizeDraftSlice(a.ExistingInstructions)
	buildCmds := sanitizeDraftSlice(a.BuildCommands)
	lintCmds := sanitizeDraftSlice(a.LintCommands)
	testCmds := sanitizeDraftSlice(a.TestCommands)

	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n", target)
	fmt.Fprintf(&b, "Guidance for coding agents working in `%s`.\n\n", repoName)

	b.WriteString("## Project overview\n\n")
	if moduleName != "" {
		fmt.Fprintf(&b, "- **Module / package:** `%s`\n", moduleName)
	}
	if len(languages) > 0 {
		langLine := strings.Join(languages, ", ")
		if goVersion != "" {
			langLine += fmt.Sprintf(" (Go %s)", goVersion)
		}
		fmt.Fprintf(&b, "- **Stack:** %s\n", langLine)
	} else {
		b.WriteString("- **Stack:** Not automatically detected (fill in primary language and toolchain)\n")
	}
	if pkgMgr != "" {
		fmt.Fprintf(&b, "- **Package manager / toolchain:** `%s`\n", pkgMgr)
	}
	if len(manifests) > 0 {
		fmt.Fprintf(&b, "- **Build manifests:** `%s`\n", strings.Join(manifests, "`, `"))
	}

	if len(topDirs) > 0 {
		b.WriteString("\n## Repository layout\n\n")
		for _, d := range topDirs {
			fmt.Fprintf(&b, "- `%s`\n", d)
		}
	}

	b.WriteString("\n## Build, test, and verification\n\n")
	if len(buildCmds) == 0 && len(testCmds) == 0 && len(lintCmds) == 0 {
		b.WriteString("Document the project's canonical build, test, and lint commands here.\n")
	} else {
		b.WriteString("```bash\n")
		for _, c := range buildCmds {
			b.WriteString(c + "\n")
		}
		for _, c := range lintCmds {
			b.WriteString(c + "\n")
		}
		for _, c := range testCmds {
			b.WriteString(c + "\n")
		}
		b.WriteString("```\n")
	}

	if len(scripts) > 0 {
		b.WriteString("\n## Repository scripts\n\n")
		maxScripts := len(scripts)
		if maxScripts > 12 {
			maxScripts = 12
		}
		for _, s := range scripts[:maxScripts] {
			fmt.Fprintf(&b, "- `%s`\n", s)
		}
		if len(scripts) > maxScripts {
			fmt.Fprintf(&b, "- ... and %d more scripts under `scripts/`\n", len(scripts)-maxScripts)
		}
	}

	b.WriteString("\n## Working conventions\n\n")
	b.WriteString("- Keep changes focused, tested, and free of hardcoded secrets or personal paths.\n")
	b.WriteString("- Run the verification commands above before finishing a task.\n")
	if len(existingInstr) > 0 {
		fmt.Fprintf(&b, "- Existing instruction files detected: `%s`.\n", strings.Join(existingInstr, "`, `"))
	}

	return b.String()
}

// WriteInitFile writes an explicit-confirmation AGENTS.md or GEMINI.md draft
// atomically inside root. It refuses arbitrary filenames, symlinks, paths
// outside the workspace, and silently overwriting an existing file unless force
// is true (MEM-2).
func WriteInitFile(root, filename, content string, force bool) (string, error) {
	targetName := normalizeInitTarget(filename)
	if targetName == "" {
		return "", fmt.Errorf("unsupported init file %q: use AGENTS.md or GEMINI.md", filename)
	}
	if strings.TrimSpace(content) == "" {
		return "", errors.New("init file content cannot be empty")
	}

	ws, err := workspace.New(root)
	if err != nil {
		return "", err
	}
	// Check Lstat on the raw target path BEFORE ws.Resolve (which follows
	// symlinks) so an in-repo symlink such as AGENTS.md -> CLAUDE.md is refused
	// rather than silently overwriting the symlink target.
	rawDest := filepath.Join(ws.Root, targetName)
	if fi, err := os.Lstat(rawDest); err == nil {
		if fi.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("refusing to overwrite symlink %s", targetName)
		}
		if fi.IsDir() {
			return "", fmt.Errorf("%s is a directory", targetName)
		}
		if !force {
			return "", fmt.Errorf("%s already exists; confirm overwrite with --force", targetName)
		}
	} else if !os.IsNotExist(err) {
		return "", err
	}

	dest, err := ws.Resolve(targetName)
	if err != nil {
		return "", err
	}

	scrubbed := redact.Redact(content)
	if !strings.HasSuffix(scrubbed, "\n") {
		scrubbed += "\n"
	}

	tmp, err := os.CreateTemp(ws.Root, ".init-*.tmp")
	if err != nil {
		return "", err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if _, err := tmp.WriteString(scrubbed); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	if err := os.Rename(tmpPath, dest); err != nil {
		return "", err
	}
	cleanup = false
	return dest, nil
}

func normalizeInitTarget(filename string) string {
	trimmed := strings.TrimSpace(filename)
	if trimmed == "" {
		return "AGENTS.md"
	}
	switch trimmed {
	case "AGENTS.md", "GEMINI.md":
		return trimmed
	default:
		return ""
	}
}

func readBoundedManifest(ws *workspace.Workspace, rel string) (string, bool) {
	real, fi, err := ws.StatRegular(rel)
	if err != nil || fi.Size() > 256<<10 {
		return "", false
	}
	if workspace.IsSecretFile(real) {
		return "", false
	}
	data, err := os.ReadFile(real)
	if err != nil || workspace.IsBinary(data) {
		return "", false
	}
	return string(data), true
}

func fileExistsInWS(ws *workspace.Workspace, rel string) bool {
	_, _, err := ws.StatRegular(rel)
	return err == nil
}

func detectNodePackageManager(ws *workspace.Workspace) string {
	switch {
	case fileExistsInWS(ws, "pnpm-lock.yaml"):
		return "pnpm"
	case fileExistsInWS(ws, "yarn.lock"):
		return "yarn"
	case fileExistsInWS(ws, "bun.lockb") || fileExistsInWS(ws, "bun.lock"):
		return "bun"
	default:
		return "npm"
	}
}

func parseTOMLPackageName(toml string) string {
	return parseTOMLSectionKey(toml, "[package]", "name")
}

func parseTOMLProjectName(toml string) string {
	return parseTOMLSectionKey(toml, "[project]", "name")
}

func parseTOMLSectionKey(toml, section, key string) string {
	inSection := false
	for _, line := range strings.Split(toml, "\n") {
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		if strings.HasPrefix(t, "[") && strings.HasSuffix(t, "]") {
			inSection = (t == section)
			continue
		}
		if !inSection {
			continue
		}
		k, v, ok := strings.Cut(t, "=")
		if !ok {
			continue
		}
		if strings.TrimSpace(k) == key {
			return strings.Trim(strings.TrimSpace(v), `"'`)
		}
	}
	return ""
}

func parseMakeTargets(makefile string) map[string]bool {
	out := map[string]bool{}
	for _, line := range strings.Split(makefile, "\n") {
		if line == "" || strings.HasPrefix(line, "\t") || strings.HasPrefix(line, " ") || strings.HasPrefix(line, "#") {
			continue
		}
		target, _, ok := strings.Cut(line, ":")
		if !ok || strings.Contains(target, "=") {
			continue
		}
		for _, name := range strings.Fields(target) {
			if !strings.HasPrefix(name, ".") {
				out[name] = true
			}
		}
	}
	return out
}
