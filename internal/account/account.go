// Package account holds Gravity's multiple accounts and failover (PRD §8.6).
// Gravity holds more than one account (AUTH-12), advances an explicit failover
// chain when the active one hits its limit (AUTH-13), and stops at a per-account
// or per-chain spend ceiling (AUTH-14). Tokens and keys live in the keyring
// (AUTH-7); an Account here holds only a keyring reference, never a secret.
package account

import "fmt"

// Mode is an auth mode (§8.4).
type Mode string

const (
	Subscription Mode = "subscription"
	APIKey       Mode = "api-key"
	Vertex       Mode = "vertex"
)

// Metered reports whether using the account costs per-token money (AUTH-13: a
// step to a metered account is taken only when the user put it in the chain).
func (m Mode) Metered() bool { return m == APIKey || m == Vertex }

// Account is one configured account (AUTH-12). KeyringRef names the keyring item
// holding the token or key; no secret is stored here (AUTH-7, SEC-1).
type Account struct {
	ID         string
	Mode       Mode
	Email      string
	Tier       string
	KeyringRef string
	// TOSDisabled latches a TOS_VIOLATION refusal (AUTH-13a): once the backend has
	// disabled this account for a terms-of-service violation, a run on it ends
	// before any network call with the reason and fix, so it is not retried into a
	// worse enforcement. It is cleared only by an explicit re-import (gty auth
	// login), which signals the owner has appealed or switched the underlying login.
	TOSDisabled bool
}

// Ceiling is a spend ceiling (AUTH-14): a dollar cap for a metered account, or a
// stop before a subscription's last fraction of quota.
type Ceiling struct {
	MaxDollars         float64 // metered: stop at this spend
	StopBeforeFraction float64 // subscription: stop when remaining quota ≤ this
}

// Store holds the accounts, the active and default ids, the failover chain and
// the ceilings.
type Store struct {
	accounts  []Account
	activeID  string
	defaultID string
	failover  []string
	ceilings  map[string]Ceiling
}

// New returns an empty store.
func New() *Store { return &Store{ceilings: map[string]Ceiling{}} }

// Add registers an account. A duplicate id is rejected. The first account added
// becomes active and default.
func (s *Store) Add(a Account) error {
	if _, ok := s.get(a.ID); ok {
		return fmt.Errorf("duplicate account id %q", a.ID)
	}
	s.accounts = append(s.accounts, a)
	if s.activeID == "" {
		s.activeID = a.ID
		s.defaultID = a.ID
	}
	return nil
}

func (s *Store) get(id string) (Account, bool) {
	for _, a := range s.accounts {
		if a.ID == id {
			return a, true
		}
	}
	return Account{}, false
}

// List returns the accounts in registration order.
func (s *Store) List() []Account { return append([]Account{}, s.accounts...) }

// Get returns an account by id.
func (s *Store) Get(id string) (Account, bool) { return s.get(id) }

// Failover returns the ordered failover chain (AUTH-13).
func (s *Store) Failover() []string { return append([]string{}, s.failover...) }

// Active returns the active account.
func (s *Store) Active() (Account, bool) { return s.get(s.activeID) }

// MarkTOSDisabled latches the TOS_VIOLATION state on an account (AUTH-13a), so a
// later run on it ends before any network call. It reports whether the account
// existed.
func (s *Store) MarkTOSDisabled(id string) bool {
	for i := range s.accounts {
		if s.accounts[i].ID == id {
			s.accounts[i].TOSDisabled = true
			return true
		}
	}
	return false
}

// ClearTOSDisabled lifts the latch (on an explicit re-import), reporting whether
// the account existed.
func (s *Store) ClearTOSDisabled(id string) bool {
	for i := range s.accounts {
		if s.accounts[i].ID == id {
			s.accounts[i].TOSDisabled = false
			return true
		}
	}
	return false
}

// Switch changes the active account (AUTH-12).
func (s *Store) Switch(id string) error {
	if _, ok := s.get(id); !ok {
		return fmt.Errorf("no account %q", id)
	}
	s.activeID = id
	return nil
}

// SetDefault sets the session default account.
func (s *Store) SetDefault(id string) error {
	if _, ok := s.get(id); !ok {
		return fmt.Errorf("no account %q", id)
	}
	s.defaultID = id
	return nil
}

// SetFailover sets the ordered failover chain (AUTH-13). Every id must exist;
// Gravity never adds an account to the chain on its own.
func (s *Store) SetFailover(ids []string) error {
	for _, id := range ids {
		if _, ok := s.get(id); !ok {
			return fmt.Errorf("no account %q", id)
		}
	}
	s.failover = append([]string{}, ids...)
	return nil
}

// AdvanceFailover moves the active account to the next in the chain after the
// current one and returns it (AUTH-13). It reports false when the chain is
// exhausted, which the caller turns into budget_exhausted. A step to a metered
// account is allowed because the user put it in the chain — that is their
// standing consent for the spend (AUTH-11).
func (s *Store) AdvanceFailover() (Account, bool) {
	cur := -1
	for i, id := range s.failover {
		if id == s.activeID {
			cur = i
			break
		}
	}
	// if the active account is not in the chain, start at the chain's head
	next := cur + 1
	if cur == -1 {
		next = 0
	}
	for next < len(s.failover) {
		a, ok := s.get(s.failover[next])
		if ok && !a.TOSDisabled {
			s.activeID = a.ID
			return a, true
		}
		next++
	}
	return Account{}, false
}

// SetCeiling sets a spend ceiling for an account (AUTH-14).
func (s *Store) SetCeiling(id string, c Ceiling) { s.ceilings[id] = c }

// Ceiling returns an account's spend ceiling, if one is set (AUTH-14).
func (s *Store) Ceiling(id string) (Ceiling, bool) { c, ok := s.ceilings[id]; return c, ok }

// CeilingReached reports whether the account's spend ceiling is reached
// (AUTH-14): the dollar cap for a metered account, or the remaining-quota floor
// for a subscription.
func (s *Store) CeilingReached(id string, spentDollars, remainingFraction float64) bool {
	c, ok := s.ceilings[id]
	if !ok {
		return false
	}
	if c.MaxDollars > 0 && spentDollars >= c.MaxDollars {
		return true
	}
	if c.StopBeforeFraction > 0 && remainingFraction <= c.StopBeforeFraction {
		return true
	}
	return false
}
