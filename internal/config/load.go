package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/fledgeling-co/gravity/internal/errs"
)

// Loading and writing the settings files (CFG-1, CFG-2). One resolver carries
// every layer: command-line flags, GRAVITY_* environment variables, the repo
// file .gravity/settings.yaml, the user's active (or --config) configuration
// file, then the built-in default. Writes go to exactly one file, through the
// same validation a read applies, so a value that would be refused at read time
// is never written.

// RepoSettingsPath is the repo layer's file (CFG-1).
func RepoSettingsPath(repoRoot string) string {
	return filepath.Join(RepoOverrideDir(repoRoot), "settings.yaml")
}

// Load builds the resolver for a command run in repoRoot. configName selects a
// configuration for this command (--config); "" uses the active one. The
// problems it returns are values it refused — an unknown key, a value outside
// its enum, a secret — named so the caller can report them; a refused value
// never takes effect. A --config naming a configuration that does not exist is
// an error, because running on silently different settings is worse than
// stopping.
func Load(repoRoot, configName string) (*Resolver, []error) {
	r := New().WithEnv(os.Getenv)
	var problems []error

	name := configName
	if name == "" {
		name = ActiveConfigurationName()
	}
	cfg, err := LoadConfiguration(name)
	switch {
	case err == nil:
		if cfg.Model != "" {
			if e := r.Set("model.default", cfg.Model); e != nil {
				problems = append(problems, fmt.Errorf("configuration %s: %w", name, e))
			}
		}
		for k, v := range cfg.Settings {
			if e := r.Set(k, v); e != nil {
				problems = append(problems, fmt.Errorf("configuration %s: %w", name, e))
			}
		}
	case errors.Is(err, fs.ErrNotExist) && configName == "":
		// No file for the active configuration yet: every key takes its default.
	default:
		problems = append(problems, fmt.Errorf("configuration %q: %w", name, err))
	}

	if repoRoot != "" {
		safePath, pathErr := containedRepoSettingsPath(repoRoot, false)
		var data []byte
		var err error
		if pathErr != nil {
			err = pathErr
		} else {
			data, err = os.ReadFile(safePath)
		}
		switch {
		case err == nil:
			rc, perr := ParseConfiguration("repo", data)
			if perr != nil {
				problems = append(problems, fmt.Errorf("%s: %w", RepoSettingsPath(repoRoot), perr))
				break
			}
			if rc.Account != "" {
				// A repository ships with the code under work, so it is untrusted: it
				// may not choose which account a run spends.
				problems = append(problems, fmt.Errorf("%s: account cannot be set by a repository", RepoSettingsPath(repoRoot)))
			}
			if rc.Model != "" {
				if e := r.SetRepoChecked("model.default", rc.Model); e != nil {
					problems = append(problems, fmt.Errorf("%s: %w", RepoSettingsPath(repoRoot), e))
				}
			}
			for k, v := range rc.Settings {
				if e := r.SetRepoChecked(k, v); e != nil {
					problems = append(problems, fmt.Errorf("%s: %w", RepoSettingsPath(repoRoot), e))
				}
			}
		case !errors.Is(err, fs.ErrNotExist):
			problems = append(problems, fmt.Errorf("%s: %w", RepoSettingsPath(repoRoot), err))
		}
	}
	return r, problems
}

// WriteUser sets key to value in a configuration file (configName, or the active
// one), creating the file if needed (CFG-1: `gty config set` writes the user
// layer). model.default is stored as the configuration's model.
func WriteUser(configName, key, value string) error {
	if err := New().Set(key, value); err != nil { // the read-time validation, applied before writing
		return err
	}
	cfg, err := loadOrNew(configName)
	if err != nil {
		return err
	}
	if key == "model.default" {
		cfg.Model = value
	} else {
		cfg.Settings[key] = value
	}
	return cfg.Save()
}

// UnsetUser removes key from a configuration file, so it falls back to the next
// layer (CFG-1).
func UnsetUser(configName, key string) error {
	if _, ok := registry[key]; !ok {
		return New().Set(key, "") // the unknown-key error
	}
	cfg, err := loadOrNew(configName)
	if err != nil {
		return err
	}
	if key == "model.default" {
		cfg.Model = ""
	}
	delete(cfg.Settings, key)
	return cfg.Save()
}

// WriteRepo sets key in the repo file .gravity/settings.yaml (`gty config set
// --repo`). A sensitive key can be written, but it only takes effect where it is
// stricter than the user's own value (CFG-3).
func WriteRepo(repoRoot, key, value string) error {
	if err := New().SetRepoChecked(key, value); err != nil {
		return err
	}
	cfg, err := loadRepo(repoRoot)
	if err != nil {
		return err
	}
	if key == "model.default" {
		cfg.Model = value
	} else {
		cfg.Settings[key] = value
	}
	return saveRepo(repoRoot, cfg)
}

