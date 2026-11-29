package plugins

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// The plugin store (§15.2, EXT-12): added marketplaces and installed plugins,
// persisted as JSON. A marketplace source is a local path or a git URL; a git
// marketplace is sparsely cloned into a cache dir and updated by pulling
// (auto-update). Installing a plugin records plugin@marketplace, its enabled
// state, and its installed commit SHA; a run resolves every enabled installed
// plugin's contributions.

// Marketplace is an added marketplace.
type Marketplace struct {
	Name   string `json:"name"`
	Source string `json:"source"` // local path or git URL
	Path   string `json:"path"`   // where it lives on disk (clone dir or the local path)
	IsGit  bool   `json:"is_git"`
	Sparse bool   `json:"sparse,omitempty"`
	Added  string `json:"added"`
}

// Installed is an installed plugin.
type Installed struct {
	Plugin      string `json:"plugin"`
	Marketplace string `json:"marketplace"`
	Root        string `json:"root"` // absolute path to the plugin dir
	Enabled     bool   `json:"enabled"`
	CommitSHA   string `json:"commit_sha,omitempty"`
}

// UnmarshalJSON defaults Enabled to true when reading legacy store files that
// predate the enabled field.
func (in *Installed) UnmarshalJSON(data []byte) error {
	type rawInstalled struct {
		Plugin      string `json:"plugin"`
		Marketplace string `json:"marketplace"`
		Root        string `json:"root"`
		Enabled     *bool  `json:"enabled"`
		CommitSHA   string `json:"commit_sha,omitempty"`
	}
	var raw rawInstalled
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	in.Plugin = raw.Plugin
	in.Marketplace = raw.Marketplace
	in.Root = raw.Root
	in.CommitSHA = raw.CommitSHA
	if raw.Enabled == nil {
		in.Enabled = true
	} else {
		in.Enabled = *raw.Enabled
	}
	return nil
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
	sort.Slice(s.Plugins, func(i, j int) bool {
		if s.Plugins[i].Plugin != s.Plugins[j].Plugin {
			return s.Plugins[i].Plugin < s.Plugins[j].Plugin
		}
		return s.Plugins[i].Marketplace < s.Plugins[j].Marketplace
	})
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".plugins-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, s.path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// AddMarketplace adds a marketplace from a source (a local path or a git URL). A
// git source is sparsely cloned into the cache (`--filter=blob:none --sparse`);
// a local path is referenced in place. The marketplace's manifest must parse.
func (s *Store) AddMarketplace(ctx context.Context, source string) (Marketplace, error) {
	isGit := isGitSource(source)
	var path string
	var sparse bool
	clonedFresh := false
	if isGit {
		if err := validateGitURL(source); err != nil {
			return Marketplace{}, err
		}
		path = s.gitMarketplaceCachePath(ctx, source)
		if _, err := os.Stat(path); err == nil {
			if err := gitPull(ctx, path); err != nil {
				return Marketplace{}, err
			}
			sparse = gitIsSparse(ctx, path)
		} else {
			if err := gitCloneSparse(ctx, source, path); err != nil {
				return Marketplace{}, err
			}
			sparse = true
			clonedFresh = true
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
		if clonedFresh {
			_ = os.RemoveAll(path)
		}
		return Marketplace{}, fmt.Errorf("read marketplace manifest: %w", err)
	}
	mk := Marketplace{
		Name:   man.Name,
		Source: source,
		Path:   path,
		IsGit:  isGit,
		Sparse: sparse,
		Added:  s.now().UTC().Format(time.RFC3339),
	}
	// Refuse silently hijacking an existing registered marketplace from a
	// different source URL/path.
	for _, e := range s.Marketplaces {
		if e.Name == mk.Name && !sameMarketplaceSource(e, mk) {
			if clonedFresh {
				_ = os.RemoveAll(path)
			}
			return Marketplace{}, fmt.Errorf("marketplace %q is already registered from a different source (%s)", mk.Name, e.Source)
		}
	}
	out := s.Marketplaces[:0]
	for _, e := range s.Marketplaces {
		if e.Name != mk.Name {
			out = append(out, e)
		}
	}
	s.Marketplaces = append(out, mk)
	return mk, s.save()
}

func sameMarketplaceSource(a, b Marketplace) bool {
	if a.IsGit != b.IsGit {
		return false
	}
	if a.IsGit {
		return strings.TrimSpace(a.Source) == strings.TrimSpace(b.Source)
	}
	ap, err1 := filepath.Abs(a.Path)
	bp, err2 := filepath.Abs(b.Path)
	if err1 == nil && err2 == nil {
		return filepath.Clean(ap) == filepath.Clean(bp)
	}
	return filepath.Clean(a.Source) == filepath.Clean(b.Source)
}

func shortSourceHash(source string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(source)))
	return hex.EncodeToString(sum[:])[:12]
}

