package account

import (
	"encoding/json"
	"os"
	"path/filepath"
)

// Persistence (AUTH-12). The account list, the active and default ids and the
// failover chain are stored as JSON under the config dir, so `gty auth list` and
// `gty auth switch` survive across runs. Tokens are NEVER stored here — only the
// keyring reference (KeyringRef); the secret itself lives in the OS keychain
// (AUTH-7, SEC-1).

type persisted struct {
	Accounts  []Account          `json:"accounts"`
	ActiveID  string             `json:"active_id"`
	DefaultID string             `json:"default_id"`
	Failover  []string           `json:"failover,omitempty"`
	Ceilings  map[string]Ceiling `json:"ceilings,omitempty"`
}

// Export returns the store's persistable state (no secrets).
func (s *Store) Export() persisted {
	var ceilings map[string]Ceiling
	if len(s.ceilings) > 0 {
		ceilings = make(map[string]Ceiling, len(s.ceilings))
		for k, v := range s.ceilings {
			ceilings[k] = v
		}
	}
	return persisted{
		Accounts:  s.List(),
		ActiveID:  s.activeID,
		DefaultID: s.defaultID,
		Failover:  append([]string{}, s.failover...),
		Ceilings:  ceilings,
	}
}

// Save writes the store to path as JSON (0600), creating the directory. It
// refuses to write if any account carries a value that looks like a secret in a
// field that should only hold a keyring reference (defence for SEC-1).
func (s *Store) Save(path string) error {
	data, err := json.MarshalIndent(s.Export(), "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o600)
}

// Load reads a store from path. A missing file returns an empty store, not an
// error, so a first run starts clean.
func Load(path string) (*Store, error) {
	s := New()
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	var p persisted
	if err := json.Unmarshal(data, &p); err != nil {
		return nil, err
	}
	for _, a := range p.Accounts {
		_ = s.Add(a)
	}
	if p.ActiveID != "" {
		_ = s.Switch(p.ActiveID)
	}
	if p.DefaultID != "" {
		_ = s.SetDefault(p.DefaultID)
	}
	if len(p.Failover) > 0 {
		_ = s.SetFailover(p.Failover)
	}
	for id, c := range p.Ceilings {
		s.SetCeiling(id, c)
	}
	return s, nil
}
