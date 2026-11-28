// Config persistence and named configurations (CFG-2, CLI-8, SEC-1). Config lives
// under XDG: ~/.config/gravity/configurations/<name>.yaml and policy.yaml, with
// per-repo overrides in .gravity/. A configuration is a profile — a named set of
// settings plus the default account (AUTH-12) and model (MODEL-11) — like
// `gcloud config configurations`. No file Gravity writes ever contains a
// credential: a secret-shaped value is refused on write (SEC-1).
package config

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/fledgeling-co/gravity/internal/errs"
)

// ConfigDir is the Gravity config root, honouring XDG_CONFIG_HOME (CLI-8).
func ConfigDir() string {
	if x := os.Getenv("XDG_CONFIG_HOME"); x != "" {
		return filepath.Join(x, "gravity")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "gravity")
}

// ConfigurationsDir holds the named configuration files (CLI-8).
func ConfigurationsDir() string { return filepath.Join(ConfigDir(), "configurations") }

// RepoOverrideDir is the per-repo override directory (CLI-8).
func RepoOverrideDir(repoRoot string) string { return filepath.Join(repoRoot, ".gravity") }

// Configuration is a named profile (CFG-2). Account and Model are the reserved
// keys that name the default account (AUTH-12) and model (MODEL-11); Settings are
// the remaining config keys.
type Configuration struct {
	Name     string
	Account  string
	Model    string
	Settings map[string]string
}

// reserved keys in a configuration file.
const (
	keyAccount = "account"
	keyModel   = "model"
)

// Marshal renders a configuration as flat YAML (sorted, one `key: value` per
// line). It refuses a secret-shaped value (SEC-1), so a credential can never be
// serialised into a config file.
func (c Configuration) Marshal() ([]byte, error) {
	m := map[string]string{}
	for k, v := range c.Settings {
		m[k] = v
	}
	if c.Account != "" {
		m[keyAccount] = c.Account
	}
	if c.Model != "" {
		m[keyModel] = c.Model
	}
	for k, v := range m {
		if LooksLikeSecret(v) {
			return nil, errs.New(errs.ReasonSecretInConfig,
				"value for "+k+" looks like a secret and must not be written to config",
				map[string]string{"key": k})
		}
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString("# gravity configuration: " + c.Name + "\n")
	for _, k := range keys {
		b.WriteString(k + ": " + quoteYAML(m[k]) + "\n")
	}
	return []byte(b.String()), nil
}

// ParseConfiguration parses flat YAML into a configuration (CFG-2). Unknown lines
// that are not `key: value` are an error rather than a silent skip.
func ParseConfiguration(name string, data []byte) (Configuration, error) {
	c := Configuration{Name: name, Settings: map[string]string{}}
	for i, raw := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			return Configuration{}, fmt.Errorf("configuration %s line %d is not key: value", name, i+1)
		}
		k, v = strings.TrimSpace(k), unquoteYAML(strings.TrimSpace(v))
		switch k {
		case keyAccount:
			c.Account = v
		case keyModel:
			c.Model = v
		default:
			c.Settings[k] = v
		}
	}
	return c, nil
}

// Save writes a configuration to its file, creating the directory (CFG-2). The
// secret guard in Marshal runs first (SEC-1).
func (c Configuration) Save() error {
	data, err := c.Marshal()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(ConfigurationsDir(), 0o700); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(ConfigurationsDir(), c.Name+".yaml"), data, 0o600)
}

// LoadConfiguration reads a named configuration from disk (CFG-2).
func LoadConfiguration(name string) (Configuration, error) {
	data, err := os.ReadFile(filepath.Join(ConfigurationsDir(), name+".yaml"))
	if err != nil {
		return Configuration{}, err
	}
	return ParseConfiguration(name, data)
}

// ApplyTo loads a configuration's settings into a resolver's user layer (CFG-2),
// so `--config <name>` selects a profile for a command. Invalid values are
// refused by Set, not silently stored.
func (c Configuration) ApplyTo(r *Resolver) error {
	for k, v := range c.Settings {
		if err := r.Set(k, v); err != nil {
			return err
		}
	}
	return nil
}

func quoteYAML(v string) string {
	if v == "" || strings.ContainsAny(v, ":#\"' ") {
		return `"` + strings.ReplaceAll(v, `"`, `\"`) + `"`
	}
	return v
}

func unquoteYAML(v string) string {
	if len(v) >= 2 && v[0] == '"' && v[len(v)-1] == '"' {
		return strings.ReplaceAll(v[1:len(v)-1], `\"`, `"`)
	}
	return v
}
