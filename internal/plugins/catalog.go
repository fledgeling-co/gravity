package plugins

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"

	"github.com/fledgeling-co/gravity/internal/redact"
	"github.com/fledgeling-co/gravity/internal/sandbox"
)

// Cross-marketplace catalog, component inventory, token-cost estimation,
// changelog reader, and manifest validation (EXT-11).

// CatalogEntry describes one plugin available in a registered marketplace.
type CatalogEntry struct {
	Name        string
	Marketplace string
	Ref         string // "name@marketplace"
	Version     string
	Description string
	Source      string
	Root        string
	Installed   bool
	Enabled     bool
	Skills      []string
	Commands    []string
	MCPServers  []string
	Hooks       []string
	TokenCost   int
}

// PluginDetails holds full inspection data for a single plugin.
type PluginDetails struct {
	Name        string
	Marketplace string
	Version     string
	CommitSHA   string
	Description string
	Root        string
	Installed   bool
	Enabled     bool
	Skills      []string
	Commands    []string
	MCPServers  []string
	Hooks       []string
	TokenCost   int
	Changelog   string
}

// ComponentInventory is the set of components a plugin ships on disk.
type ComponentInventory struct {
	Skills     []string
	Commands   []string
	MCPServers []string
	Hooks      []string
	TokenCost  int
}

// Catalog returns every plugin across all registered marketplaces, enriched
// with installed/enabled state, component inventory, and projected token cost.
func (s *Store) Catalog() []CatalogEntry {
	installedByRef := make(map[string]Installed, len(s.Plugins))
	installedByName := make(map[string]Installed, len(s.Plugins))
	for _, p := range s.Plugins {
		installedByRef[p.Plugin+"@"+p.Marketplace] = p
		if _, exists := installedByName[p.Plugin]; !exists {
			installedByName[p.Plugin] = p
		}
	}

	var entries []CatalogEntry
	for _, mk := range s.Marketplaces {
		man, err := ReadMarketplaceManifest(mk.Path)
		if err != nil {
			continue
		}
		for _, e := range man.Plugins {
			root, err := containPath(mk.Path, e.Source)
			if err != nil {
				continue
			}
			entry := CatalogEntry{
				Name:        e.Name,
				Marketplace: mk.Name,
				Ref:         e.Name + "@" + mk.Name,
				Version:     e.Version,
				Description: e.Description,
				Source:      e.Source,
				Root:        root,
			}
			if inst, ok := installedByRef[entry.Ref]; ok {
				entry.Installed = true
				entry.Enabled = inst.Enabled
				if inst.Root != "" {
					entry.Root = inst.Root
				}
			}
			if pman, err := ReadPluginManifest(entry.Root); err == nil {
				if pman.Version != "" {
					entry.Version = pman.Version
				}
				if pman.Description != "" {
					entry.Description = pman.Description
				}
				inv := InspectComponents(entry.Root)
				entry.Skills = inv.Skills
				entry.Commands = inv.Commands
				entry.MCPServers = inv.MCPServers
				entry.Hooks = inv.Hooks
				entry.TokenCost = inv.TokenCost
			}
			entries = append(entries, entry)
		}
	}

	// Include installed plugins whose marketplace manifest is no longer readable
	// so they remain inspectable.
	seenRef := make(map[string]bool, len(entries))
	for _, e := range entries {
		seenRef[e.Ref] = true
	}
	for _, p := range s.Plugins {
		ref := p.Plugin + "@" + p.Marketplace
		if seenRef[ref] {
			continue
		}
		entry := CatalogEntry{
			Name:        p.Plugin,
			Marketplace: p.Marketplace,
			Ref:         ref,
			Root:        p.Root,
			Installed:   true,
			Enabled:     p.Enabled,
		}
		if pman, err := ReadPluginManifest(p.Root); err == nil {
			entry.Version = pman.Version
			entry.Description = pman.Description
			inv := InspectComponents(p.Root)
			entry.Skills = inv.Skills
			entry.Commands = inv.Commands
			entry.MCPServers = inv.MCPServers
			entry.Hooks = inv.Hooks
			entry.TokenCost = inv.TokenCost
		}
		entries = append(entries, entry)
	}

	sort.Slice(entries, func(i, j int) bool {
		if entries[i].Name != entries[j].Name {
			return entries[i].Name < entries[j].Name
		}
		return entries[i].Marketplace < entries[j].Marketplace
	})
	return entries
}

