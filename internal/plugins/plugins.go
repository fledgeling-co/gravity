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
	"os"
	"path/filepath"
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
	Name    string             `json:"name"`
	Plugins []MarketplaceEntry `json:"plugins"`
}

// MarketplaceEntry lists one plugin and where to fetch it, relative to the
// marketplace root.
type MarketplaceEntry struct {
	Name   string `json:"name"`
	Source string `json:"source"` // path relative to the marketplace root, e.g. ./plugins/foo
}

const (
	pluginDir      = ".gravity-plugin"
	pluginManifest = "plugin.json"
	marketManifest = "marketplace.json"
)

// ReadMarketplaceManifest reads a marketplace's manifest from its root dir.
func ReadMarketplaceManifest(root string) (MarketplaceManifest, error) {
	var m MarketplaceManifest
	data, err := os.ReadFile(filepath.Join(root, pluginDir, marketManifest))
	if err != nil {
		return m, err
	}
	return m, json.Unmarshal(data, &m)
}

// ReadPluginManifest reads a plugin's manifest from its root dir, filling defaults
// for the component locations a plugin omits.
func ReadPluginManifest(root string) (PluginManifest, error) {
	var p PluginManifest
	data, err := os.ReadFile(filepath.Join(root, pluginDir, pluginManifest))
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
// ship contributes nothing for it rather than erroring.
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
		if abs := existingDir(root, d); abs != "" {
			c.SkillDirs = append(c.SkillDirs, abs)
		}
	}
	for _, d := range p.Commands {
		if abs := existingDir(root, d); abs != "" {
			c.CommandDirs = append(c.CommandDirs, abs)
		}
	}
	if f := existingFile(root, p.Hooks); f != "" {
		c.HooksFile = f
	}
	if f := existingFile(root, p.MCP); f != "" {
		c.MCPFile = f
	}
	return c, nil
}

func existingDir(root, rel string) string {
	abs := filepath.Join(root, rel)
	if fi, err := os.Stat(abs); err == nil && fi.IsDir() {
		return abs
	}
	return ""
}

func existingFile(root, rel string) string {
	abs := filepath.Join(root, rel)
	if fi, err := os.Stat(abs); err == nil && !fi.IsDir() {
		return abs
	}
	return ""
}
