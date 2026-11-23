package ext

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Hook files (EXT-5, §15.2). A plugin ships its lifecycle hooks as a JSON file —
// hooks/hooks.json by default — mapping each event to the commands to run on it.
// A command marked required fails closed (a timeout or start failure blocks the
// action); an unmarked one is advisory and fails open, the safe default for the
// common case. This is the on-disk shape of what RegisterRequired / Register
// build in memory.

// HookFileEntry is one hook in a hook file.
type HookFileEntry struct {
	Command  string `json:"command"`
	Required bool   `json:"required,omitempty"`
}

// HookFile is the parsed hooks.json: event name → ordered hooks.
type HookFile struct {
	Hooks map[string][]HookFileEntry `json:"hooks"`
}

// LoadHooksInto reads a hook file at path and registers its hooks into h. root is
// the plugin root the file belongs to; a command whose first token is a relative
// path (contains a separator, e.g. ./hooks/check.sh) is resolved against root, not
// the user's working directory — so a plugin's own script runs rather than a
// same-named script that happens to sit in the repo under audit, and a command
// cannot be aimed outside the plugin by a ../ prefix. A bare command (no
// separator, a PATH lookup like "python3") and an absolute path are the plugin
// author's explicit choice and pass through; installing the plugin is the consent
// for them. An entry for an unknown event is an error, so a typo'd event name is
// caught rather than silently never firing. A missing file is not an error.
func LoadHooksInto(h *Hooks, path, root string) error {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var hf HookFile
	if err := json.Unmarshal(data, &hf); err != nil {
		return fmt.Errorf("parse hook file %s: %w", path, err)
	}
	for name, entries := range hf.Hooks {
		ev := HookEvent(name)
		if !ev.Valid() {
			return fmt.Errorf("hook file %s: unknown event %q", path, name)
		}
		for _, e := range entries {
			if e.Command == "" {
				continue
			}
			cmd, err := resolveHookCommand(e.Command, root)
			if err != nil {
				return fmt.Errorf("hook file %s: %w", path, err)
			}
			if e.Required {
				h.RegisterRequired(ev, cmd)
			} else {
				h.Register(ev, cmd)
			}
		}
	}
	return nil
}

// resolveHookCommand resolves a relative hook command (one whose first token
// carries a path separator) against the plugin root and rejects one that escapes
// it. A bare command or an absolute path is returned unchanged.
func resolveHookCommand(command, root string) (string, error) {
	fields := strings.Fields(command)
	if len(fields) == 0 {
		return command, nil
	}
	first := fields[0]
	if filepath.IsAbs(first) || !strings.ContainsRune(first, filepath.Separator) {
		return command, nil // absolute, or a bare PATH lookup: the plugin's explicit choice
	}
	if root == "" {
		return command, nil // no root to resolve against
	}
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	resolved := filepath.Clean(filepath.Join(rootAbs, first))
	if resolved != rootAbs && !strings.HasPrefix(resolved, rootAbs+string(filepath.Separator)) {
		return "", fmt.Errorf("hook command %q resolves outside the plugin root", first)
	}
	fields[0] = resolved
	return strings.Join(fields, " "), nil
}
