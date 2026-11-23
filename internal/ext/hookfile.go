package ext

import (
	"encoding/json"
	"fmt"
	"os"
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

// LoadHooksInto reads a hook file at path and registers its hooks into h. An
// entry for an unknown event is an error, so a typo'd event name is caught rather
// than silently never firing. A missing file is not an error (nothing to add).
func LoadHooksInto(h *Hooks, path string) error {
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
			if e.Required {
				h.RegisterRequired(ev, e.Command)
			} else {
				h.Register(ev, e.Command)
			}
		}
	}
	return nil
}