// gitMarketplaceCachePath returns the cache directory for a git marketplace
// URL. It uses `<cacheDir>/<repoName>` when unused or already tracking the same
// source URL (preserving predictable paths for callers and existing installs),
// and automatically switches to `<cacheDir>/<repoName>-<shortSHA256(source)>`
// whenever `<repoName>` is occupied by a different repository or non-matching
// path so two distinct repos sharing a basename never collide.
func (s *Store) gitMarketplaceCachePath(ctx context.Context, source string) string {
	srcTrim := strings.TrimSpace(source)
	baseName := gitRepoName(srcTrim)
	primary := filepath.Join(s.cacheDir, baseName)
	hashed := filepath.Join(s.cacheDir, baseName+"-"+shortSourceHash(srcTrim))

	// If another registered marketplace already owns primary with a different source, use hashed.
	for _, m := range s.Marketplaces {
		if filepath.Clean(m.Path) == filepath.Clean(primary) && strings.TrimSpace(m.Source) != srcTrim {
			return hashed
		}
	}
	if _, err := os.Lstat(primary); err == nil {
		// Existing entry on disk: only reuse primary if it is a non-symlink git clone of the exact same origin.
		if lfi, lerr := os.Lstat(primary); lerr == nil && lfi.Mode()&os.ModeSymlink == 0 && gitRemoteOriginURL(ctx, primary) == srcTrim {
			return primary
		}
		return hashed
	}
	return primary
}

// RemoveMarketplace removes a registered marketplace and any installed plugins
// belonging to it. For git-backed marketplaces cloned inside cacheDir, the
// cached clone directory is also removed safely.
func (s *Store) RemoveMarketplace(name string) error {
	var target Marketplace
	found := false
	outM := make([]Marketplace, 0, len(s.Marketplaces))
	for _, m := range s.Marketplaces {
		if m.Name == name {
			target = m
			found = true
			continue
		}
		outM = append(outM, m)
	}
	if !found {
		return fmt.Errorf("no marketplace %q registered", name)
	}
	s.Marketplaces = outM

	outP := make([]Installed, 0, len(s.Plugins))
	for _, p := range s.Plugins {
		if p.Marketplace == name {
			continue
		}
		outP = append(outP, p)
	}
	s.Plugins = outP

	if target.IsGit && s.cacheDir != "" && target.Path != "" {
		cacheAbs, err1 := filepath.Abs(s.cacheDir)
		pathAbs, err2 := filepath.Abs(target.Path)
		if err1 == nil && err2 == nil && pathAbs != cacheAbs && withinDir(cacheAbs, pathAbs) {
			cacheReal := cacheAbs
			if cr, err := filepath.EvalSymlinks(cacheAbs); err == nil {
				cacheReal = cr
			}
			// Verify no intermediate or leaf symlink redirects removal outside cacheReal.
			if parentReal, perr := filepath.EvalSymlinks(filepath.Dir(pathAbs)); perr == nil && withinDir(cacheReal, parentReal) {
				if lfi, lerr := os.Lstat(pathAbs); lerr == nil && lfi.Mode()&os.ModeSymlink == 0 {
					safePath := filepath.Join(parentReal, filepath.Base(pathAbs))
					if safePath != cacheReal && withinDir(cacheReal, safePath) {
						_ = os.RemoveAll(safePath)
					}
				}
			}
		}
	}
	return s.save()
}

// Install records a plugin from a marketplace as installed (enabled by default),
// materializing its subtree if the marketplace uses sparse checkout and
// confirming the plugin dir is contained and has a valid manifest.
func (s *Store) Install(pluginName, marketplaceName string) error {
	return s.InstallContext(context.Background(), pluginName, marketplaceName)
}

