// Package plugins is Gravity's plugin and marketplace system (§15.2), modelled on
// the structure the other CLIs use so plugins are portable: a marketplace is a
// repo or directory with a .gravity-plugin/marketplace.json listing plugins; a
// plugin is a directory with a .gravity-plugin/plugin.json and root dirs skills/,
// commands/, hooks/ and an .mcp.json. Installing a plugin contributes its skills,
// commands, hooks and MCP servers to a run. GEMINI.md-era agy bundled none of
// this cleanly; this is the Codex/Claude-Code shape.
package plugins

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// PluginManifest is a plugin's .gravity-plugin/plugin.json.
type PluginManifest struct {
	Name        string   `json:"name"`
	Version     string   `json:"version"`
	Description string   `json:"description"`
	Skills      []string `json:"skills,omitempty"`   // dirs (default ["skills/"])
	Commands    []string `json:"commands,omitempty"` // dirs (default ["commands/"])
	Hooks       string   `json:"hooks,omitempty"`    // hooks file (default "hooks/hooks.json")
	MCP         string   `json:"mcp,omitempty"`      // mcp file (default ".mcp.json")
}

// MarketplaceManifest is a marketplace's .gravity-plugin/marketplace.json.
type MarketplaceManifest struct {
	Name        string             `json:"name"`
	Description string             `json:"description,omitempty"`
	Plugins     []MarketplaceEntry `json:"plugins"`
}

// MarketplaceEntry lists one plugin and where to fetch it, relative to the
// marketplace root.
type MarketplaceEntry struct {
	Name        string `json:"name"`
	Source      string `json:"source"`                // path relative to the marketplace root, e.g. ./plugins/foo
	Version     string `json:"version,omitempty"`     // optional catalog metadata for sparse marketplaces
	Description string `json:"description,omitempty"` // optional catalog metadata for sparse marketplaces
}

const (
	pluginDir      = ".gravity-plugin"
	pluginManifest = "plugin.json"
	marketManifest = "marketplace.json"
)

// ReadMarketplaceManifest reads a marketplace's manifest from its root dir,
// refusing manifest symlinks that escape root.
func ReadMarketplaceManifest(root string) (MarketplaceManifest, error) {
	var m MarketplaceManifest
	path, err := containPath(root, filepath.Join(pluginDir, marketManifest))
	if err != nil {
		return m, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return m, err
	}
	if err := json.Unmarshal(data, &m); err != nil {
		return m, err
	}
	name := strings.TrimSpace(m.Name)
	if name == "" {
		return m, fmt.Errorf("marketplace manifest missing name")
	}
	if name != m.Name || name == "." || name == ".." || strings.ContainsAny(name, `/\@`+" \t") || hasUnsafeControl(name) {
		return m, fmt.Errorf("marketplace manifest has invalid name %q", m.Name)
	}
	return m, nil
}

// ReadPluginManifest reads a plugin's manifest from its root dir, filling defaults
// for the component locations a plugin omits and refusing manifest symlinks that
// escape root.
func ReadPluginManifest(root string) (PluginManifest, error) {
	var p PluginManifest
	path, err := containPath(root, filepath.Join(pluginDir, pluginManifest))
	if err != nil {
		return p, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return p, err
	}
	if err := json.Unmarshal(data, &p); err != nil {
		return p, err
	}
	if len(p.Skills) == 0 {
		p.Skills = []string{"skills/"}
	}
	if len(p.Commands) == 0 {
		p.Commands = []string{"commands/"}
	}
	if p.Hooks == "" {
		p.Hooks = filepath.Join("hooks", "hooks.json")
	}
	if p.MCP == "" {
		p.MCP = ".mcp.json"
	}
	return p, nil
}

// Contribution is what an installed plugin adds to a run (§15.2).
type Contribution struct {
	Root        string   // absolute plugin root, used to resolve relative hook commands
	SkillDirs   []string // absolute skill directories
	CommandDirs []string // absolute command directories
	HooksFile   string   // absolute hooks.json path, or "" if none
	MCPFile     string   // absolute .mcp.json path, or "" if none
}

// Resolve reads a plugin at root and returns the absolute paths of its
// components that actually exist (§15.2), so a plugin declaring a dir it does not
// ship contributes nothing for it rather than erroring. Component paths that
// escape root via `..`, absolute paths, or symlinks are refused.
func Resolve(root string) (Contribution, error) {
	p, err := ReadPluginManifest(root)
	if err != nil {
		return Contribution{}, err
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return Contribution{}, err
	}
	c := Contribution{Root: abs}
	for _, d := range p.Skills {
		if absDir := existingDir(abs, d); absDir != "" {
			c.SkillDirs = append(c.SkillDirs, absDir)
		}
	}
	for _, d := range p.Commands {
		if absDir := existingDir(abs, d); absDir != "" {
			c.CommandDirs = append(c.CommandDirs, absDir)
		}
	}
	if f := existingFile(abs, p.Hooks); f != "" {
		c.HooksFile = f
	}
	if f := existingFile(abs, p.MCP); f != "" {
		c.MCPFile = f
	}
	return c, nil
}

func existingDir(root, rel string) string {
	abs, err := containPath(root, rel)
	if err != nil {
		return ""
	}
	if fi, err := os.Stat(abs); err == nil && fi.IsDir() {
		return abs
	}
	return ""
}

func existingFile(root, rel string) string {
	abs, err := containPath(root, rel)
	if err != nil {
		return ""
	}
	if fi, err := os.Stat(abs); err == nil && !fi.IsDir() {
		return abs
	}
	return ""
}
