package ext

import (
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
	Name string
	Path string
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
			out = append(out, Skill{Name: e.Name(), Path: md})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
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
