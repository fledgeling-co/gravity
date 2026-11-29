package config

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Configurations manages the set of named profiles and which is active (CFG-2),
// like `gcloud config configurations`. The active name is persisted in
// ConfigDir()/active_config so it survives across runs.

const activeFile = "active_config"
const defaultConfigName = "default"

// activePath is where the active configuration name is stored.
func activePath() string { return filepath.Join(ConfigDir(), activeFile) }

// ListConfigurations returns the names of every configuration, sorted (CFG-2).
func ListConfigurations() ([]string, error) {
	entries, err := os.ReadDir(ConfigurationsDir())
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if n := strings.TrimSuffix(e.Name(), ".yaml"); n != e.Name() {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	return names, nil
}

// CreateConfiguration writes a new, empty configuration (CFG-2). It refuses to
// overwrite an existing one.
func CreateConfiguration(name string) error {
	if err := validName(name); err != nil {
		return err
	}
	path := filepath.Join(ConfigurationsDir(), name+".yaml")
	if _, err := os.Stat(path); err == nil {
		return fmt.Errorf("configuration %q already exists", name)
	}
	return Configuration{Name: name, Settings: map[string]string{}}.Save()
}

// ActivateConfiguration sets the active configuration (CFG-2). The configuration
// must exist.
func ActivateConfiguration(name string) error {
	if err := validName(name); err != nil {
		return err
	}
	if _, err := LoadConfiguration(name); err != nil {
		return fmt.Errorf("configuration %q does not exist", name)
	}
	return writeFileAtomic(activePath(), []byte(name+"\n"), 0o700, 0o600)
}

// ActiveConfigurationName returns the active configuration's name, defaulting to
// "default" when none has been activated (CFG-2).
func ActiveConfigurationName() string {
	data, err := os.ReadFile(activePath())
	if err != nil {
		return defaultConfigName
	}
	if n := strings.TrimSpace(string(data)); n != "" && validName(n) == nil {
		return n
	}
	return defaultConfigName
}

// validName keeps a configuration name a safe single path segment without
// control runes or surrounding whitespace.
func validName(name string) error {
	if name == "" || strings.TrimSpace(name) != name || strings.ContainsAny(name, "/\\.") || strings.Contains(name, "..") || hasControlRune(name) {
		return fmt.Errorf("invalid configuration name %q", name)
	}
	return nil
}

func hasControlRune(s string) bool {
	for _, r := range s {
		if r < 0x20 || (r >= 0x7f && r <= 0x9f) {
			return true
		}
	}
	return false
}
