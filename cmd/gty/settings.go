package main

import (
	"fmt"
	"io"
	"os"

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

// configResolver is the resolver for the current directory. A refused value
// (unknown key, bad value, secret) takes no effect here; reportConfigProblems
// names them once at start.
func configResolver() *config.Resolver {
	cwd, _ := os.Getwd()
	r, _ := config.Load(cwd, selectedConfig)
	for k, v := range flagLayer {
		r.SetFlag(k, v)
	}
	return r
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
func defaultModelID() string {
	if m := setting("model.default"); m != "" {
		return m
	}
	return defaultModel
}

// sessionThinking is thinking.level; "" leaves the model's own default (MODEL-5).
func sessionThinking() model.ThinkingLevel { return model.ThinkingLevel(setting("thinking.level")) }

// defaultPermission is permission.mode (§12.2), used when --permission is absent.
func defaultPermission() string {
	if m := setting("permission.mode"); m != "" {
		return m
	}
	return string(runtime.ModeAsk)
}

// splashEnabled is tui.splash (TUI-19).
func splashEnabled() bool { return setting("tui.splash") != "false" }

// applySandbox decides the run's boundary from sandbox.mode (SBX-5) and records
// it on the executor, with the refusal that stops commands when there is none.
func applySandbox(e *runtime.Executor) {
	e.SetSandbox(runtime.DecideSandbox(setting("sandbox.mode")))
}