// InstallContext installs a plugin from a marketplace with context cancellation
// for any git sparse-checkout operations.
func (s *Store) InstallContext(ctx context.Context, pluginName, marketplaceName string) error {
	mk, ok := s.marketplace(marketplaceName)
	if !ok {
		return fmt.Errorf("no marketplace %q (add it first)", marketplaceName)
	}
	man, err := ReadMarketplaceManifest(mk.Path)
	if err != nil {
		return err
	}
	for _, e := range man.Plugins {
		if e.Name != pluginName {
			continue
		}
		// Validate path containment BEFORE any git sparse-checkout command.
		if _, err := containPath(mk.Path, e.Source); err != nil {
			return fmt.Errorf("plugin %q has unsafe source %q: %w", pluginName, e.Source, err)
		}
		if mk.IsGit && (mk.Sparse || gitIsSparse(ctx, mk.Path)) {
			if err := gitSparseAdd(ctx, mk.Path, e.Source); err != nil {
				return fmt.Errorf("materialize sparse plugin %q: %w", pluginName, err)
			}
		}
		// Re-validate AFTER materialization to catch symlinks escaping the root.
		root, err := containPath(mk.Path, e.Source)
		if err != nil {
			return fmt.Errorf("plugin %q has unsafe source %q: %w", pluginName, e.Source, err)
		}
		if _, err := ReadPluginManifest(root); err != nil {
			return fmt.Errorf("plugin %q has no valid manifest: %w", pluginName, err)
		}
		sha := ""
		if mk.IsGit {
			sha = gitHeadSHA(ctx, mk.Path)
		}
		out := s.Plugins[:0]
		for _, p := range s.Plugins {
			if !(p.Plugin == pluginName && p.Marketplace == marketplaceName) {
				out = append(out, p)
			}
		}
		s.Plugins = append(out, Installed{
			Plugin:      pluginName,
			Marketplace: marketplaceName,
			Root:        root,
			Enabled:     true,
			CommitSHA:   sha,
		})
		return s.save()
	}
	return fmt.Errorf("marketplace %q does not list a plugin %q", marketplaceName, pluginName)
}

// Uninstall removes an installed plugin by name or name@marketplace. Returns
// false if the plugin was not found OR if persisting plugins.json failed (in
// which case the in-memory removal is rolled back). Callers needing the exact
// persistence error should use UninstallPlugin.
func (s *Store) Uninstall(pluginName string) bool {
	removed, err := s.UninstallPlugin(pluginName)
	return removed && err == nil
}

// UninstallPlugin removes an installed plugin by name or name@marketplace and
// propagates any persistence error (rolling back in-memory state on save error).
func (s *Store) UninstallPlugin(pluginName string) (bool, error) {
	name, market := splitPluginRef(pluginName)
	prev := append([]Installed(nil), s.Plugins...)
	out := make([]Installed, 0, len(s.Plugins))
	found := false
	for _, p := range s.Plugins {
		if p.Plugin == name && (market == "" || p.Marketplace == market) {
			found = true
			continue
		}
		out = append(out, p)
	}
	if !found {
		return false, nil
	}
	s.Plugins = out
	if err := s.save(); err != nil {
		s.Plugins = prev
		return false, err
	}
	return true, nil
}

// SetEnabled enables or disables an installed plugin without uninstalling it.
// Disabled plugins are excluded from Contributions().
func (s *Store) SetEnabled(pluginName string, enabled bool) error {
	name, market := splitPluginRef(pluginName)
	found := false
	for i := range s.Plugins {
		if s.Plugins[i].Plugin == name && (market == "" || s.Plugins[i].Marketplace == market) {
			s.Plugins[i].Enabled = enabled
			found = true
		}
	}
	if !found {
		return fmt.Errorf("plugin %q is not installed", pluginName)
	}
	return s.save()
}

// FindInstalled looks up an installed plugin by name or name@marketplace.
func (s *Store) FindInstalled(nameOrRef string) (Installed, bool) {
	name, market := splitPluginRef(nameOrRef)
	for _, p := range s.Plugins {
		if p.Plugin == name && (market == "" || p.Marketplace == market) {
			return p, true
		}
	}
	return Installed{}, false
}

// Update pulls every git-backed marketplace (auto-update, §15.2) and refreshes
// installed commit SHAs, re-verifying that every installed plugin root still
// resolves inside its registered marketplace directory. Local-path marketplaces
// are already live. Returns the names updated.
func (s *Store) Update(ctx context.Context) ([]string, error) {
	var updated []string
	shaChanged := false
	for _, mk := range s.Marketplaces {
		if !mk.IsGit {
			continue
		}
		if err := gitPull(ctx, mk.Path); err != nil {
			if shaChanged {
				_ = s.save()
			}
			return updated, fmt.Errorf("update %s: %w", mk.Name, err)
		}
		if err := s.verifyMarketplacePluginsContained(mk); err != nil {
			if shaChanged {
				_ = s.save()
			}
			return updated, fmt.Errorf("update %s: %w", mk.Name, err)
		}
		updated = append(updated, mk.Name)
		if sha := gitHeadSHA(ctx, mk.Path); sha != "" {
			for i := range s.Plugins {
				if s.Plugins[i].Marketplace == mk.Name && s.Plugins[i].CommitSHA != sha {
					s.Plugins[i].CommitSHA = sha
					shaChanged = true
				}
			}
		}
	}
	if shaChanged {
		if err := s.save(); err != nil {
			return updated, err
		}
	}
	return updated, nil
}

