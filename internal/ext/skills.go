package ext

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"

	"github.com/fledgeling-co/gravity/internal/config"
	"github.com/fledgeling-co/gravity/internal/sandbox"
)

const maxCommandFileBytes = 256 << 10 // 256 KiB cap on markdown slash command files

// gravityConfigDir returns Gravity's user config root, honoring XDG_CONFIG_HOME
// via config.ConfigDir() when set, and falling back to home/.config/gravity
// when an explicit home directory is supplied without XDG_CONFIG_HOME (CLI-8).
func gravityConfigDir(home string) string {
	if strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")) != "" {
		return config.ConfigDir()
	}
	if strings.TrimSpace(home) != "" {
		return filepath.Join(home, ".config", "gravity")
	}
	return config.ConfigDir()
}

// Skills (EXT-7, EXT-13) and slash commands (EXT-8).

// SkillDirs are where skills are discovered (EXT-7), USER DIR FIRST so a user's
// own skill takes priority over a repo skill of the same name — a workspace
// cannot shadow a trusted user skill (DiscoverSkills keeps the first seen).
func SkillDirs(repoRoot, home string) []string {
	return []string{
		filepath.Join(gravityConfigDir(home), "skills"),
		filepath.Join(repoRoot, ".agents", "skills"),
	}
}

// SkillDirsWithOptions returns the ordered skill discovery directories honoring
// EXT-13 precedence (highest priority first — DiscoverSkills keeps the first
// seen, so user-trusted skills cannot be shadowed by repo or plugin skills):
//
//  1. ~/.config/gravity/skills
//  2. ~/.agents/skills
//  3. (when discoverOther is true) ~/.claude/skills, ~/.gemini/skills
//  4. extraDirs (user-configured via skills.extra_dirs)
//  5. <repo>/.agents/skills
//
// Enabled plugin skill directories are appended after this list by the caller
// (or via SkillDirsWithPlugins).
func SkillDirsWithOptions(repoRoot, home string, extraDirs []string, discoverOther bool) []string {
	seen := map[string]bool{}
	var out []string
	add := func(dir string) {
		dir = strings.TrimSpace(dir)
		if dir == "" {
			return
		}
		if home != "" && (dir == "~" || strings.HasPrefix(dir, "~/")) {
			if dir == "~" {
				dir = home
			} else {
				dir = filepath.Join(home, dir[2:])
			}
		}
		clean := filepath.Clean(dir)
		if seen[clean] {
			return
		}
		seen[clean] = true
		out = append(out, clean)
	}

	if home != "" || strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")) != "" {
		add(filepath.Join(gravityConfigDir(home), "skills"))
	}
	if home != "" {
		add(filepath.Join(home, ".agents", "skills"))
		if discoverOther {
			add(filepath.Join(home, ".claude", "skills"))
			add(filepath.Join(home, ".gemini", "skills"))
		}
	}
	for _, extra := range extraDirs {
		add(extra)
	}
	if repoRoot != "" {
		add(filepath.Join(repoRoot, ".agents", "skills"))
	}
	return out
}

// SkillDirsWithPlugins returns SkillDirsWithOptions followed by enabled plugin
// skill directories so user and workspace skills always take precedence over
// plugin-contributed skills (EXT-13).
func SkillDirsWithPlugins(repoRoot, home string, extraDirs []string, discoverOther bool, pluginSkillDirs []string) []string {
	dirs := SkillDirsWithOptions(repoRoot, home, extraDirs, discoverOther)
	seen := make(map[string]bool, len(dirs))
	for _, d := range dirs {
		seen[d] = true
	}
	for _, d := range pluginSkillDirs {
		d = strings.TrimSpace(d)
		if d == "" {
			continue
		}
		clean := filepath.Clean(d)
		if !seen[clean] {
			seen[clean] = true
			dirs = append(dirs, clean)
		}
	}
	return dirs
}

