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
			argv, display, err := resolveHookArgv(e.Command, root)
			if err != nil {
				return fmt.Errorf("hook file %s: %w", path, err)
			}
			h.add(ev, hookEntry{
				command:    display,
				argv:       argv,
				failClosed: e.Required,
			})
		}
	}
	return nil
}

// splitHookCommand splits command into argv elements respecting single quotes,
// double quotes, and backslash escapes outside single quotes so paths or
// arguments containing spaces keep intact argv boundaries.
func splitHookCommand(command string) []string {
	var args []string
	var cur strings.Builder
	inToken := false
	var quote byte
	escaped := false
	for i := 0; i < len(command); i++ {
		c := command[i]
		if escaped {
			cur.WriteByte(c)
			inToken = true
			escaped = false
			continue
		}
		if quote != 0 {
			if c == '\\' && quote == '"' {
				escaped = true
				continue
			}
			if c == quote {
				quote = 0
				continue
			}
			cur.WriteByte(c)
			inToken = true
			continue
		}
		switch c {
		case '\\':
			escaped = true
			inToken = true
		case '\'', '"':
			quote = c
			inToken = true
		case ' ', '\t', '\r', '\n':
			if inToken {
				args = append(args, cur.String())
				cur.Reset()
				inToken = false
			}
		default:
			cur.WriteByte(c)
			inToken = true
		}
	}
	if escaped {
		cur.WriteByte('\\')
		inToken = true
	}
	if inToken {
		args = append(args, cur.String())
	}
	return args
}

// resolveHookArgv resolves a relative hook command (one whose first token
// carries a path separator) against the plugin root, verifying both lexical
// and symlink containment inside root without destroying argv boundaries when
// root contains spaces. A bare command or an absolute path passes through.
func resolveHookArgv(command, root string) ([]string, string, error) {
	argv := splitHookCommand(command)
	if len(argv) == 0 {
		return nil, command, nil
	}
	first := argv[0]
	if filepath.IsAbs(first) || !strings.ContainsRune(first, filepath.Separator) {
		return argv, command, nil // absolute, or a bare PATH lookup: the plugin's explicit choice
	}
	if root == "" {
		return argv, command, nil // no root to resolve against
	}
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return nil, "", err
	}
	rootReal := evalPathReal(rootAbs)
	resolved := filepath.Clean(filepath.Join(rootAbs, first))
	if !pathWithin(rootAbs, resolved) {
		return nil, "", fmt.Errorf("hook command %q resolves outside the plugin root", first)
	}
	if resolvedReal, rerr := filepath.EvalSymlinks(resolved); rerr == nil {
		if !pathWithin(rootReal, resolvedReal) {
			return nil, "", fmt.Errorf("hook command %q symlink resolves outside the plugin root", first)
		}
	} else {
		// Reject dangling symlinks and verify the nearest existing ancestor stays inside rootReal.
		if lfi, lerr := os.Lstat(resolved); lerr == nil && lfi.Mode()&os.ModeSymlink != 0 {
			return nil, "", fmt.Errorf("hook command %q is an unresolvable symlink", first)
		}
		for anc := filepath.Dir(resolved); pathWithin(rootAbs, anc) && anc != rootAbs; anc = filepath.Dir(anc) {
			if ancReal, aerr := filepath.EvalSymlinks(anc); aerr == nil {
				if !pathWithin(rootReal, ancReal) {
					return nil, "", fmt.Errorf("hook command %q ancestor symlink resolves outside the plugin root", first)
				}
				break
			}
		}
	}
	argv[0] = resolved
	return argv, strings.Join(argv, " "), nil
}