// UpdateMarketplace pulls a single named git-backed marketplace and refreshes
// commit SHAs for plugins installed from it after re-verifying containment.
// Returns true if a git pull ran.
func (s *Store) UpdateMarketplace(ctx context.Context, name string) (bool, error) {
	mk, ok := s.marketplace(name)
	if !ok {
		return false, fmt.Errorf("no marketplace %q registered", name)
	}
	if !mk.IsGit {
		return false, nil
	}
	if err := gitPull(ctx, mk.Path); err != nil {
		return false, fmt.Errorf("update %s: %w", mk.Name, err)
	}
	if err := s.verifyMarketplacePluginsContained(mk); err != nil {
		return true, fmt.Errorf("update %s: %w", mk.Name, err)
	}
	if sha := gitHeadSHA(ctx, mk.Path); sha != "" {
		changed := false
		for i := range s.Plugins {
			if s.Plugins[i].Marketplace == mk.Name && s.Plugins[i].CommitSHA != sha {
				s.Plugins[i].CommitSHA = sha
				changed = true
			}
		}
		if changed {
			if err := s.save(); err != nil {
				return true, err
			}
		}
	}
	return true, nil
}

// SetAutoUpdate toggles auto-update-on-start.
func (s *Store) SetAutoUpdate(on bool) error { s.AutoUpdate = on; return s.save() }

// Contributions resolves every enabled installed plugin into its components
// (§15.2, EXT-12). Disabled plugins, plugins whose dir is gone, and plugins
// whose root no longer resolves inside their registered marketplace are excluded.
func (s *Store) Contributions() []Contribution {
	var out []Contribution
	for _, p := range s.Plugins {
		if !p.Enabled {
			continue
		}
		if mk, ok := s.marketplace(p.Marketplace); ok {
			if err := pluginRootContained(mk.Path, p.Root); err != nil {
				continue
			}
		}
		if c, err := Resolve(p.Root); err == nil {
			out = append(out, c)
		}
	}
	return out
}

func (s *Store) verifyMarketplacePluginsContained(mk Marketplace) error {
	for _, p := range s.Plugins {
		if p.Marketplace != mk.Name {
			continue
		}
		if err := pluginRootContained(mk.Path, p.Root); err != nil {
			return fmt.Errorf("plugin %q root escapes marketplace %q: %w", p.Plugin, mk.Name, err)
		}
	}
	return nil
}

// pluginRootContained verifies via EvalSymlinks that pluginRoot exists and
// stays strictly inside mkPath, catching upstream commits that replace a
// plugin directory with a symlink pointing outside the marketplace.
func pluginRootContained(mkPath, pluginRoot string) error {
	mkAbs, err := filepath.Abs(mkPath)
	if err != nil {
		return err
	}
	mkReal, err := filepath.EvalSymlinks(mkAbs)
	if err != nil {
		return err
	}
	rootAbs, err := filepath.Abs(pluginRoot)
	if err != nil {
		return err
	}
	rootReal, err := filepath.EvalSymlinks(rootAbs)
	if err != nil {
		return err
	}
	if !withinDir(mkReal, rootReal) {
		return fmt.Errorf("resolved root %q escapes marketplace %q", rootReal, mkReal)
	}
	return nil
}

func (s *Store) marketplace(name string) (Marketplace, bool) {
	for _, m := range s.Marketplaces {
		if m.Name == name {
			return m, true
		}
	}
	return Marketplace{}, false
}

func splitPluginRef(ref string) (name, market string) {
	if i := strings.LastIndex(ref, "@"); i > 0 {
		return ref[:i], ref[i+1:]
	}
	return ref, ""
}

// containPath resolves rel inside base and rejects absolute paths, `..`
// escapes, NUL bytes, and symlinks pointing outside base.
func containPath(base, rel string) (string, error) {
	if strings.TrimSpace(rel) == "" {
		return "", fmt.Errorf("empty source path")
	}
	if strings.ContainsRune(rel, '\x00') {
		return "", fmt.Errorf("source path contains NUL byte")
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
	// If cand itself does not exist yet (e.g. before sparse checkout), verify
	// that its nearest existing ancestor does not symlink outside baseReal.
	for ancestor := filepath.Dir(cand); withinDir(baseAbs, ancestor) && ancestor != baseAbs; ancestor = filepath.Dir(ancestor) {
		if ancReal, err := filepath.EvalSymlinks(ancestor); err == nil {
			if !withinDir(baseReal, ancReal) {
				return "", fmt.Errorf("source ancestor symlink escapes marketplace root")
			}
			break
		}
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
