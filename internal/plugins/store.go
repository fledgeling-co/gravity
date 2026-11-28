package plugins

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// The plugin store (§15.2): added marketplaces and installed plugins, persisted
// as JSON. A marketplace source is a local path or a git URL; a git marketplace
// is cloned into a cache dir and updated by pulling (auto-update). Installing a
// plugin records plugin@marketplace; a run resolves every installed plugin's
// contributions.

// Marketplace is an added marketplace.
type Marketplace struct {
	Name   string `json:"name"`
	Source string `json:"source"` // local path or git URL
	Path   string `json:"path"`   // where it lives on disk (clone dir or the local path)
	IsGit  bool   `json:"is_git"`
	Added  string `json:"added"`
}

// Installed is an installed plugin.
type Installed struct {
	Plugin      string `json:"plugin"`
	Marketplace string `json:"marketplace"`
	Root        string `json:"root"` // absolute path to the plugin dir
}

// Store is the persisted plugin state.
type Store struct {
	Marketplaces []Marketplace `json:"marketplaces"`
	Plugins      []Installed   `json:"plugins"`
	AutoUpdate   bool          `json:"auto_update"`

	path     string
	cacheDir string
	now      func() time.Time
}

// LoadStore reads the store at path (empty when missing); cacheDir holds cloned
// marketplaces.
func LoadStore(path, cacheDir string) (*Store, error) {
	s := &Store{path: path, cacheDir: cacheDir, now: time.Now}
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, s); err != nil {
		return nil, err
	}
	s.path, s.cacheDir, s.now = path, cacheDir, time.Now
	return s, nil
}

func (s *Store) save() error {
	sort.Slice(s.Marketplaces, func(i, j int) bool { return s.Marketplaces[i].Name < s.Marketplaces[j].Name })
	sort.Slice(s.Plugins, func(i, j int) bool { return s.Plugins[i].Plugin < s.Plugins[j].Plugin })
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(s.path, data, 0o600)
}

// AddMarketplace adds a marketplace from a source (a local path or a git URL). A
// git source is cloned into the cache; a local path is referenced in place. The
// marketplace's manifest must parse. Returns the marketplace.
func (s *Store) AddMarketplace(ctx context.Context, source string) (Marketplace, error) {
	isGit := strings.HasSuffix(source, ".git") || strings.HasPrefix(source, "http://") ||
		strings.HasPrefix(source, "https://") || strings.HasPrefix(source, "git@")
	var path string
	if isGit {
		name := gitRepoName(source)
		path = filepath.Join(s.cacheDir, name)
		if _, err := os.Stat(path); err == nil {
			_ = gitPull(ctx, path)
		} else if err := gitClone(ctx, source, path); err != nil {
			return Marketplace{}, err
		}
	} else {
		abs, err := filepath.Abs(source)
		if err != nil {
			return Marketplace{}, err
		}
		path = abs
	}
	man, err := ReadMarketplaceManifest(path)
	if err != nil {
		return Marketplace{}, fmt.Errorf("read marketplace manifest: %w", err)
	}
	mk := Marketplace{Name: man.Name, Source: source, Path: path, IsGit: isGit, Added: s.now().UTC().Format(time.RFC3339)}
	out := s.Marketplaces[:0]
	for _, e := range s.Marketplaces {
		if e.Name != mk.Name {
			out = append(out, e)
		}
	}
	s.Marketplaces = append(out, mk)
	return mk, s.save()
}

// Install records a plugin from a marketplace as installed, after confirming the
// marketplace lists it and the plugin dir has a manifest.
func (s *Store) Install(pluginName, marketplaceName string) error {
	mk, ok := s.marketplace(marketplaceName)
	if !ok {
		return fmt.Errorf("no marketplace %q (add it first)", marketplaceName)
	}
	man, err := ReadMarketplaceManifest(mk.Path)
	if err != nil {
		return err
	}
	for _, e := range man.Plugins {
		if e.Name == pluginName {
			root, err := containPath(mk.Path, e.Source)
			if err != nil {
				return fmt.Errorf("plugin %q has unsafe source %q: %w", pluginName, e.Source, err)
			}
			if _, err := ReadPluginManifest(root); err != nil {
				return fmt.Errorf("plugin %q has no valid manifest: %w", pluginName, err)
			}
			out := s.Plugins[:0]
			for _, p := range s.Plugins {
				if !(p.Plugin == pluginName && p.Marketplace == marketplaceName) {
					out = append(out, p)
				}
			}
			s.Plugins = append(out, Installed{Plugin: pluginName, Marketplace: marketplaceName, Root: root})
			return s.save()
		}
	}
	return fmt.Errorf("marketplace %q does not list a plugin %q", marketplaceName, pluginName)
}

