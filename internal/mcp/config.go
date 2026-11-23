package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
)

// MCP server configuration (§15.1, EXT-1). Servers are declared in a JSON file so
// `gty mcp add/remove/list` manage them and a run connects to them. No secret is
// stored here — an HTTP server's auth header value is a keyring reference or an
// env var name, never the token itself (SEC-1).

// ServerConfig is one configured MCP server.
type ServerConfig struct {
	Name      string            `json:"name"`
	Transport Transport         `json:"transport"`         // "stdio" or "http"
	Command   string            `json:"command,omitempty"` // stdio
	Args      []string          `json:"args,omitempty"`    // stdio
	URL       string            `json:"url,omitempty"`     // http
	Env       map[string]string `json:"env,omitempty"`     // stdio env (names→values; no secrets)
}

// Config is the set of configured servers.
type Config struct {
	Servers []ServerConfig `json:"servers"`
}

// LoadConfig reads the MCP config at path; a missing file is an empty config.
func LoadConfig(path string) (*Config, error) {
	c := &Config{}
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return c, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, c); err != nil {
		return nil, err
	}
	return c, nil
}

// Save writes the config to path (0600), creating the directory.
func (c *Config) Save(path string) error {
	sort.Slice(c.Servers, func(i, j int) bool { return c.Servers[i].Name < c.Servers[j].Name })
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o600)
}

// AddServer adds or replaces a server, validating the transport's required fields.
func (c *Config) AddServer(s ServerConfig) error {
	switch s.Transport {
	case Stdio:
		if s.Command == "" {
			return fmt.Errorf("a stdio MCP server needs a command")
		}
	case HTTP:
		if s.URL == "" {
			return fmt.Errorf("an http MCP server needs a url")
		}
	default:
		return fmt.Errorf("unknown transport %q (use stdio or http)", s.Transport)
	}
	out := c.Servers[:0]
	for _, e := range c.Servers {
		if e.Name != s.Name {
			out = append(out, e)
		}
	}
	c.Servers = append(out, s)
	return nil
}

// RemoveServer removes a server by name, reporting whether it existed.
func (c *Config) RemoveServer(name string) bool {
	out := c.Servers[:0]
	found := false
	for _, e := range c.Servers {
		if e.Name == name {
			found = true
			continue
		}
		out = append(out, e)
	}
	c.Servers = out
	return found
}

// DialServer connects to a configured server: stdio spawns the process with its
// env (names→values) layered over the caller's base env; http connects to the URL.
func DialServer(ctx context.Context, s ServerConfig, baseEnv []string) (Client, error) {
	switch s.Transport {
	case HTTP:
		return DialHTTP(s.URL), nil
	case Stdio:
		env := append([]string{}, baseEnv...)
		for k, v := range s.Env {
			env = append(env, k+"="+v)
		}
		return DialStdio(ctx, s.Command, s.Args, env)
	default:
		return nil, fmt.Errorf("unknown transport %q", s.Transport)
	}
}
