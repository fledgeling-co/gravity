package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/fledgeling-co/gravity/internal/config"
	"github.com/fledgeling-co/gravity/internal/edit"
	"github.com/fledgeling-co/gravity/internal/errs"
	"github.com/fledgeling-co/gravity/internal/git"
	gloop "github.com/fledgeling-co/gravity/internal/loop"
	"github.com/fledgeling-co/gravity/internal/runtime"
	"github.com/fledgeling-co/gravity/internal/sandbox"
	"github.com/fledgeling-co/gravity/internal/shell"
)

// sandboxWrapFor constructs a shell.Options.Wrap callback from dir's resolved
// sandbox.mode (SBX-5/SBX-6, CFG-3). When no boundary is available and no
// explicit override is declared, it returns a non-nil refusal so callers fail
// closed instead of running unsandboxed.
func sandboxWrapFor(dir string) (func([]string) ([]string, error), *errs.Error) {
	st, refusal := runtime.DecideSandbox(settingIn(dir, "sandbox.mode"))
	if refusal != nil {
		return nil, refusal
	}
	home, _ := os.UserHomeDir()
	if home != "" {
		if real, err := filepath.EvalSymlinks(home); err == nil {
			home = real
		}
	}
	ws := dir
	if ws != "" {
		if real, err := filepath.EvalSymlinks(ws); err == nil {
			ws = real
		}
	}
	wrap := func(argv []string) ([]string, error) {
		wrapped, inProc, err := sandbox.WrapCommand(st, ws, home, sandbox.NetworkPolicy{}, argv)
		if err != nil {
			return nil, err
		}
		if inProc {
			return nil, fmt.Errorf("in-process Landlock sandbox (StatePartial) is not implemented on this build; refusing to run unwrapped (SBX-5)")
		}
		return wrapped, nil
	}
	return wrap, nil
}

// hardenedEnvSnapshotCommand returns gloop.EnvSnapshotCommand with every git
// invocation hardened against untrusted repo `.git/config` hooks, fsmonitor,
// external diff drivers, and SSH commands (SBX-5).
func hardenedEnvSnapshotCommand() string {
	cmd := gloop.EnvSnapshotCommand()
	var gitCmd strings.Builder
	gitCmd.WriteString("git")
	for _, flag := range git.HardenedGitFlags() {
		gitCmd.WriteByte(' ')
		gitCmd.WriteString("'" + strings.ReplaceAll(flag, "'", `'\''`) + "'")
	}
	hardened := gitCmd.String()
	parts := strings.Split(cmd, "; ")
	for i, p := range parts {
		trimmed := strings.TrimSpace(p)
		if strings.HasPrefix(trimmed, "git ") {
			parts[i] = hardened + trimmed[len("git"):]
		}
	}
	return strings.Join(parts, "; ")
}

// truncateUTF8Bytes caps s to at most maxBytes without splitting a multi-byte
// UTF-8 rune, appending suffix when truncated.
func truncateUTF8Bytes(s string, maxBytes int, suffix string) string {
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + suffix
}

// envSnapshot runs the turn-0 environment probe (LOOP-7) in cwd under the
// active OS sandbox (SBX-5) with hardened git config isolation and redacts the
// output (SEC-2/WS-6). When commands are refused by the sandbox or the probe
// cannot be sandboxed, it returns "" — the run proceeds without the snapshot
// rather than executing untrusted repo hooks unsandboxed.
func envSnapshot(cwd string) string {
	wrap, refusal := sandboxWrapFor(cwd)
	if refusal != nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	r := shell.New()
	res := r.Run(ctx, hardenedEnvSnapshotCommand(), shell.Options{
		Dir:     cwd,
		Timeout: 10 * time.Second,
		Wrap:    wrap,
		Env: []string{
			"GIT_TERMINAL_PROMPT=0",
			"GIT_CONFIG_NOSYSTEM=1",
			"GIT_CONFIG_GLOBAL=/dev/null",
			"GIT_ATTR_NOSYSTEM=1",
			"GIT_ATTR_SOURCE=HEAD",
		},
	})
	if res.ExitCode == -1 {
		return ""
	}
	red := redactorFor(cwd)
	rescanSecrets(cwd, red)
	out := red.Redact(res.Output)
	const capBytes = 4000
	return truncateUTF8Bytes(out, capBytes, "…")
}

// userLSPConfigPath returns the trusted user-only LSP override file under
// $XDG_CONFIG_HOME/gravity/lsp.json (EDIT-11). Untrusted repository files are
// never consulted for LSP binary paths.
func userLSPConfigPath() string {
	return filepath.Join(config.ConfigDir(), "lsp.json")
}

// lspServers returns the multi-language LSP servers detected on PATH merged
// with any user-only overrides (EDIT-8, EDIT-11). Returns nil when `lsp.enabled`
// is false. Performs PATH lookup only — zero LSP processes are spawned here
// (PERF-1..3).
func lspServers() []edit.LSPServer {
	enabled := setting("lsp.enabled") != "false"
	return resolveLSPServers(enabled, userLSPConfigPath(), exec.LookPath)
}

func resolveLSPServers(enabled bool, userOverridePath string, lookPath func(string) (string, error)) []edit.LSPServer {
	if !enabled {
		return nil
	}
	detected := edit.DetectLSPServersWithLookup(lookPath)
	custom, err := edit.LoadUserLSPConfig(userOverridePath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "gty: ignoring invalid user LSP config %s: %v\n", userOverridePath, err)
		return detected
	}
	if len(custom) == 0 {
		return detected
	}
	merged, err := edit.MergeCustomLSPServers(detected, custom, lookPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "gty: ignoring invalid user LSP override in %s: %v\n", userOverridePath, err)
		return detected
	}
	return merged
}
