package main

import (
	"fmt"
	"os"
	"strings"
	"sync"

	"github.com/fledgeling-co/gravity/internal/policy"
	"github.com/fledgeling-co/gravity/internal/sandbox"

	"github.com/fledgeling-co/gravity/internal/redact"
	"github.com/fledgeling-co/gravity/internal/workspace"
)

// The run's single redaction path (WS-6, SEC-2): one redactor, built once per
// process, holds the default key patterns plus the literal values that must
// never leave the machine — the API key, the contents of environment variables
// named in redact.env, and the values in the workspace's secret files. The
// executor applies it to every tool output, subagents share it, and the session
// log and diagnostic log scrub with it.

var (
	redactorOnce sync.Once
	runRedactor  *redact.Redactor
	scanWarnOnce sync.Once
	scannedMu    sync.Mutex
	scannedDirs  = map[string]bool{}
)

func redactorFor(cwd string) *redact.Redactor {
	var truncated bool
	redactorOnce.Do(func() {
		r := redact.New()
		if k := resolveAPIKey(); k != "" {
			r.AddLiteral(k)
		}
		addEnvSecretLiterals(r, cwd)
		runRedactor = r
		if diagLog != nil {
			diagLog.SetRedactor(r)
		}
		scannedMu.Lock()
		scannedDirs = map[string]bool{}
		scannedMu.Unlock()
		if scanRedactorDirs(cwd, r) {
			truncated = true
		}
	})
	r := runRedactor
	addEnvSecretLiterals(r, cwd)
	if scanRedactorDirs(cwd, r) {
		truncated = true
	}
	if truncated {
		warnSecretScanTruncated(cwd)
	}
	return r
}

// addEnvSecretLiterals registers well-known provider keys and any variables
// named in redact.env on r (SEC-2). Cheap env-only lookups so repeated calls
// never hit the OS keychain.
func addEnvSecretLiterals(r *redact.Redactor, cwd string) {
	if r == nil {
		return
	}
	for _, envKey := range []string{"GEMINI_API_KEY", "AI_GATEWAY_API_KEY", "OPENROUTER_API_KEY"} {
		if v := strings.TrimSpace(os.Getenv(envKey)); v != "" {
			r.AddLiteral(v)
		}
	}
	if v, err := configResolverFor(cwd).Get("redact.env"); err == nil {
		for _, name := range strings.Split(v, ",") {
			if name = strings.TrimSpace(name); name != "" {
				r.AddLiteral(os.Getenv(name))
			}
		}
	}
}

// scanRedactorDirs scans cwd and any --add-dir companion directories (WS-7)
// that have not yet been scanned into r.
func scanRedactorDirs(cwd string, r *redact.Redactor) bool {
	if r == nil {
		return false
	}
	dirs := make([]string, 0, 1+len(runAddDirs))
	if d := strings.TrimSpace(cwd); d != "" {
		dirs = append(dirs, d)
	}
	for _, d := range runAddDirs {
		if d = strings.TrimSpace(d); d != "" {
			dirs = append(dirs, d)
		}
	}
	truncated := false
	for _, dir := range dirs {
		scannedMu.Lock()
		seen := scannedDirs[dir]
		if !seen {
			scannedDirs[dir] = true
		}
		scannedMu.Unlock()
		if !seen && scanSecretsInto(dir, r) {
			truncated = true
		}
	}
	return truncated
}

// rescanSecrets adds the current values of the workspace's secret files to r. It
// runs once at start and again after every tool call that can change a file
// (the executor's Rescan hook), before that call's output is redacted, so a
// value written by `echo KEY=… >> .env` is scrubbed from the same command's
// output. Literals are only ever added, so a rescan never weakens redaction.
func rescanSecrets(cwd string, r *redact.Redactor) {
	if strings.TrimSpace(cwd) == "" || r == nil {
		return
	}
	if scanSecretsInto(cwd, r) {
		warnSecretScanTruncated(cwd)
	}
}

func scanSecretsInto(cwd string, r *redact.Redactor) bool {
	if strings.TrimSpace(cwd) == "" || r == nil {
		return false
	}
	ign := workspace.NewIgnorer(".git/", "node_modules/", ".gravity/")
	vals, truncated := workspace.SecretValues(cwd, func(rel string, dir bool) bool { return ign.Match(rel, dir) })
	for _, v := range vals {
		r.AddLiteral(v)
	}
	return truncated
}

func warnSecretScanTruncated(cwd string) {
	scanWarnOnce.Do(func() {
		if diagLog != nil {
			diagLog.Warn("secret scan capped: some secret files were not read, so their values are not redacted from command output",
				map[string]string{"workspace": cwd})
		}
	})
}

// secretRescan is the executor's Rescan hook for cwd (and any --add-dir roots).
func secretRescan(cwd string) func() {
	return func() {
		r := redactorFor(cwd)
		rescanSecrets(cwd, r)
		for _, extra := range runAddDirs {
			if extra = strings.TrimSpace(extra); extra != "" && extra != cwd {
				rescanSecrets(extra, r)
			}
		}
	}
}

// The SBX-4 allowlist: hosts come from allow rules in the user's policy (a repo
// policy may only restrict, so it can never grant network). When there are any,
// one loopback proxy enforces them for the life of the process.
var (
	proxyOnce sync.Once
	runProxy  *sandbox.Proxy
)

func networkFor(pol policy.Policy) sandbox.NetworkPolicy {
	np := sandbox.NetworkPolicy{}
	for _, r := range pol.Rules {
		if r.Host == "" {
			continue
		}
		switch r.Effect {
		case policy.Allow:
			// Only a rule whose sole criterion is the host grants network: the proxy
			// cannot see which tool or command opened the connection, so a rule scoped
			// to one would widen to every sandboxed command.
			if r.Tool == "" && r.CommandPrefix == "" && r.PathPrefix == "" {
				np.AllowHosts = append(np.AllowHosts, r.Host)
			}
		case policy.Deny:
			// Any deny naming a host refuses it outright, scoped or not: deny wins
			// (POL-1), and failing closed is the safe reading of a scoped deny.
			np.DenyHosts = append(np.DenyHosts, r.Host)
		}
	}
	if len(np.AllowHosts) == 0 {
		if runProxy != nil {
			runProxy.SetPolicy(np) // the allowlist was emptied: refuse everything
		}
		return sandbox.NetworkPolicy{}
	}
	proxyOnce.Do(func() {
		if p, err := sandbox.StartProxy(np); err == nil {
			runProxy = p
		} else {
			fmt.Fprintln(os.Stderr, "gty: the network allowlist proxy did not start; sandboxed commands stay offline:", err)
		}
	})
	if runProxy != nil {
		runProxy.SetPolicy(np) // keep the running proxy on the current policy
		np.ProxyAddr = runProxy.Addr
	}
	return np
}