// SearchCatalog filters registered marketplace plugins by case-insensitive
// multi-word match across plugin name, marketplace, description, and component
// names (skills, commands, MCP servers, hooks). Exact and prefix name matches
// rank first.
func (s *Store) SearchCatalog(query string) []CatalogEntry {
	all := s.Catalog()
	words := strings.Fields(strings.ToLower(strings.TrimSpace(query)))
	if len(words) == 0 {
		return all
	}
	qLower := strings.ToLower(strings.TrimSpace(query))

	type scored struct {
		entry CatalogEntry
		score int
	}
	var hits []scored
	for _, e := range all {
		hay := strings.ToLower(strings.Join([]string{
			e.Name,
			e.Marketplace,
			e.Ref,
			e.Description,
			strings.Join(e.Skills, " "),
			strings.Join(e.Commands, " "),
			strings.Join(e.MCPServers, " "),
			strings.Join(e.Hooks, " "),
		}, " "))
		matched := true
		for _, w := range words {
			if !strings.Contains(hay, w) {
				matched = false
				break
			}
		}
		if !matched {
			continue
		}
		sc := 1
		nameLow := strings.ToLower(e.Name)
		if nameLow == qLower {
			sc = 100
		} else if strings.HasPrefix(nameLow, qLower) {
			sc = 50
		} else if strings.Contains(nameLow, qLower) {
			sc = 25
		}
		hits = append(hits, scored{entry: e, score: sc})
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].score != hits[j].score {
			return hits[i].score > hits[j].score
		}
		if hits[i].entry.Name != hits[j].entry.Name {
			return hits[i].entry.Name < hits[j].entry.Name
		}
		return hits[i].entry.Marketplace < hits[j].entry.Marketplace
	})
	out := make([]CatalogEntry, len(hits))
	for i, h := range hits {
		out[i] = h.entry
	}
	return out
}

// Details inspects a single plugin (installed or catalog) and returns its full
// component inventory, commit SHA, projected token cost, and changelog.
func (s *Store) Details(ctx context.Context, nameOrRef string) (PluginDetails, error) {
	name, market := splitPluginRef(strings.TrimSpace(nameOrRef))
	if name == "" {
		return PluginDetails{}, fmt.Errorf("plugin name is required")
	}

	var d PluginDetails
	var marketRoot string
	found := false

	// Prefer installed entry if it matches.
	if inst, ok := s.FindInstalled(nameOrRef); ok {
		d = PluginDetails{
			Name:        inst.Plugin,
			Marketplace: inst.Marketplace,
			CommitSHA:   inst.CommitSHA,
			Root:        inst.Root,
			Installed:   true,
			Enabled:     inst.Enabled,
		}
		if mk, ok := s.marketplace(inst.Marketplace); ok {
			marketRoot = mk.Path
			if d.CommitSHA == "" && mk.IsGit {
				d.CommitSHA = gitHeadSHA(ctx, mk.Path)
			}
		}
		found = true
	}

	// Otherwise look up in the marketplace catalog.
	if !found {
		for _, e := range s.Catalog() {
			if e.Name == name && (market == "" || e.Marketplace == market) {
				d = PluginDetails{
					Name:        e.Name,
					Marketplace: e.Marketplace,
					Version:     e.Version,
					Description: e.Description,
					Root:        e.Root,
					Installed:   e.Installed,
					Enabled:     e.Enabled,
					Skills:      e.Skills,
					Commands:    e.Commands,
					MCPServers:  e.MCPServers,
					Hooks:       e.Hooks,
					TokenCost:   e.TokenCost,
				}
				if mk, ok := s.marketplace(e.Marketplace); ok {
					marketRoot = mk.Path
					if mk.IsGit {
						d.CommitSHA = gitHeadSHA(ctx, mk.Path)
					}
				}
				found = true
				break
			}
		}
	}

	if !found {
		return PluginDetails{}, fmt.Errorf("plugin %q not found", nameOrRef)
	}

	if d.Root != "" {
		if man, err := ReadPluginManifest(d.Root); err == nil {
			if man.Version != "" {
				d.Version = man.Version
			}
			if man.Description != "" {
				d.Description = man.Description
			}
			inv := InspectComponents(d.Root)
			d.Skills = inv.Skills
			d.Commands = inv.Commands
			d.MCPServers = inv.MCPServers
			d.Hooks = inv.Hooks
			d.TokenCost = inv.TokenCost
		}
	}

	d.Changelog = ReadChangelog(ctx, d.Root, marketRoot)
	return d, nil
}