// Uninstall removes an installed plugin.
func (s *Store) Uninstall(pluginName string) bool {
	out := s.Plugins[:0]
	found := false
	for _, p := range s.Plugins {
		if p.Plugin == pluginName {
			found = true
			continue
		}
		out = append(out, p)
	}
	s.Plugins = out
	if found {
		_ = s.save()
	}
	return found
}

// Update pulls every git-backed marketplace (auto-update, §15.2). Local-path
// marketplaces are already live. Returns the names updated.
func (s *Store) Update(ctx context.Context) ([]string, error) {
	var updated []string
	for _, mk := range s.Marketplaces {
		if mk.IsGit {
			if err := gitPull(ctx, mk.Path); err != nil {
				return updated, fmt.Errorf("update %s: %w", mk.Name, err)
			}
			updated = append(updated, mk.Name)
		}
	}
	return updated, nil
}

// SetAutoUpdate toggles auto-update-on-start.
func (s *Store) SetAutoUpdate(on bool) error { s.AutoUpdate = on; return s.save() }

// Contributions resolves every installed plugin into its components (§15.2). A
// plugin whose dir is gone is skipped.
func (s *Store) Contributions() []Contribution {
	var out []Contribution
	for _, p := range s.Plugins {
		if c, err := Resolve(p.Root); err == nil {
			out = append(out, c)
		}
	}
	return out
}

func (s *Store) marketplace(name string) (Marketplace, bool) {
	for _, m := range s.Marketplaces {
		if m.Name == name {
			return m, true
		}
	}
	return Marketplace{}, false
}

// containPath resolves rel inside base and rejects absolute paths, `..`
// escapes, and symlinks pointing outside base.
func containPath(base, rel string) (string, error) {
	if strings.TrimSpace(rel) == "" {
		return "", fmt.Errorf("empty source path")
	}
	if filepath.IsAbs(rel) {
		return "", fmt.Errorf("source must be relative to the marketplace root")
	}
	baseAbs, err := filepath.Abs(base)
	if err != nil {
		return "", err
	}
	baseReal := baseAbs
	if r, err := filepath.EvalSymlinks(baseAbs); err == nil {
		baseReal = r
	}
	cand := filepath.Join(baseAbs, filepath.Clean(rel))
	if !withinDir(baseAbs, cand) {
		return "", fmt.Errorf("source escapes marketplace root")
	}
	if candReal, err := filepath.EvalSymlinks(cand); err == nil {
		if !withinDir(baseReal, candReal) {
			return "", fmt.Errorf("source symlink escapes marketplace root")
		}
		return candReal, nil
	}
	return cand, nil
}

func withinDir(base, target string) bool {
	r, err := filepath.Rel(base, target)
	if err != nil {
		return false
	}
	return r == "." || (r != ".." && !strings.HasPrefix(r, ".."+string(filepath.Separator)))
}

func gitRepoName(url string) string {
	base := strings.TrimRight(url, "/")
	if i := strings.LastIndex(base, "/"); i >= 0 {
		base = base[i+1:]
	}
	base = strings.TrimSuffix(base, ".git")
	base = filepath.Base(base)
	if base == "" || base == "." || base == ".." {
		return "marketplace"
	}
	return base
}

func gitClone(ctx context.Context, url, dest string) error {
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, "git", "clone", "--depth", "1", url, dest)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("git clone: %w: %s", err, out)
	}
	return nil
}

func gitPull(ctx context.Context, dir string) error {
	cmd := exec.CommandContext(ctx, "git", "-C", dir, "pull", "--ff-only")
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("git pull: %w: %s", err, out)
	}
	return nil
}
