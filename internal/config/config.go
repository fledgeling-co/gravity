// Package config resolves Gravity's settings with one precedence order (CFG-1):
// a command-line flag, then an environment variable, then the repo file, then
// the active user configuration, then the built-in default. Every resolved value
// carries the layer that set it (CFG-4), an unknown key is an error rather than
// silently ignored (CFG-4), and a value that looks like a secret is refused with
// the auth command to use instead (CFG-5, SEC-1).
//
// The registry is the source of truth for which keys exist and their defaults;
// subsystems register their keys here as they land.
package config

import (
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"

	"github.com/lprhodes/gravity/internal/errs"
)

// Layer is a precedence layer, lowest number = highest precedence (CFG-1).
type Layer int

const (
	LayerFlag Layer = iota
	LayerEnv
	LayerRepo
	LayerUser
	LayerDefault
)

func (l Layer) String() string {
	switch l {
	case LayerFlag:
		return "flag"
	case LayerEnv:
		return "env"
	case LayerRepo:
		return "repo"
	case LayerUser:
		return "user"
	default:
		return "default"
	}
}

// Spec describes a known setting (CFG-4): its default and a one-line doc.
type Spec struct {
	Default string
	Doc     string
}

// registry is every known key. An unknown key is an error (CFG-4).
var registry = map[string]Spec{
	"model.default":            {Default: "", Doc: "default model id; empty means the backend's default (MODEL-11)"},
	"thinking.level":           {Default: "medium", Doc: "thinking level: low|medium|high (MODEL-5)"},
	"permission.mode":          {Default: "ask", Doc: "permission mode: plan|ask|accept-edits|auto (§12.2)"},
	"sandbox.mode":             {Default: "auto", Doc: "sandbox: auto|bwrap|partial|host|none (SBX)"},
	"concurrency.max":          {Default: "4", Doc: "max concurrent in-flight model calls (MODEL-13)"},
	"mcp.idle_timeout_minutes": {Default: "10", Doc: "stop idle stdio MCP servers after N minutes (EXT-2)"},
	"budget.tokens":            {Default: "0", Doc: "per-run token budget; 0 is unlimited (MODEL-7)"},
	"budget.dollars":           {Default: "0", Doc: "per-run dollar budget; 0 is unlimited (MODEL-7)"},
	"tui.splash":               {Default: "true", Doc: "play the launch sequence on an interactive start (TUI-19)"},
	"theme":                    {Default: "auto", Doc: "colour theme: auto|light|dark (TUI-3)"},
}

// Register adds a key to the schema. It panics on a duplicate, which is a
// programmer error caught at init.
func Register(key string, spec Spec) {
	if _, dup := registry[key]; dup {
		panic("config: duplicate key " + key)
	}
	registry[key] = spec
}

// Known reports whether key is in the schema.
func Known(key string) bool { _, ok := registry[key]; return ok }

// Keys returns every known key, sorted.
func Keys() []string {
	out := make([]string, 0, len(registry))
	for k := range registry {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Resolved is a value plus the layer that set it (CFG-4).
type Resolved struct {
	Key    string
	Value  string
	Source Layer
}

// Resolver holds the non-default layers. Env is read from the process unless
// overridden (useful for tests). Build one with New and set the file layers.
type Resolver struct {
	flags map[string]string
	repo  map[string]string
	user  map[string]string
	env   func(string) string
}

// New builds a resolver reading the real environment.
func New() *Resolver {
	return &Resolver{
		flags: map[string]string{},
		repo:  map[string]string{},
		user:  map[string]string{},
		env:   os.Getenv,
	}
}

// WithEnv replaces the environment lookup (for tests).
func (r *Resolver) WithEnv(f func(string) string) *Resolver { r.env = f; return r }

// SetFlag, SetRepo, SetUser populate a layer. They do not validate secrets;
// that is Set's job (CFG-5), which is the user-facing write path.
func (r *Resolver) SetFlag(key, val string) { r.flags[key] = val }
func (r *Resolver) SetRepo(key, val string) { r.repo[key] = val }
func (r *Resolver) SetUser(key, val string) { r.user[key] = val }

// EnvKey is the environment variable for a config key: GRAVITY_ + UPPER_SNAKE.
func EnvKey(key string) string {
	return "GRAVITY_" + strings.ToUpper(strings.NewReplacer(".", "_", "-", "_").Replace(key))
}

// Resolve returns the value of key and the layer it came from (CFG-1, CFG-4).
func (r *Resolver) Resolve(key string) (Resolved, error) {
	spec, ok := registry[key]
	if !ok {
		return Resolved{}, errs.New(errs.ReasonUnknownConfigKey, "unknown config key "+key,
			map[string]string{"key": key})
	}
	if v, ok := r.flags[key]; ok {
		return Resolved{key, v, LayerFlag}, nil
	}
	if v := r.env(EnvKey(key)); v != "" {
		return Resolved{key, v, LayerEnv}, nil
	}
	if v, ok := r.repo[key]; ok {
		return Resolved{key, v, LayerRepo}, nil
	}
	if v, ok := r.user[key]; ok {
		return Resolved{key, v, LayerUser}, nil
	}
	return Resolved{key, spec.Default, LayerDefault}, nil
}

// Get is Resolve returning just the value.
func (r *Resolver) Get(key string) (string, error) {
	res, err := r.Resolve(key)
	return res.Value, err
}

// List resolves every known key (CFG-4: the running config is inspectable).
func (r *Resolver) List() ([]Resolved, error) {
	var out []Resolved
	for _, k := range Keys() {
		res, err := r.Resolve(k)
		if err != nil {
			return nil, err
		}
		out = append(out, res)
	}
	return out, nil
}

// secretPatterns match values that must never be stored in config (CFG-5/SEC-1).
var secretPatterns = []*regexp.Regexp{
	regexp.MustCompile(`GOCSPX-[A-Za-z0-9_-]{20,}`),       // Google OAuth client secret
	regexp.MustCompile(`AIza[0-9A-Za-z_\-]{35}`),          // Google API key
	regexp.MustCompile(`\bsk-[A-Za-z0-9]{20,}`),           // OpenAI-style key
	regexp.MustCompile(`ya29\.[0-9A-Za-z_\-]{20,}`),       // Google OAuth access token
	regexp.MustCompile(`(?i)bearer\s+[A-Za-z0-9._\-]{20,}`), // a bearer token
}

// LooksLikeSecret reports whether a value matches a known secret shape (CFG-5).
func LooksLikeSecret(value string) bool {
	for _, re := range secretPatterns {
		if re.MatchString(value) {
			return true
		}
	}
	return false
}

// Set writes a value to the user layer after validating the key and refusing a
// secret value (CFG-4, CFG-5). The caller persists the user layer separately;
// Set updates the in-memory layer and reports what to persist.
func (r *Resolver) Set(key, value string) error {
	if !Known(key) {
		return errs.New(errs.ReasonUnknownConfigKey, "unknown config key "+key,
			map[string]string{"key": key})
	}
	if LooksLikeSecret(value) {
		return errs.New(errs.ReasonSecretInConfig,
			fmt.Sprintf("the value for %s looks like a secret and must not be stored in config", key),
			map[string]string{"key": key})
	}
	r.user[key] = value
	return nil
}
