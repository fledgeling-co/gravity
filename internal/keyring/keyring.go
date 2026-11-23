// Package keyring stores Gravity's OAuth token pair in the OS keychain (AUTH-7),
// so a credential never lives in a config file (SEC-1). It shells out to the
// platform's own tool — `security` on macOS, `secret-tool` on Linux — which is
// the same Secret Service / Keychain backing `agy` uses, under a Gravity-owned
// service name so reading Gravity's item never raises a prompt for agy's. The
// interface takes a fake in tests; the OS backend is the real path.
package keyring

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"
)

// Service is Gravity's own keychain service name (AUTH-7). It is distinct from
// agy's item, so a read of Gravity's token never prompts for agy's.
const Service = "dev.gravity.cli"

// ErrNotFound is returned when no secret exists for the service/account.
var ErrNotFound = errors.New("keyring: item not found")

// Keyring reads and writes secrets by (service, account). Account is the token
// owner, typically the signed-in email.
type Keyring interface {
	Get(ctx context.Context, service, account string) (string, error)
	Set(ctx context.Context, service, account, secret string) error
	Delete(ctx context.Context, service, account string) error
}

// readTimeout bounds a keyring read so an unprompted backend cannot hang a run
// (AUTH-8 requires a bounded read).
const readTimeout = 10 * time.Second

// OS returns the real keychain backend for this platform, or an error when none
// is available.
func OS() (Keyring, error) {
	switch runtime.GOOS {
	case "darwin":
		return macKeyring{}, nil
	case "linux":
		return linuxKeyring{}, nil
	default:
		return nil, fmt.Errorf("keyring: no OS backend for %s", runtime.GOOS)
	}
}

// macKeyring uses macOS `security`.
type macKeyring struct{}

func (macKeyring) Get(ctx context.Context, service, account string) (string, error) {
	cctx, cancel := context.WithTimeout(ctx, readTimeout)
	defer cancel()
	out, err := output(cctx, "security", "find-generic-password",
		"-s", service, "-a", account, "-w")
	if err != nil {
		if strings.Contains(err.Error(), "could not be found") || strings.Contains(out, "could not be found") {
			return "", ErrNotFound
		}
		return "", err
	}
	return strings.TrimRight(out, "\n"), nil
}

func (macKeyring) Set(ctx context.Context, service, account, secret string) error {
	// Pass the command on stdin via `security -i`, never the secret in argv, so it
	// is not visible in the process table. -U updates an existing item. Values are
	// quoted for security(1)'s own argument tokenizer.
	cmd := exec.CommandContext(ctx, "security", "-i")
	script := fmt.Sprintf("add-generic-password -U -s %s -a %s -w %s\n",
		secQuote(service), secQuote(account), secQuote(secret))
	cmd.Stdin = strings.NewReader(script)
	var errb bytes.Buffer
	cmd.Stderr = &errb
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("security add-generic-password: %w: %s", err, strings.TrimSpace(errb.String()))
	}
	return nil
}

// secQuote double-quotes a value for security(1)'s interactive tokenizer,
// escaping backslash and double quote so a secret with either is passed intact.
func secQuote(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`)
	return `"` + r.Replace(s) + `"`
}

func (macKeyring) Delete(ctx context.Context, service, account string) error {
	out, err := output(ctx, "security", "delete-generic-password", "-s", service, "-a", account)
	if err != nil && (strings.Contains(out, "could not be found") || strings.Contains(err.Error(), "could not be found")) {
		return ErrNotFound
	}
	return err
}

// linuxKeyring uses `secret-tool` (Secret Service).
type linuxKeyring struct{}

func (linuxKeyring) Get(ctx context.Context, service, account string) (string, error) {
	cctx, cancel := context.WithTimeout(ctx, readTimeout)
	defer cancel()
	out, err := output(cctx, "secret-tool", "lookup", "service", service, "account", account)
	if err != nil {
		// secret-tool exits 1 with empty output when the item is absent.
		if strings.TrimSpace(out) == "" {
			return "", ErrNotFound
		}
		return "", err
	}
	return strings.TrimRight(out, "\n"), nil
}

func (linuxKeyring) Set(ctx context.Context, service, account, secret string) error {
	cmd := exec.CommandContext(ctx, "secret-tool", "store", "--label=Gravity",
		"service", service, "account", account)
	cmd.Stdin = strings.NewReader(secret)
	var errb bytes.Buffer
	cmd.Stderr = &errb
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("secret-tool store: %w: %s", err, errb.String())
	}
	return nil
}

func (linuxKeyring) Delete(ctx context.Context, service, account string) error {
	_, err := output(ctx, "secret-tool", "clear", "service", service, "account", account)
	return err
}

func output(ctx context.Context, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	err := cmd.Run()
	if err != nil {
		return out.String(), fmt.Errorf("%s: %w: %s", name, err, strings.TrimSpace(errb.String()))
	}
	return out.String(), nil
}

// Memory is an in-process keyring for tests and non-OS environments.
type Memory struct {
	mu   sync.Mutex
	data map[string]string
}

// NewMemory builds an empty in-memory keyring.
func NewMemory() *Memory { return &Memory{data: map[string]string{}} }

func key(service, account string) string { return service + "\x00" + account }

func (m *Memory) Get(_ context.Context, service, account string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.data[key(service, account)]
	if !ok {
		return "", ErrNotFound
	}
	return v, nil
}

func (m *Memory) Set(_ context.Context, service, account, secret string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.data[key(service, account)] = secret
	return nil
}

func (m *Memory) Delete(_ context.Context, service, account string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.data[key(service, account)]; !ok {
		return ErrNotFound
	}
	delete(m.data, key(service, account))
	return nil
}