// ParseExtraSkillDirs parses the comma-separated skills.extra_dirs config value.
func ParseExtraSkillDirs(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var out []string
	for _, part := range strings.Split(raw, ",") {
		if p := strings.TrimSpace(part); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// Skill is a discovered skill directory (EXT-7): a directory with a SKILL.md.
type Skill struct {
	Name        string
	Path        string
	Description string
}

// DiscoverSkills scans the given directories for subdirectories (including
// symlinks to directories in trusted user dirs) containing a SKILL.md, loaded
// on demand by name (EXT-7). Later directories do not override an earlier skill
// of the same name. Symlinks escaping untrusted repo/plugin directories,
// SKILL.md symlinks escaping their skill directory, and targets under SBX-3
// ReadDenied credential paths are always skipped.
func DiscoverSkills(dirs []string) []Skill {
	home, _ := os.UserHomeDir()
	seen := map[string]bool{}
	var out []Skill
	for _, dir := range dirs {
		untrusted, boundary := isUntrustedExtensionDir(dir, home)
		dirReal, ok := resolveExtensionDir(dir, untrusted, boundary)
		if !ok {
			continue
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if !e.IsDir() && e.Type()&os.ModeSymlink == 0 {
				continue
			}
			md, ok := resolveSafeSkillMD(dir, e.Name(), untrusted, dirReal, home)
			if !ok {
				continue
			}
			if seen[e.Name()] {
				continue
			}
			seen[e.Name()] = true
			out = append(out, Skill{Name: e.Name(), Path: md, Description: skillDescription(md)})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func isReadDenied(realPath, home string) bool {
	if home == "" {
		return false
	}
	if sandbox.ReadDenied(realPath, home) {
		return true
	}
	if hr := evalPathReal(home); hr != "" && hr != home && sandbox.ReadDenied(realPath, hr) {
		return true
	}
	return false
}

// isUntrustedExtensionDir classifies repository and plugin skill/command
// directories (which must enforce strict EvalSymlinks containment) vs trusted
// user directories (which allow skill-manager directory symlinks).
func isUntrustedExtensionDir(dir, home string) (untrusted bool, rootBoundary string) {
	if strings.TrimSpace(dir) == "" {
		return false, ""
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return true, dir
	}
	homeReal := ""
	if home != "" {
		homeReal = evalPathReal(home)
	}
	base := filepath.Base(absDir)
	parent := filepath.Dir(absDir)
	parentBase := filepath.Base(parent)
	grandparent := filepath.Dir(parent)

	// <repo>/.agents/skills (distinct from trusted ~/.agents/skills).
	if base == "skills" && parentBase == ".agents" {
		if homeReal == "" || evalPathReal(grandparent) != homeReal {
			return true, grandparent
		}
		return false, ""
	}
	// <repo>/.gravity/commands
	if base == "commands" && parentBase == ".gravity" {
		return true, grandparent
	}
	// Plugin directory (<plugin>/skills or <plugin>/commands or nested under <plugin>/.gravity-plugin).
	cur := parent
	for depth := 0; depth < 3 && cur != "" && cur != filepath.Dir(cur); depth++ {
		if fi, err := os.Stat(filepath.Join(cur, ".gravity-plugin")); err == nil && fi.IsDir() {
			return true, cur
		}
		cur = filepath.Dir(cur)
	}
	return false, ""
}

func resolveExtensionDir(dir string, untrusted bool, boundary string) (string, bool) {
	if strings.TrimSpace(dir) == "" {
		return "", false
	}
	dirReal, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", false
	}
	if untrusted && boundary != "" {
		boundaryReal := evalPathReal(boundary)
		if !pathWithin(boundaryReal, dirReal) {
			return "", false
		}
	}
	return dirReal, true
}

// resolveSafeSkillMD validates a candidate skill directory and its SKILL.md:
//   - refuses broken/non-dir symlinks;
//   - in untrusted repo/plugin dirs, requires both the skill dir and SKILL.md
//     to resolve strictly inside dirReal;
//   - in all dirs (including trusted user dirs), requires SKILL.md to resolve
//     strictly inside its own skill directory and never point to an SBX-3
//     ReadDenied credential path.
func resolveSafeSkillMD(dir, entryName string, untrusted bool, dirReal, home string) (string, bool) {
	skillPath := filepath.Join(dir, entryName)
	skillReal, err := filepath.EvalSymlinks(skillPath)
	if err != nil {
		return "", false
	}
	fi, err := os.Stat(skillReal)
	if err != nil || !fi.IsDir() {
		return "", false
	}
	if untrusted && !pathWithin(dirReal, skillReal) {
		return "", false
	}
	md := filepath.Join(skillPath, "SKILL.md")
	mdReal, err := filepath.EvalSymlinks(md)
	if err != nil {
		return "", false
	}
	mfi, err := os.Stat(mdReal)
	if err != nil || mfi.IsDir() {
		return "", false
	}
	if !pathWithin(skillReal, mdReal) {
		return "", false
	}
	if untrusted && !pathWithin(dirReal, mdReal) {
		return "", false
	}
	if isReadDenied(mdReal, home) {
		return "", false
	}
	return md, true
}

// skillDescription reads a skill's one-line summary from its SKILL.md: the
// `description:` key of a leading YAML front-matter block (the Claude Code /
// Gravity convention), falling back to the first non-empty, non-heading line.
// The summary is what the model reads to decide whether a skill is relevant, so
// a skill with neither carries an empty description rather than a guess.
func skillDescription(mdPath string) string {
	f, err := os.Open(mdPath)
	if err != nil {
		return ""
	}
	defer f.Close()
	// Bound the read: a description lives in the first few lines, and a skill
	// body can be large.
	buf := make([]byte, 4096)
	n, _ := f.Read(buf)
	lines := strings.Split(string(buf[:n]), "\n")
	if len(lines) > 0 && strings.TrimSpace(lines[0]) == "---" {
		for i := 1; i < len(lines); i++ {
			if strings.TrimSpace(lines[i]) == "---" {
				break
			}
			if k, v, ok := frontMatterKV(lines[i]); ok && k == "description" {
				return v
			}
		}
	}
	for _, l := range lines {
		t := strings.TrimSpace(l)
		if t == "" || t == "---" || strings.HasPrefix(t, "#") {
			continue
		}
		return t
	}
	return ""
}

// FormatSkills renders the discovered skills as the availability section placed
// in the first turn (EXT-7): one line per skill with its name, its one-line
// description, and the path to read for its full instructions. The model loads a
// skill on demand by reading that SKILL.md with view_file, so no separate tool is
// needed. An empty set returns "" so nothing is added when no skill is installed.
//
// A skill's name and description come from a SKILL.md that may live in an
// untrusted workspace (a cloned repo's .agents/skills/), so both are neutralised
// before they enter the trusted first-turn instructions: framing-tag characters
// are stripped and the text is collapsed to one bounded line, so a crafted
// description cannot forge or close an instruction block (SEC-3).
func FormatSkills(skills []Skill) string {
	if len(skills) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("## Available skills\n")
	b.WriteString("Each skill is a set of instructions for a particular kind of task. ")
	b.WriteString("When a task matches one, read its SKILL.md with view_file and follow it.\n")
	for _, s := range skills {
		name := neutraliseSkillField(s.Name, 80)
		desc := neutraliseSkillField(s.Description, 200)
		path := neutraliseSkillField(s.Path, 300)
		if desc != "" {
			fmt.Fprintf(&b, "- %s — %s (%s)\n", name, desc, path)
		} else {
			fmt.Fprintf(&b, "- %s (%s)\n", name, path)
		}
	}
	return b.String()
}

// neutraliseSkillField makes one attacker-influenceable field safe to place in
// the trusted instruction block, using an allowlist rather than a blocklist: only
// printable runes are kept (so Unicode line/paragraph separators U+2028/U+2029,
// control and format characters in Cc/Cf/Zl/Zp cannot inject a line break or
// hidden directive), every run of whitespace collapses to a single space (so the
// field stays one line and cannot inject its own list items), ASCII angle brackets
// are dropped (so it cannot forge a <user_request>/<system_note> framing tag), and
// the result is capped.
func neutraliseSkillField(s string, max int) string {
	var b strings.Builder
	lastSpace := false
	for _, r := range s {
		switch {
		case unicode.IsSpace(r):
			if !lastSpace {
				b.WriteByte(' ')
				lastSpace = true
			}
		case r == '<' || r == '>':
			// drop framing-tag delimiters
		case !unicode.IsPrint(r):
			// drop anything not printable (control, format, separator categories)
		default:
			b.WriteRune(r)
			lastSpace = false
		}
		if b.Len() >= max {
			break
		}
	}
	return strings.TrimSpace(b.String())
}

// Command is a slash command defined as a Markdown file with front matter (EXT-8).
type Command struct {
	Name        string
	Description string
	Body        string
}

// ParseCommand parses a command Markdown file: an optional YAML-ish front-matter
// block delimited by --- lines holds the description; the rest is the body (EXT-8).
func ParseCommand(name, content string) Command {
	cmd := Command{Name: name}
	lines := strings.Split(content, "\n")
	if len(lines) > 0 && strings.TrimSpace(lines[0]) == "---" {
		end := -1
		for i := 1; i < len(lines); i++ {
			if strings.TrimSpace(lines[i]) == "---" {
				end = i
				break
			}
		}
		if end > 0 {
			for _, l := range lines[1:end] {
				if k, v, ok := frontMatterKV(l); ok && k == "description" {
					cmd.Description = v
				}
			}
			cmd.Body = strings.TrimSpace(strings.Join(lines[end+1:], "\n"))
			return cmd
		}
	}
	cmd.Body = strings.TrimSpace(content)
	return cmd
}

func frontMatterKV(line string) (key, val string, ok bool) {
	i := strings.IndexByte(line, ':')
	if i <= 0 {
		return "", "", false
	}
	return strings.TrimSpace(line[:i]), strings.Trim(strings.TrimSpace(line[i+1:]), `"'`), true
}

// CommandDirs are where Markdown slash commands are discovered (EXT-8), USER DIR
// FIRST so a user's own command takes priority over a repo command of the same
// name, mirroring SkillDirs.
func CommandDirs(repoRoot, home string) []string {
	return []string{
		filepath.Join(gravityConfigDir(home), "commands"),
		filepath.Join(repoRoot, ".gravity", "commands"),
	}
}

// DiscoverCommands scans the given directories for *.md files and parses each
// into a Command (EXT-8). The command name is the file's base name without .md,
// prefixed with "/". Later directories do not override an earlier command of the
// same name, so a user command wins over a repo or plugin one. Symlinks
// escaping untrusted repo/plugin directories or targeting SBX-3 ReadDenied
// paths are skipped, and reads are bounded to maxCommandFileBytes.
func DiscoverCommands(dirs []string) []Command {
	home, _ := os.UserHomeDir()
	seen := map[string]bool{}
	var out []Command
	for _, dir := range dirs {
		untrusted, boundary := isUntrustedExtensionDir(dir, home)
		dirReal, ok := resolveExtensionDir(dir, untrusted, boundary)
		if !ok {
			continue
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
				continue
			}
			name := "/" + strings.TrimSuffix(e.Name(), ".md")
			if seen[name] {
				continue
			}
			full := filepath.Join(dir, e.Name())
			realPath, err := filepath.EvalSymlinks(full)
			if err != nil {
				continue
			}
			fi, err := os.Stat(realPath)
			if err != nil || fi.IsDir() {
				continue
			}
			if untrusted && !pathWithin(dirReal, realPath) {
				continue
			}
			if isReadDenied(realPath, home) {
				continue
			}
			data, err := readFileBounded(realPath, maxCommandFileBytes)
			if err != nil {
				continue
			}
			seen[name] = true
			out = append(out, ParseCommand(name, string(data)))
		}
	}
	return out
}

func readFileBounded(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, limit))
}
