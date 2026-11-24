package main

import (
	"fmt"
	"os"
	"strings"
	"sync"

	"github.com/lprhodes/gravity/internal/policy"
	"github.com/lprhodes/gravity/internal/sandbox"

	"github.com/lprhodes/gravity/internal/redact"
	"github.com/lprhodes/gravity/internal/workspace"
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
)

func redactorFor(cwd string) *redact.Redactor {
	redactorOnce.Do(func() {
		r := redact.New()
		if k := resolveAPIKey(); k != "" {
			r.AddLiteral(k)
		}
		if v, err := configResolver().Get("redact.env"); err == nil {
			for _, name := range strings.Split(v, ",") {
				if name = strings.TrimSpace(name); name != "" {
					r.AddLiteral(os.Getenv(name))
				}
			}
		}
		ign := workspace.NewIgnorer(".git/", "node_modules/", ".gravity/")
		for _, v := range workspace.SecretValues(cwd, func(rel string, dir bool) bool { return ign.Match(rel, dir) }) {
			r.AddLiteral(v)
		}
		runRedactor = r
	})
	return runRedactor
}

// The SBX-4 allowlist: hosts come from allow rules in the user's policy (a repo
// policy may only restrict, so it can never grant network). When there are any,
// one loopback proxy enforces them for the life of the process.
var (
	proxyOnce sync.Once
	runProxy  *sandbox.Proxy
)

func networkFor(pol policy.Policy) sandbox.NetworkPolicy {
	var hosts []string
	for _, r := range pol.Rules {
		if r.Effect == policy.Allow && r.Host != "" {
			hosts = append(hosts, r.Host)
		}
	}
	if len(hosts) == 0 {
		return sandbox.NetworkPolicy{}
	}
	np := sandbox.NetworkPolicy{AllowHosts: hosts}
	proxyOnce.Do(func() {
		if p, err := sandbox.StartProxy(np); err == nil {
			runProxy = p
		} else {
			fmt.Fprintln(os.Stderr, "gty: the network allowlist proxy did not start; sandboxed commands stay offline:", err)
		}
	})
	if runProxy != nil {
		np.ProxyAddr = runProxy.Addr
	}
	return np
}
