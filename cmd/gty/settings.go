package main

import (
	"fmt"
	"io"
	"os"
	"strings"
	"sync"

	"github.com/fledgeling-co/gravity/internal/config"
	"github.com/fledgeling-co/gravity/internal/model"
	"github.com/fledgeling-co/gravity/internal/runtime"
)

// Settings as every command reads them (CFG-1): flags, GRAVITY_* environment
// variables, the repo's .gravity/settings.yaml, the active configuration (or the
// one --config names), then defaults. The command line sets the flag layer once,
// in run, before anything reads a setting.

var (
	// selectedConfig is --config <name>: the configuration for this command only
	// (CFG-2); "" uses the active one.
	selectedConfig string
	// selectedBackend is --backend=<name>: the backend override for this command
	// (headless, eval, acp).
	selectedBackend string
	// flagLayer holds the settings the command line sets (--no-sandbox,
	// --host-is-sandboxed, --permission, --model …), the highest layer.
	flagLayer = map[string]string{}
	// Wave 2 run-scoped scripting flags reset at the start of run().
	runAllowedTools       []string
	runDisallowedTools    []string
	runAddDirs            []string
	runAppendSystemPrompt string
	runSystemPromptFile   string
)

// configResolver is the resolver for the process's settings workspace: the
// directory pinned by useSettingsDir (a resumed session's workDir, the
// __acp-tools --cwd), else the current directory. A refused value (unknown key,
// bad value, secret) takes no effect here; reportConfigProblems names them once
// at start.
func configResolver() *config.Resolver {
	return configResolverFor("")
}

// configResolverFor loads settings against dir's repo layer (CFG-3: the target
// workspace's .gravity/settings.yaml narrows, not the caller's process cwd),
// the --config configuration, and the flag layer. An empty dir resolves the
// process settings workspace.
func configResolverFor(dir string) *config.Resolver {
	if strings.TrimSpace(dir) == "" {
		dir = settingsDir()
	}
	r, _ := config.Load(dir, selectedConfig)
	for k, v := range flagLayer {
		r.SetFlag(k, v)
	}
	return r
}

var (
	settingsDirMu  sync.RWMutex
	settingsDirPin string
)

// useSettingsDir pins settings resolution for this process to dir and returns
// a func restoring the previous pin. Only single-workspace processes (the TUI
// on a resumed session's workDir, the __acp-tools server for its --cwd) pin;
// multi-workspace servers (gty acp) pass their per-session directory to
// configResolverFor explicitly.
func useSettingsDir(dir string) (restore func()) {
	settingsDirMu.Lock()
	prev := settingsDirPin
	settingsDirPin = strings.TrimSpace(dir)
	settingsDirMu.Unlock()
	return func() {
		settingsDirMu.Lock()
		settingsDirPin = prev
		settingsDirMu.Unlock()
	}
}

// settingsDir is the pinned settings workspace, else the process cwd.
func settingsDir() string {
	settingsDirMu.RLock()
	dir := settingsDirPin
	settingsDirMu.RUnlock()
	if dir != "" {
		return dir
	}
	cwd, _ := os.Getwd()
	return cwd
}

// settingIn is one key's resolved value for workspace dir, "" on error.
func settingIn(dir, key string) string {
	v, err := configResolverFor(dir).Get(key)
	if err != nil {
		return ""
	}
	return v
}

// reportConfigProblems prints every value the settings files carry that was
// refused (CFG-4: an unknown key is an error, never silently ignored). It
// returns false when the run should stop: --config named a configuration that
// does not exist.
func reportConfigProblems(w io.Writer) bool {
	if selectedConfig != "" {
		if _, err := config.LoadConfiguration(selectedConfig); err != nil {
			fmt.Fprintf(w, "gty: --config %s: no such configuration; gty config configurations list shows them\n", selectedConfig)
			return false
		}
	}
	cwd, _ := os.Getwd()
	_, problems := config.Load(cwd, selectedConfig)
	for _, p := range problems {
		fmt.Fprintln(w, "gty: settings:", p)
	}
	return true
}

// setting is one key's resolved value, "" on error.
func setting(key string) string {
	v, err := configResolver().Get(key)
	if err != nil {
		return ""
	}
	return v
}

// defaultModelID is model.default, or the built-in default (MODEL-11).
func defaultModelID() string { return defaultModelIDIn("") }

// defaultModelIDIn resolves model.default against workspace dir (CFG-3).
func defaultModelIDIn(dir string) string {
	if m := settingIn(dir, "model.default"); m != "" {
		return m
	}
	return defaultModel
}

// sessionThinking is thinking.level; "" leaves the model's own default (MODEL-5).
func sessionThinking() model.ThinkingLevel { return model.ThinkingLevel(setting("thinking.level")) }

// defaultPermission is permission.mode (§12.2), used when --permission is absent.
func defaultPermission() string { return defaultPermissionIn("") }

// defaultPermissionIn resolves permission.mode against workspace dir (CFG-3).
func defaultPermissionIn(dir string) string {
	if m := settingIn(dir, "permission.mode"); m != "" {
		return m
	}
	return string(runtime.ModeAsk)
}

// splashEnabled is tui.splash (TUI-19).
func splashEnabled() bool { return setting("tui.splash") != "false" }

// applySandboxIn decides the run's boundary from sandbox.mode (SBX-5) resolved
// against workspace dir and records it on the executor, with the refusal that
// stops commands when there is none.
func applySandboxIn(e *runtime.Executor, dir string) {
	e.SetSandbox(runtime.DecideSandbox(settingIn(dir, "sandbox.mode")))
}
