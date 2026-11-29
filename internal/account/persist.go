package account

import (
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/fledgeling-co/gravity/internal/errs"
	"github.com/fledgeling-co/gravity/internal/redact"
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
// field that should only hold a keyring reference (defence for SEC-1), and
// writes atomically via a 0600 temp file + fsync + rename so crashes or
// concurrent writers never leave a truncated or loosely-permissioned file.
func (s *Store) Save(path string) error {
	exp := s.Export()
	for _, a := range exp.Accounts {
		for _, f := range []struct {
			name, val string
		}{
			{"id", a.ID},
			{"email", a.Email},
			{"tier", a.Tier},
			{"keyringRef", a.KeyringRef},
		} {
			if redact.Matches(f.val) {
				return errs.New(errs.ReasonSecretInConfig,
					"account "+f.name+" looks like a secret and must not be written to disk",
					map[string]string{"field": f.name})
			}
		}
	}
	data, err := json.MarshalIndent(exp, "", "  ")
	if err != nil {
		return err
	}
	if redact.Matches(string(data)) {
		return errs.New(errs.ReasonSecretInConfig,
			"account store contains a value that looks like a secret and must not be written to disk",
			nil)
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".accounts-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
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
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	return nil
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
