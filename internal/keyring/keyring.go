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
	if err := validateKeyringTarget(service, account); err != nil {
		return "", err
	}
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
	// Reject empty/leading-dash target names (flag injection) and line breaks or
	// NUL bytes before formatting the `security -i` script: security(1)'s
	// interactive mode splits commands on newlines, so an embedded newline could
	// inject extra subcommands. Secrets themselves may legitimately start with '-'.
	if err := validateKeyringTarget(service, account); err != nil {
		return err
	}
	if err := validateSecFields(service, account, secret); err != nil {
		return err
	}
	cctx, cancel := context.WithTimeout(ctx, readTimeout)
	defer cancel()
	// Pass the command on stdin via `security -i`, never the secret in argv, so it
	// is not visible in the process table. -U updates an existing item. Values are
	// quoted for security(1)'s own argument tokenizer.
	cmd := exec.CommandContext(cctx, "security", "-i")
	script := fmt.Sprintf("add-generic-password -U -s %s -a %s -w %s\n",
		secQuote(service), secQuote(account), secQuote(secret))
	cmd.Stdin = strings.NewReader(script)
	var errb bytes.Buffer
	cmd.Stderr = &errb
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("security add-generic-password: %w: %s", err, strings.TrimSpace(errb.String()))
	}
	if err := macSetStderrError(errb.String()); err != nil {
		return err
	}
	return nil
}

// macSetStderrError inspects stderr from `security -i` when the process exited
// with status 0. Interactive mode can emit subcommand failures (e.g.
// "security: SecKeychain..." or "add-generic-password: returned -...") and still
// exit 0 in REPL flows; match known security(1) error lines without tripping on
// unrelated benign runtime warnings.
func macSetStderrError(stderr string) error {
	trimmed := strings.TrimSpace(stderr)
	if trimmed == "" {
		return nil
	}
	for _, raw := range strings.Split(trimmed, "\n") {
		line := strings.ToLower(strings.TrimSpace(raw))
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "security:") ||
			strings.HasPrefix(line, "add-generic-password:") ||
			strings.HasPrefix(line, "usage:") ||
			strings.Contains(line, "seckeychain") ||
			strings.Contains(line, "returned -") ||
			strings.Contains(line, "interaction is not allowed") ||
			strings.Contains(line, "errsec") {
			return fmt.Errorf("security add-generic-password failed: %s", trimmed)
		}
	}
	return nil
}

// validateKeyringTarget rejects empty, whitespace-only, leading-dash, or
// control-character service/account names across both macOS and Linux backends
// so they cannot be parsed as CLI flags or inject interactive commands.
func validateKeyringTarget(service, account string) error {
	for _, pair := range []struct {
		name, val string
	}{
		{"service", service},
		{"account", account},
	} {
		if strings.TrimSpace(pair.val) == "" {
			return fmt.Errorf("keyring: %s must not be empty", pair.name)
		}
		if strings.HasPrefix(pair.val, "-") {
			return fmt.Errorf("keyring: %s must not start with '-'", pair.name)
		}
		if strings.ContainsAny(pair.val, "\r\n\x00") {
			return fmt.Errorf("keyring: %s contains unsupported control character (CR/LF/NUL)", pair.name)
		}
	}
	return nil
}

func validateSecFields(vals ...string) error {
	for _, v := range vals {
		if strings.ContainsAny(v, "\r\n\x00") {
			return fmt.Errorf("keyring: value contains unsupported control character (CR/LF/NUL)")
		}
	}
	return nil
}

// secQuote double-quotes a value for security(1)'s interactive tokenizer,
// escaping backslash and double quote so a secret with either is passed intact.
// Callers must reject CR/LF/NUL via validateSecFields before building a script.
func secQuote(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\r", "", "\n", "")
	return `"` + r.Replace(s) + `"`
}

func (macKeyring) Delete(ctx context.Context, service, account string) error {
	if err := validateKeyringTarget(service, account); err != nil {
		return err
	}
	cctx, cancel := context.WithTimeout(ctx, readTimeout)
	defer cancel()
	out, err := output(cctx, "security", "delete-generic-password", "-s", service, "-a", account)
	if err != nil && (strings.Contains(out, "could not be found") || strings.Contains(err.Error(), "could not be found")) {
		return ErrNotFound
	}
	return err
}

// linuxKeyring uses `secret-tool` (Secret Service).
type linuxKeyring struct{}

func (linuxKeyring) Get(ctx context.Context, service, account string) (string, error) {
	if err := validateKeyringTarget(service, account); err != nil {
		return "", err
	}
	cctx, cancel := context.WithTimeout(ctx, readTimeout)
	defer cancel()
	out, stderr, err := outputSplit(cctx, "secret-tool", "lookup", "--", "service", service, "account", account)
	if err != nil {
		return "", classifyLinuxGetError(out, stderr, err)
	}
	return strings.TrimRight(out, "\n"), nil
}

// classifyLinuxGetError maps a secret-tool lookup failure to ErrNotFound ONLY
// when secret-tool actually ran, exited with code 1, and emitted no output on
// either stdout or stderr. Missing binaries, timeouts, and D-Bus/locked-keyring
// stderr errors propagate as real errors.
func classifyLinuxGetError(stdout, stderr string, err error) error {
	var ee *exec.ExitError
	if errors.As(err, &ee) && ee.ExitCode() == 1 && strings.TrimSpace(stdout) == "" && strings.TrimSpace(stderr) == "" {
		return ErrNotFound
	}
	return err
}

func (linuxKeyring) Set(ctx context.Context, service, account, secret string) error {
	if err := validateKeyringTarget(service, account); err != nil {
		return err
	}
	cctx, cancel := context.WithTimeout(ctx, readTimeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, "secret-tool", "store", "--label=Gravity", "--",
		"service", service, "account", account)
	cmd.Stdin = strings.NewReader(secret)
	var errb bytes.Buffer
	cmd.Stderr = &errb
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("secret-tool store: %w: %s", err, strings.TrimSpace(errb.String()))
	}
	return nil
}

func (linuxKeyring) Delete(ctx context.Context, service, account string) error {
	if err := validateKeyringTarget(service, account); err != nil {
		return err
	}
	cctx, cancel := context.WithTimeout(ctx, readTimeout)
	defer cancel()
	out, stderr, err := outputSplit(cctx, "secret-tool", "clear", "--", "service", service, "account", account)
	if err != nil {
		return classifyLinuxGetError(out, stderr, err)
	}
	return nil
}

func output(ctx context.Context, name string, args ...string) (string, error) {
	out, _, err := outputSplit(ctx, name, args...)
	return out, err
}

func outputSplit(ctx context.Context, name string, args ...string) (string, string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	err := cmd.Run()
	if err != nil {
		return out.String(), errb.String(), fmt.Errorf("%s: %w: %s", name, err, strings.TrimSpace(errb.String()))
	}
	return out.String(), errb.String(), nil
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