// MarketplaceChangelog reads CHANGELOG.md and recent git commits (up to 10) for
// a registered marketplace.
func (s *Store) MarketplaceChangelog(ctx context.Context, name string) (string, error) {
	mk, ok := s.marketplace(name)
	if !ok {
		return "", fmt.Errorf("no marketplace %q registered", name)
	}
	return ReadChangelog(ctx, mk.Path, ""), nil
}

// InspectComponents reads a plugin root on disk and inventories its skills,
// commands, MCP servers, hooks, and projected prompt token cost.
func InspectComponents(root string) ComponentInventory {
	var inv ComponentInventory
	c, err := Resolve(root)
	if err != nil {
		return inv
	}

	// Skills
	seenSkill := map[string]bool{}
	for _, dir := range c.SkillDirs {
		ents, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range ents {
			if !isDirEntry(dir, e) {
				continue
			}
			mdPath := filepath.Join(dir, e.Name(), "SKILL.md")
			if fi, err := os.Stat(mdPath); err != nil || fi.IsDir() {
				continue
			}
			if seenSkill[e.Name()] {
				continue
			}
			seenSkill[e.Name()] = true
			inv.Skills = append(inv.Skills, e.Name())
			inv.TokenCost += estimateSkillListingTokens(e.Name(), mdPath)
		}
	}
	sort.Strings(inv.Skills)

	// Commands
	seenCmd := map[string]bool{}
	for _, dir := range c.CommandDirs {
		ents, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range ents {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
				continue
			}
			cmdName := "/" + strings.TrimSuffix(e.Name(), ".md")
			if seenCmd[cmdName] {
				continue
			}
			seenCmd[cmdName] = true
			inv.Commands = append(inv.Commands, cmdName)
			inv.TokenCost += 20
		}
	}
	sort.Strings(inv.Commands)

	// MCP servers
	if c.MCPFile != "" {
		names := parseMCPServerNames(c.MCPFile)
		inv.MCPServers = names
		inv.TokenCost += len(names) * 150
	}

	// Hooks (out-of-band execution; zero prompt token cost)
	if c.HooksFile != "" {
		inv.Hooks = parseHookSummary(c.HooksFile)
	}

	return inv
}

// EstimateTokenCost returns the projected prompt token overhead of enabling a
// plugin at root.
func EstimateTokenCost(root string) int {
	return InspectComponents(root).TokenCost
}

func estimateSkillListingTokens(name, mdPath string) int {
	desc := readShortSkillDesc(mdPath)
	// Matches FormatSkills line overhead: "- <name> — <desc> (<path>)\n" (~4 chars/token).
	chars := len(name) + len(desc) + len(mdPath) + 12
	toks := (chars + 3) / 4
	if toks < 25 {
		toks = 25
	}
	return toks
}

func readShortSkillDesc(mdPath string) string {
	f, err := os.Open(mdPath)
	if err != nil {
		return ""
	}
	defer f.Close()
	buf := make([]byte, 2048)
	n, _ := f.Read(buf)
	lines := strings.Split(string(buf[:n]), "\n")
	if len(lines) > 0 && strings.TrimSpace(lines[0]) == "---" {
		for i := 1; i < len(lines); i++ {
			t := strings.TrimSpace(lines[i])
			if t == "---" {
				break
			}
			if k, v, ok := strings.Cut(lines[i], ":"); ok && strings.TrimSpace(k) == "description" {
				return strings.Trim(strings.TrimSpace(v), `"'`)
			}
		}
	}
	for _, l := range lines {
		t := strings.TrimSpace(l)
		if t != "" && t != "---" && !strings.HasPrefix(t, "#") {
			return t
		}
	}
	return ""
}

func isDirEntry(parent string, e os.DirEntry) bool {
	if e.IsDir() {
		return true
	}
	if e.Type()&os.ModeSymlink != 0 {
		if fi, err := os.Stat(filepath.Join(parent, e.Name())); err == nil && fi.IsDir() {
			return true
		}
	}
	return false
}

