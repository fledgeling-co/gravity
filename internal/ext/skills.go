package ext

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Skills (EXT-7) and slash commands (EXT-8).

// SkillDirs are where skills are discovered (EXT-7), USER DIR FIRST so a user's
// own skill takes priority over a repo skill of the same name — a workspace
// cannot shadow a trusted user skill (DiscoverSkills keeps the first seen).
func SkillDirs(repoRoot, home string) []string {
	return []string{
		filepath.Join(home, ".config", "gravity", "skills"),
		filepath.Join(repoRoot, ".agents", "skills"),
	}
}

// Skill is a discovered skill directory (EXT-7): a directory with a SKILL.md.
type Skill struct {
	Name        string
	Path        string
	Description string
}

// DiscoverSkills scans the given directories for subdirectories containing a
// SKILL.md, loaded on demand by name (EXT-7). Later directories do not override
// an earlier skill of the same name.
func DiscoverSkills(dirs []string) []Skill {
	seen := map[string]bool{}
	var out []Skill
	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			md := filepath.Join(dir, e.Name(), "SKILL.md")
			if _, err := os.Stat(md); err != nil {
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
func FormatSkills(skills []Skill) string {
	if len(skills) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("## Available skills\n")
	b.WriteString("Each skill is a set of instructions for a particular kind of task. ")
	b.WriteString("When a task matches one, read its SKILL.md with view_file and follow it.\n")
	for _, s := range skills {
		if s.Description != "" {
			fmt.Fprintf(&b, "- %s — %s (%s)\n", s.Name, s.Description, s.Path)
		} else {
			fmt.Fprintf(&b, "- %s (%s)\n", s.Name, s.Path)
		}
	}
	return b.String()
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