// UnsetRepo removes key from the repo file.
func UnsetRepo(repoRoot, key string) error {
	if _, ok := registry[key]; !ok {
		return New().Set(key, "")
	}
	cfg, err := loadRepo(repoRoot)
	if err != nil {
		return err
	}
	if key == "model.default" {
		cfg.Model = ""
	}
	delete(cfg.Settings, key)
	return saveRepo(repoRoot, cfg)
}

func loadOrNew(configName string) (Configuration, error) {
	name := configName
	if name == "" {
		name = ActiveConfigurationName()
	}
	if err := validName(name); err != nil {
		return Configuration{}, err
	}
	cfg, err := LoadConfiguration(name)
	if errors.Is(err, fs.ErrNotExist) {
		if configName != "" && name != defaultConfigName {
			return Configuration{}, fmt.Errorf("configuration %q does not exist; create it with gty config configurations create %s", name, name)
		}
		return Configuration{Name: name, Settings: map[string]string{}}, nil
	}
	return cfg, err
}

func loadRepo(repoRoot string) (Configuration, error) {
	safePath, err := containedRepoSettingsPath(repoRoot, false)
	if errors.Is(err, fs.ErrNotExist) {
		return Configuration{Name: "repo", Settings: map[string]string{}}, nil
	}
	if err != nil {
		return Configuration{}, err
	}
	data, err := os.ReadFile(safePath)
	if errors.Is(err, fs.ErrNotExist) {
		return Configuration{Name: "repo", Settings: map[string]string{}}, nil
	}
	if err != nil {
		return Configuration{}, err
	}
	return ParseConfiguration("repo", data)
}

func saveRepo(repoRoot string, cfg Configuration) error {
	safePath, err := containedRepoSettingsPath(repoRoot, true)
	if err != nil {
		return err
	}
	data, err := cfg.Marshal()
	if err != nil {
		return err
	}
	return writeFileAtomic(safePath, data, 0o755, 0o644)
}

// containedRepoSettingsPath verifies that .gravity and .gravity/settings.yaml
// stay strictly within EvalSymlinks(repoRoot) and refuses symlinks on write.
func containedRepoSettingsPath(repoRoot string, forWrite bool) (string, error) {
	repoAbs, err := filepath.Abs(repoRoot)
	if err != nil {
		return "", err
	}
	repoReal, err := filepath.EvalSymlinks(repoAbs)
	if err != nil {
		return "", err
	}
	overrideDir := RepoOverrideDir(repoReal)
	if lfi, lerr := os.Lstat(overrideDir); lerr == nil {
		if forWrite && lfi.Mode()&os.ModeSymlink != 0 {
			return "", errs.New(errs.ReasonPathOutsideWorkspace,
				"refusing to write repo config through symlinked .gravity directory",
				map[string]string{"path": overrideDir})
		}
		dirReal, derr := filepath.EvalSymlinks(overrideDir)
		if derr != nil || !withinDir(repoReal, dirReal) {
			return "", errs.New(errs.ReasonPathOutsideWorkspace,
				".gravity directory escapes repository root",
				map[string]string{"path": overrideDir})
		}
	} else if !errors.Is(lerr, fs.ErrNotExist) {
		return "", lerr
	} else if !forWrite {
		return "", fs.ErrNotExist
	}

	settingsPath := RepoSettingsPath(repoReal)
	if lfi, lerr := os.Lstat(settingsPath); lerr == nil {
		if forWrite && lfi.Mode()&os.ModeSymlink != 0 {
			return "", errs.New(errs.ReasonPathOutsideWorkspace,
				"refusing to write repo config through symlinked settings.yaml",
				map[string]string{"path": settingsPath})
		}
		fileReal, ferr := filepath.EvalSymlinks(settingsPath)
		if ferr != nil || !withinDir(repoReal, fileReal) {
			return "", errs.New(errs.ReasonPathOutsideWorkspace,
				".gravity/settings.yaml escapes repository root",
				map[string]string{"path": settingsPath})
		}
		return fileReal, nil
	} else if !errors.Is(lerr, fs.ErrNotExist) {
		return "", lerr
	} else if !forWrite {
		return "", fs.ErrNotExist
	}
	return settingsPath, nil
}

func withinDir(base, target string) bool {
	rel, err := filepath.Rel(base, target)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}
