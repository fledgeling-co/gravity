package mcp

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
)

// Manifest cache (EXT-2). A stdio server's tool list is persisted keyed by a hash
// of its configuration, so a later run declares its tools WITHOUT dialing the
// server at launch — the server is forked only on its first actual tool call.
// This is what lets EXT-2 meet "start on first use, not at launch" while keeping
// the declared tool list fixed for the session (EXT-4): the declarations come
// from the cache, and a re-list on the first real dial updates the cache for the
// NEXT session. HTTP servers never fork, so they are not cached — they are dialed
// and listed normally.

// ManifestKey is the cache key for a server: a hash of the fields that determine
// which tools it serves (name, command, args, and env, order-independent for
// env). A changed command or args produces a new key, so a cache entry never
// describes a different server.
func ManifestKey(s ServerConfig) string {
	h := sha256.New()
	fmt.Fprintf(h, "name=%s\x00transport=%s\x00command=%s\x00url=%s\x00", s.Name, s.Transport, s.Command, s.URL)
	for _, a := range s.Args {
		fmt.Fprintf(h, "arg=%s\x00", a)
	}
	keys := make([]string, 0, len(s.Env))
	for k := range s.Env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		fmt.Fprintf(h, "env=%s=%s\x00", k, s.Env[k])
	}
	if len(s.Headers) > 0 {
		hkeys := make([]string, 0, len(s.Headers))
		for k := range s.Headers {
			hkeys = append(hkeys, k)
		}
		sort.Strings(hkeys)
		for _, k := range hkeys {
			fmt.Fprintf(h, "hdr=%s=%s\x00", k, s.Headers[k])
		}
	}
	return hex.EncodeToString(h.Sum(nil))[:32]
}

// manifestFile is where a server's cached tool list lives.
func manifestFile(dir, key string) string {
	return filepath.Join(dir, "mcp-manifests", key+".json")
}

// LoadManifest reads a server's cached tool list; ok is false when none exists
// or when the server is disabled (MCP-1).
func LoadManifest(dir string, s ServerConfig) (tools []ToolDef, ok bool) {
	if s.Disabled {
		return nil, false
	}
	data, err := os.ReadFile(manifestFile(dir, ManifestKey(s)))
	if err != nil {
		return nil, false
	}
	if json.Unmarshal(data, &tools) != nil {
		return nil, false
	}
	return tools, true
}

// SaveManifest writes a server's tool list atomically to the cache (0600).
func SaveManifest(dir string, s ServerConfig, tools []ToolDef) error {
	data, err := json.MarshalIndent(tools, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	path := manifestFile(dir, ManifestKey(s))
	parent := filepath.Dir(path)
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(parent, ".mcp-manifest-*.tmp")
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
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}