func parseMCPServerNames(path string) []string {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var raw struct {
		Servers []struct {
			Name string `json:"name"`
		} `json:"servers"`
		MCPServers map[string]any `json:"mcpServers"`
	}
	if json.Unmarshal(data, &raw) != nil {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for _, s := range raw.Servers {
		if s.Name != "" && !seen[s.Name] {
			seen[s.Name] = true
			out = append(out, s.Name)
		}
	}
	for name := range raw.MCPServers {
		if name != "" && !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

func parseHookSummary(path string) []string {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var raw struct {
		Hooks map[string][]struct {
			Command string `json:"command"`
		} `json:"hooks"`
	}
	if json.Unmarshal(data, &raw) != nil {
		return nil
	}
	events := make([]string, 0, len(raw.Hooks))
	for ev := range raw.Hooks {
		events = append(events, ev)
	}
	sort.Strings(events)
	var out []string
	for _, ev := range events {
		entries := raw.Hooks[ev]
		if len(entries) > 0 {
			out = append(out, fmt.Sprintf("%s (%d)", ev, len(entries)))
		}
	}
	return out
}

const maxChangelogBytes = 16 * 1024

// ReadChangelog reads CHANGELOG.md (from root, falling back to marketRoot) and
// appends up to 10 recent commits from `git log -n 10` when inside a git repo.
func ReadChangelog(ctx context.Context, root, marketRoot string) string {
	var sections []string

	// 1. Read CHANGELOG.md from plugin root or marketplace root.
	var md string
	for _, dir := range []string{root, marketRoot} {
		if dir == "" {
			continue
		}
		if body := readBoundedFile(dir, "CHANGELOG.md", maxChangelogBytes); body != "" {
			md = body
			break
		}
		if body := readBoundedFile(dir, "changelog.md", maxChangelogBytes); body != "" {
			md = body
			break
		}
	}
	if md != "" {
		sections = append(sections, md)
	}

	// 2. Append git log -n 10 (scoped to plugin subtree if marketRoot is the repo).
	gitLog := ""
	if marketRoot != "" && root != "" && withinDir(marketRoot, root) {
		if rel, err := filepath.Rel(marketRoot, root); err == nil {
			gitLog = gitRecentLog(ctx, marketRoot, rel, 10)
		}
		if gitLog == "" {
			gitLog = gitRecentLog(ctx, marketRoot, "", 10)
		}
	} else if root != "" {
		gitLog = gitRecentLog(ctx, root, "", 10)
	}
	if gitLog != "" {
		sections = append(sections, "Recent commits:\n"+gitLog)
	}

	return strings.TrimSpace(strings.Join(sections, "\n\n"))
}

func readBoundedFile(dir, name string, maxBytes int64) string {
	path, err := containPath(dir, name)
	if err != nil {
		return ""
	}
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxBytes))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

var validHookEvents = map[string]bool{
	"pre_tool":    true,
	"post_tool":   true,
	"user_prompt": true,
	"stop":        true,
}

// ValidatePlugin checks a plugin directory for manifest, path-containment,
// hook, MCP secret, and symlink integrity issues. An empty slice means valid.
func ValidatePlugin(root string) []string {
	var issues []string
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return []string{"cannot resolve plugin root: " + err.Error()}
	}
	fi, err := os.Stat(absRoot)
	if err != nil || !fi.IsDir() {
		return []string{"plugin root directory does not exist"}
	}

	manPath, err := containPath(absRoot, filepath.Join(pluginDir, pluginManifest))
	if err != nil {
		return []string{"unsafe .gravity-plugin/plugin.json path: " + err.Error()}
	}
	rawBytes, err := os.ReadFile(manPath)
	if err != nil {
		return []string{"missing or unreadable .gravity-plugin/plugin.json: " + err.Error()}
	}
	var raw PluginManifest
	if err := json.Unmarshal(rawBytes, &raw); err != nil {
		return []string{"invalid .gravity-plugin/plugin.json: " + err.Error()}
	}
	if strings.TrimSpace(raw.Name) == "" {
		issues = append(issues, "plugin.json missing required field: name")
	} else if strings.ContainsAny(raw.Name, `/\`) || hasUnsafeControl(raw.Name) {
		issues = append(issues, fmt.Sprintf("plugin.json name %q contains illegal characters", raw.Name))
	}
	if strings.TrimSpace(raw.Version) == "" {
		issues = append(issues, "plugin.json missing required field: version")
	}

	man, err := ReadPluginManifest(absRoot)
	if err != nil {
		issues = append(issues, "cannot load plugin manifest defaults: "+err.Error())
		return issues
	}

	rootReal := absRoot
	if rr, rerr := filepath.EvalSymlinks(absRoot); rerr == nil {
		rootReal = rr
	}
	home, _ := os.UserHomeDir()
	homeReal := home
	if hr, herr := filepath.EvalSymlinks(home); herr == nil {
		homeReal = hr
	}

	for _, d := range man.Skills {
		dirPath, err := containPath(absRoot, d)
		if err != nil {
			issues = append(issues, fmt.Sprintf("skills path %q escapes plugin root: %v", d, err))
			continue
		}
		issues = append(issues, validateContainedSymlinks("skills", rootReal, dirPath, home, homeReal)...)
	}
	for _, d := range man.Commands {
		dirPath, err := containPath(absRoot, d)
		if err != nil {
			issues = append(issues, fmt.Sprintf("commands path %q escapes plugin root: %v", d, err))
			continue
		}
		issues = append(issues, validateContainedSymlinks("commands", rootReal, dirPath, home, homeReal)...)
	}
	if hooksPath, err := containPath(absRoot, man.Hooks); err != nil {
		issues = append(issues, fmt.Sprintf("hooks path %q escapes plugin root: %v", man.Hooks, err))
	} else if data, err := os.ReadFile(hooksPath); err == nil {
		var hf struct {
			Hooks map[string][]struct {
				Command string `json:"command"`
			} `json:"hooks"`
		}
		if err := json.Unmarshal(data, &hf); err != nil {
			issues = append(issues, "invalid hooks file JSON: "+err.Error())
		} else {
			for ev, entries := range hf.Hooks {
				if !validHookEvents[ev] {
					issues = append(issues, fmt.Sprintf("hooks file declares unknown event %q", ev))
				}
				for _, e := range entries {
					fields := strings.Fields(e.Command)
					if len(fields) > 0 && !filepath.IsAbs(fields[0]) && strings.ContainsRune(fields[0], filepath.Separator) {
						if _, err := containPath(absRoot, fields[0]); err != nil {
							issues = append(issues, fmt.Sprintf("hook command %q escapes plugin root", fields[0]))
						}
					}
				}
			}
		}
	}

	if mcpPath, err := containPath(absRoot, man.MCP); err != nil {
		issues = append(issues, fmt.Sprintf("mcp path %q escapes plugin root: %v", man.MCP, err))
	} else if data, err := os.ReadFile(mcpPath); err == nil {
		var tmp any
		if err := json.Unmarshal(data, &tmp); err != nil {
			issues = append(issues, "invalid .mcp.json: "+err.Error())
		} else if redact.Matches(string(data)) {
			issues = append(issues, ".mcp.json appears to contain a literal secret (use ${ENV_VAR} or keyring references)")
		}
	}

	return issues
}

func hasUnsafeControl(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}

// validateContainedSymlinks walks dir (if it exists) and flags any symlink
// whose target escapes rootReal or points into a denied credential path (SBX-3).
func validateContainedSymlinks(kind, rootReal, dir, home, homeReal string) []string {
	fi, err := os.Stat(dir)
	if err != nil || !fi.IsDir() {
		return nil
	}
	var issues []string
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, werr error) error {
		if werr != nil {
			return nil
		}
		if d.Name() == ".git" && d.IsDir() {
			return filepath.SkipDir
		}
		if d.Type()&os.ModeSymlink == 0 {
			return nil
		}
		rel, rerr := filepath.Rel(rootReal, path)
		if rerr != nil {
			rel = path
		}
		target, err := filepath.EvalSymlinks(path)
		if err != nil {
			issues = append(issues, fmt.Sprintf("%s symlink %q is broken or unresolvable", kind, rel))
			return nil
		}
		if !withinDir(rootReal, target) {
			issues = append(issues, fmt.Sprintf("%s symlink %q escapes plugin root", kind, rel))
			return nil
		}
		if (home != "" && sandbox.ReadDenied(target, home)) || (homeReal != "" && homeReal != home && sandbox.ReadDenied(target, homeReal)) {
			issues = append(issues, fmt.Sprintf("%s symlink %q points to a denied credential path", kind, rel))
		}
		return nil
	})
	return issues
}
