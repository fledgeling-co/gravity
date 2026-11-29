package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/fledgeling-co/gravity/internal/cli"
	"github.com/fledgeling-co/gravity/internal/config"
	"github.com/fledgeling-co/gravity/internal/keyring"
	"github.com/fledgeling-co/gravity/internal/mcp"
	"github.com/fledgeling-co/gravity/internal/outcome"
	"github.com/fledgeling-co/gravity/internal/redact"
	"github.com/fledgeling-co/gravity/internal/runtime"
	"github.com/fledgeling-co/gravity/internal/sandbox"
)

// Injectable seams for deterministic CLI unit tests; production defaults use
// the real OS stdin/stderr, OS keyring, and system browser.
var (
	mcpStdin         io.Reader                       = os.Stdin
	mcpStderr        io.Writer                       = os.Stderr
	mcpKeyringFn     func() (keyring.Keyring, error) = keyring.OS
	mcpOpenBrowserFn func(url string) error          = openSystemBrowser
	mcpHTTPClient    *http.Client                    = nil
	mcpProbeTimeout  time.Duration                   = mcp.DefaultProbeTimeout
)

// mcpConfigPath returns the trusted user MCP config under the config dir.
// Untrusted repository `.gravity/mcp.json` files are never auto-loaded or
// allowed to replace the user's config, because stdio MCP entries spawn local
// executables (SBX-6, MCP-3 trust boundary).
func mcpConfigPath() string {
	return globalMCPConfigPath()
}

// globalMCPConfigPath is where `gty mcp add/remove` writes (the global config).
func globalMCPConfigPath() string { return filepath.Join(config.ConfigDir(), "mcp.json") }

// projectMCPConfigPath is the repository-scoped MCP config written by
// `gty mcp add --scope=project`.
func projectMCPConfigPath(cwd string) string {
	return filepath.Join(config.RepoOverrideDir(cwd), "mcp.json")
}

// mcpSandboxOpts constructs the active SBX-6 sandbox options for stdio MCP
// children in cwd. Always enforces sandboxing (never fails open on empty cwd)
// and symlink-resolves both workspace and home so Seatbelt/bwrap rules match
// real paths on macOS (/var/folders/...).
func mcpSandboxOpts(cwd string) mcp.SandboxOptions {
	home, _ := os.UserHomeDir()
	if home != "" {
		if real, err := filepath.EvalSymlinks(home); err == nil {
			home = real
		}
	}
	ws := cwd
	if ws != "" {
		if real, err := filepath.EvalSymlinks(ws); err == nil {
			ws = real
		}
	}
	st, refusal := runtime.DecideSandbox(settingIn(cwd, "sandbox.mode"))
	pol, perr := loadPolicy(cwd)
	if perr != nil {
		// POL-1 fail closed: without the policy's Deny rules no stdio MCP server
		// may start, and the network allowlist stays empty (offline).
		fmt.Fprintln(os.Stderr, "gty: MCP servers will not start:", perr)
		return mcp.SandboxOptions{
			Enforce:   true,
			Outcome:   sandbox.Outcome{State: st, CommandsAllowed: false},
			Workspace: ws,
			Home:      home,
		}
	}
	return mcp.SandboxOptions{
		Enforce:   true,
		Outcome:   sandbox.Outcome{State: st, CommandsAllowed: refusal == nil},
		Workspace: ws,
		Home:      home,
		Network:   networkFor(pol),
	}
}

// buildEnvironment composes the MCP servers, skills and hooks a run should see
// from the trusted user MCP config and every installed plugin (§15.2). Stdio
// MCP servers run under the active OS sandbox (SBX-6). Unapproved repository
// `.mcp.json` / `.gravity/mcp.json` servers are surfaced as pending approval
// and never auto-connected (MCP-3). The caller closes the returned environment.
func buildEnvironment(cwd string) *runtime.Environment {
	if cwd != "" {
		if proj, err := mcp.DiscoverProjectServers(cwd); err == nil && len(proj) > 0 {
			trust, _ := mcp.LoadTrustStore(mcp.DefaultTrustPath())
			pending := 0
			for _, ps := range proj {
				if mcp.CheckProjectApproval(trust, cwd, ps.Config) != nil {
					pending++
				}
			}
			if pending > 0 {
				fmt.Fprintf(os.Stderr, "gty: %d project MCP server(s) in %s pending approval (review in /mcp; never auto-connected)\n", pending, cwd)
			}
		}
	}
	store, _ := openPluginStore()
	if store != nil && store.AutoUpdate {
		uctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		if _, uerr := store.Update(uctx); uerr != nil && diagLog != nil {
			diagLog.Info("marketplace auto-update failed", map[string]string{"error": uerr.Error()})
		}
		cancel()
	}
	sbxOpts := mcpSandboxOpts(cwd)
	sbxOpts.Enforce = true
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	return runtime.AssembleEnvironmentWithConfig(ctx, cwd, selectedConfig, mcpConfigPath(), store, os.Environ(), sbxOpts)
}

// allModelDecls is every extra function declaration sent to the model beyond the
// core tool set: the MCP tools the environment dialed.
func allModelDecls(env *runtime.Environment) []runtime.MCPDecl {
	if env == nil {
		return nil
	}
	return env.MCPDecls
}

// webSearchEnabled resolves the tools.web_search setting (default true, TOOL-3):
// whether the Gemini built-in google_search / url_context tools are declared.
func webSearchEnabled() bool {
	v, err := configResolver().Get("tools.web_search")
	if err != nil {
		return true
	}
	return v != "false"
}

// collectedMCPServer binds a ServerConfig to its resolved scope and optional
// project trust hash / source path.
type collectedMCPServer struct {
	Config       mcp.ServerConfig
	SourcePath   string
	ConfigSHA256 string
}

// collectAllMCPServers gathers MCP servers across user config, installed
// plugins, and discovered repo `.mcp.json` / `.gravity/mcp.json` files without
// dialing or connecting to any server (MCP-1..3).
func collectAllMCPServers(cwd, userCfgPath string) ([]collectedMCPServer, error) {
	cfg, err := mcp.LoadConfig(userCfgPath)
	if err != nil {
		return nil, err
	}
	var out []collectedMCPServer
	seen := map[string]int{}
	add := func(item collectedMCPServer) {
		key := item.Config.Scope + ":" + item.Config.Name
		if idx, ok := seen[key]; ok {
			out[idx] = item
			return
		}
		seen[key] = len(out)
		out = append(out, item)
	}

	for _, s := range cfg.Servers {
		if s.Scope == "" {
			s.Scope = mcp.ScopeUser
		}
		add(collectedMCPServer{Config: s, SourcePath: userCfgPath})
	}
	if store, serr := openPluginStore(); serr == nil && store != nil {
		for _, c := range store.Contributions() {
			if c.MCPFile == "" {
				continue
			}
			pc, perr := mcp.LoadConfig(c.MCPFile)
			if perr != nil {
				continue
			}
			for _, s := range pc.Servers {
				s.Scope = mcp.ScopePlugin
				add(collectedMCPServer{Config: s, SourcePath: c.MCPFile})
			}
		}
	}
	if cwd != "" {
		proj, perr := mcp.DiscoverProjectServers(cwd)
		if perr != nil {
			return nil, perr
		}
		for _, ps := range proj {
			add(collectedMCPServer{
				Config:       ps.Config,
				SourcePath:   ps.SourcePath,
				ConfigSHA256: ps.ConfigSHA256,
			})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Config.Name != out[j].Config.Name {
			return out[i].Config.Name < out[j].Config.Name
		}
		return out[i].Config.Scope < out[j].Config.Scope
	})
	return out, nil
}

func findCollectedServer(servers []collectedMCPServer, name string) (collectedMCPServer, bool) {
	// Prefer user scope, then plugin, then project if a name collides.
	for _, wantScope := range []string{mcp.ScopeUser, mcp.ScopePlugin, mcp.ScopeProject} {
		for _, s := range servers {
			if s.Config.Name == name && s.Config.Scope == wantScope {
				return s, true
			}
		}
	}
	return collectedMCPServer{}, false
}

func buildProbeOptions(cwd string, trust *mcp.TrustStore) mcp.ProbeOptions {
	var kr keyring.Keyring
	if mcpKeyringFn != nil {
		if k, err := mcpKeyringFn(); err == nil {
			kr = k
		}
	}
	return mcp.ProbeOptions{
		Timeout: mcpProbeTimeout,
		BaseEnv: os.Environ(),
		Dial: mcp.DialOptions{
			Sandbox:    mcpSandboxOpts(cwd),
			Keyring:    kr,
			HTTPClient: mcpHTTPClient,
		},
		ManifestDir: config.ConfigDir(),
		TrustStore:  trust,
		RepoRoot:    cwd,
	}
}

// cmdMCPManage handles the full `gty mcp` CLI lifecycle (MCP-1..3):
// list, status [name], doctor, get <name>, add, add-json, remove, enable,
// disable, import [source] [--apply], login <name>, logout <name>,
// reset-project-choices.
func cmdMCPManage(inv cli.Invocation, w io.Writer) int {
	cwd, _ := os.Getwd()
	switch inv.Command {
	case "list", "":
		return cmdMCPList(cwd, w)
	case "status":
		return cmdMCPStatus(inv, cwd, w)
	case "doctor":
		return cmdMCPDoctor(cwd, w)
	case "get":
		return cmdMCPGet(inv, cwd, w)
	case "add":
		return cmdMCPAdd(inv, cwd, w)
	case "add-json":
		return cmdMCPAddJSON(inv, cwd, w)
	case "remove":
		return cmdMCPRemove(inv, cwd, w)
	case "enable":
		return cmdMCPSetDisabled(inv, cwd, false, w)
	case "disable":
		return cmdMCPSetDisabled(inv, cwd, true, w)
	case "import":
		return cmdMCPImport(inv, w)
	case "login":
		return cmdMCPLogin(inv, cwd, w)
	case "logout":
		return cmdMCPLogout(inv, cwd, w)
	case "reset-project-choices":
		return cmdMCPResetProjectChoices(inv, cwd, w)
	default:
		fmt.Fprintf(mcpStderr, "gty mcp: unknown subcommand %q\n", inv.Command)
		return outcome.ExitUsage
	}
}

func cmdMCPList(cwd string, w io.Writer) int {
	servers, err := collectAllMCPServers(cwd, mcpConfigPath())
	if err != nil {
		fmt.Fprintln(mcpStderr, "gty:", err)
		return outcome.ExitError
	}
	if len(servers) == 0 {
		fmt.Fprintln(w, "no MCP servers configured")
		fmt.Fprintf(w, "add one: gty mcp add <name> --http <url>   or   gty mcp add <name> --stdio <command>\n")
		return outcome.ExitDone
	}
	trust, _ := mcp.LoadTrustStore(mcp.DefaultTrustPath())
	opts := buildProbeOptions(cwd, trust)
	for _, item := range servers {
		res := mcp.InspectServer(item.Config, opts)
		stateLabel := string(res.State)
		if res.PendingApproval {
			stateLabel = "pending approval"
		}
		target := mcpEndpointSummary(item.Config)
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", item.Config.Name, item.Config.Scope, item.Config.Transport, stateLabel, target)
	}
	return outcome.ExitDone
}

func cmdMCPStatus(inv cli.Invocation, cwd string, w io.Writer) int {
	servers, err := collectAllMCPServers(cwd, mcpConfigPath())
	if err != nil {
		fmt.Fprintln(mcpStderr, "gty:", err)
		return outcome.ExitError
	}
	trust, _ := mcp.LoadTrustStore(mcp.DefaultTrustPath())
	opts := buildProbeOptions(cwd, trust)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	var targetConfigs []mcp.ServerConfig
	if len(inv.Positionals) > 0 {
		name := inv.Positionals[0]
		found, ok := findCollectedServer(servers, name)
		if !ok {
			fmt.Fprintf(mcpStderr, "gty mcp status: no server named %q\n", name)
			return outcome.ExitError
		}
		targetConfigs = []mcp.ServerConfig{found.Config}
	} else {
		if len(servers) == 0 {
			fmt.Fprintln(w, "no MCP servers configured")
			return outcome.ExitDone
		}
		targetConfigs = make([]mcp.ServerConfig, len(servers))
		for i, s := range servers {
			targetConfigs[i] = s.Config
		}
	}

	results := mcp.ProbeAll(ctx, targetConfigs, opts)
	anyError := false
	for _, r := range results {
		detail := ""
		switch r.State {
		case mcp.StateConnected:
			detail = fmt.Sprintf("%s\t%d tools\t~%d tok", r.Latency.Round(time.Millisecond), r.ToolCount, r.SchemaTokens)
		case mcp.StatePending:
			detail = "pending approval (MCP_PROJECT_UNAPPROVED)"
		case mcp.StateDisabled:
			detail = "disabled"
		case mcp.StateError:
			anyError = true
			detail = r.ErrorText
		default:
			detail = string(r.State)
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", r.Server.Name, r.Server.Scope, r.State, detail)
	}
	if anyError {
		return outcome.ExitError
	}
	return outcome.ExitDone
}

func cmdMCPDoctor(cwd string, w io.Writer) int {
	mgr := newMCPManager(cwd)
	mgr.probeTimeout = mcpProbeTimeout
	mgr.keyringFn = mcpKeyringFn
	mgr.httpClient = mcpHTTPClient
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	checks := mgr.Doctor(ctx)
	anyFail := false
	for _, c := range checks {
		tag := strings.ToUpper(string(c.Status))
		if c.Status == "fail" {
			anyFail = true
		}
		fmt.Fprintf(w, "%-4s\t%s\t%s\n", tag, c.Name, c.Summary)
		if c.Fix != "" {
			fmt.Fprintf(w, "      fix: %s\n", c.Fix)
		}
	}
	if anyFail {
		return outcome.ExitError
	}
	return outcome.ExitDone
}

func cmdMCPGet(inv cli.Invocation, cwd string, w io.Writer) int {
	if len(inv.Positionals) == 0 {
		fmt.Fprintln(mcpStderr, "gty mcp get: needs a server name")
		return outcome.ExitUsage
	}
	name := inv.Positionals[0]
	servers, err := collectAllMCPServers(cwd, mcpConfigPath())
	if err != nil {
		fmt.Fprintln(mcpStderr, "gty:", err)
		return outcome.ExitError
	}
	item, ok := findCollectedServer(servers, name)
	if !ok {
		fmt.Fprintf(mcpStderr, "gty mcp get: no server named %q\n", name)
		return outcome.ExitError
	}
	s := item.Config
	trust, _ := mcp.LoadTrustStore(mcp.DefaultTrustPath())
	opts := buildProbeOptions(cwd, trust)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	res := mcp.ProbeServer(ctx, s, opts)

	fmt.Fprintf(w, "name:          %s\n", s.Name)
	fmt.Fprintf(w, "scope:         %s\n", s.Scope)
	fmt.Fprintf(w, "transport:     %s\n", s.Transport)
	fmt.Fprintf(w, "enabled:       %v\n", !s.Disabled)
	fmt.Fprintf(w, "status:        %s\n", res.State)
	red := redactorFor(cwd)
	for _, v := range s.Headers {
		red.AddLiteral(v)
	}
	for _, v := range s.Env {
		red.AddLiteral(v)
	}
	if s.Transport == mcp.HTTP {
		fmt.Fprintf(w, "url:           %s\n", red.Redact(redact.Redact(s.URL)))
	} else {
		fmt.Fprintf(w, "command:       %s\n", red.Redact(s.Command))
		if len(s.Args) > 0 {
			fmt.Fprintf(w, "args:          %s\n", red.Redact(strings.Join(s.Args, " ")))
		}
	}
	if len(s.Env) > 0 {
		keys := sortedMapKeys(s.Env)
		fmt.Fprintf(w, "env:           %s\n", strings.Join(keys, ", "))
	}
	if len(s.Headers) > 0 {
		// SEC-2: header values carry bearer tokens and API keys; only the names
		// are shown, matching env.
		keys := sortedMapKeys(s.Headers)
		fmt.Fprintf(w, "headers:       %s\n", strings.Join(keys, ", "))
	}
	if s.OAuth != nil {
		authState := "needs login"
		if opts.Dial.Keyring != nil && mcp.HasValidOAuthToken(ctx, opts.Dial.Keyring, s) {
			authState = "signed in (OS keyring)"
		}
		fmt.Fprintf(w, "oauth:         %s\n", authState)
	}
	if s.Scope == mcp.ScopeProject {
		sha := item.ConfigSHA256
		if sha == "" {
			sha = mcp.ProjectConfigHash(s)
		}
		dec := mcp.TrustPending
		if trust != nil {
			dec = trust.Decision(cwd, s.Name, sha)
		}
		shortSHA := sha
		if len(shortSHA) > 12 {
			shortSHA = shortSHA[:12]
		}
		fmt.Fprintf(w, "trust:         %s (sha256:%s)\n", dec, shortSHA)
	}
	if res.State == mcp.StateConnected {
		fmt.Fprintf(w, "latency:       %s\n", res.Latency.Round(time.Millisecond))
		fmt.Fprintf(w, "tools:         %d (~%d schema tokens)\n", res.ToolCount, res.SchemaTokens)
		for _, t := range res.Tools {
			fmt.Fprintf(w, "  - %s: %s\n", t.Name, t.Description)
		}
	} else if res.ErrorText != "" {
		fmt.Fprintf(w, "detail:        %s\n", res.ErrorText)
	}
	return outcome.ExitDone
}

func cmdMCPAdd(inv cli.Invocation, cwd string, w io.Writer) int {
	if len(inv.Positionals) == 0 {
		fmt.Fprintln(mcpStderr, "gty mcp add: needs a name")
		return outcome.ExitUsage
	}
	name := inv.Positionals[0]
	scope := inv.Flags["scope"]
	if scope == "" {
		scope = mcp.ScopeUser
	}
	if scope != mcp.ScopeUser && scope != mcp.ScopeProject {
		fmt.Fprintf(mcpStderr, "gty mcp add: --scope must be user or project (got %q)\n", scope)
		return outcome.ExitUsage
	}

	var sc mcp.ServerConfig
	sc.Name = name
	sc.Scope = scope

	httpURL := inv.Flags["http"]
	stdioCmd := inv.Flags["stdio"]
	var stdioArgs []string

	hasHTTP := httpURL != "" || inv.Bools["http"]
	hasStdio := stdioCmd != "" || inv.Bools["stdio"]
	if hasHTTP && hasStdio {
		fmt.Fprintln(mcpStderr, "gty mcp add: pass either --http or --stdio, not both")
		return outcome.ExitUsage
	}

	switch {
	case httpURL != "":
		sc.Transport = mcp.HTTP
		sc.URL = httpURL
	case inv.Bools["http"] && len(inv.Positionals) >= 2:
		sc.Transport = mcp.HTTP
		sc.URL = inv.Positionals[1]
	case stdioCmd != "":
		sc.Transport = mcp.Stdio
		sc.Command = stdioCmd
		stdioArgs = inv.Positionals[1:]
	case inv.Bools["stdio"] && len(inv.Positionals) >= 2:
		sc.Transport = mcp.Stdio
		sc.Command = inv.Positionals[1]
		stdioArgs = inv.Positionals[2:]
	default:
		fmt.Fprintln(mcpStderr, "gty mcp add: pass --http <url> or --stdio <command>")
		return outcome.ExitUsage
	}
	if len(stdioArgs) > 0 {
		sc.Args = stdioArgs
	}
	if rawEnv := inv.Flags["env"]; rawEnv != "" {
		envMap, err := parseKeyValueFlag(rawEnv, false)
		if err != nil {
			fmt.Fprintf(mcpStderr, "gty mcp add: --env: %v\n", err)
			return outcome.ExitUsage
		}
		sc.Env = envMap
	}
	if rawHeader := inv.Flags["header"]; rawHeader != "" {
		hdrMap, err := parseKeyValueFlag(rawHeader, true)
		if err != nil {
			fmt.Fprintf(mcpStderr, "gty mcp add: --header: %v\n", err)
			return outcome.ExitUsage
		}
		sc.Headers = hdrMap
	}

	targetPath := globalMCPConfigPath()
	if scope == mcp.ScopeProject {
		if cwd == "" {
			fmt.Fprintln(mcpStderr, "gty mcp add: cannot determine repository directory for --scope=project")
			return outcome.ExitError
		}
		targetPath = projectMCPConfigPath(cwd)
	}
	cfg, err := mcp.LoadConfig(targetPath)
	if err != nil {
		fmt.Fprintln(mcpStderr, "gty:", err)
		return outcome.ExitError
	}
	if err := cfg.AddServer(sc); err != nil {
		fmt.Fprintln(mcpStderr, "gty:", err)
		return outcome.ExitUsage
	}
	if err := cfg.Save(targetPath); err != nil {
		fmt.Fprintln(mcpStderr, "gty:", err)
		return outcome.ExitError
	}
	if scope == mcp.ScopeProject {
		fmt.Fprintf(w, "added project MCP server %s to %s (pending approval; review in /mcp)\n", name, targetPath)
	} else {
		fmt.Fprintf(w, "added MCP server %s\n", name)
	}
	return outcome.ExitDone
}

func cmdMCPAddJSON(inv cli.Invocation, cwd string, w io.Writer) int {
	if len(inv.Positionals) == 0 {
		fmt.Fprintln(mcpStderr, "gty mcp add-json: needs <name> (<json> | -)")
		return outcome.ExitUsage
	}
	name := inv.Positionals[0]
	var rawJSON []byte
	var err error
	if len(inv.Positionals) >= 2 && inv.Positionals[1] != "-" {
		rawJSON = []byte(inv.Positionals[1])
	} else if (len(inv.Positionals) >= 2 && inv.Positionals[1] == "-") || inv.Bools["stdin"] {
		rawJSON, err = io.ReadAll(io.LimitReader(mcpStdin, 1<<20))
		if err != nil {
			fmt.Fprintf(mcpStderr, "gty mcp add-json: read stdin: %v\n", err)
			return outcome.ExitError
		}
	} else {
		fmt.Fprintln(mcpStderr, "gty mcp add-json: needs JSON payload or '-' for stdin")
		return outcome.ExitUsage
	}

	sc, err := mcp.ParseServerEntryJSON(name, rawJSON)
	if err != nil {
		fmt.Fprintf(mcpStderr, "gty mcp add-json: invalid JSON: %v\n", err)
		return outcome.ExitUsage
	}
	scope := inv.Flags["scope"]
	if scope == "" {
		if sc.Scope != "" {
			scope = sc.Scope
		} else {
			scope = mcp.ScopeUser
		}
	}
	if scope != mcp.ScopeUser && scope != mcp.ScopeProject {
		fmt.Fprintf(mcpStderr, "gty mcp add-json: --scope must be user or project (got %q)\n", scope)
		return outcome.ExitUsage
	}
	sc.Scope = scope

	targetPath := globalMCPConfigPath()
	if scope == mcp.ScopeProject {
		targetPath = projectMCPConfigPath(cwd)
	}
	cfg, err := mcp.LoadConfig(targetPath)
	if err != nil {
		fmt.Fprintln(mcpStderr, "gty:", err)
		return outcome.ExitError
	}
	if err := cfg.AddServer(sc); err != nil {
		fmt.Fprintln(mcpStderr, "gty:", err)
		return outcome.ExitUsage
	}
	if err := cfg.Save(targetPath); err != nil {
		fmt.Fprintln(mcpStderr, "gty:", err)
		return outcome.ExitError
	}
	fmt.Fprintf(w, "added MCP server %s (%s)\n", sc.Name, sc.Scope)
	return outcome.ExitDone
}

func cmdMCPRemove(inv cli.Invocation, cwd string, w io.Writer) int {
	if len(inv.Positionals) == 0 {
		fmt.Fprintln(mcpStderr, "gty mcp remove: needs a name")
		return outcome.ExitUsage
	}
	targetPath := globalMCPConfigPath()
	if inv.Flags["scope"] == mcp.ScopeProject {
		targetPath = projectMCPConfigPath(cwd)
	}
	cfg, err := mcp.LoadConfig(targetPath)
	if err != nil {
		fmt.Fprintln(mcpStderr, "gty:", err)
		return outcome.ExitError
	}
	if !cfg.RemoveServer(inv.Positionals[0]) {
		fmt.Fprintf(mcpStderr, "gty mcp remove: no server named %q\n", inv.Positionals[0])
		return outcome.ExitError
	}
	if err := cfg.Save(targetPath); err != nil {
		fmt.Fprintln(mcpStderr, "gty:", err)
		return outcome.ExitError
	}
	fmt.Fprintf(w, "removed MCP server %s\n", inv.Positionals[0])
	return outcome.ExitDone
}

func cmdMCPSetDisabled(inv cli.Invocation, cwd string, disabled bool, w io.Writer) int {
	verb := "enable"
	if disabled {
		verb = "disable"
	}
	if len(inv.Positionals) == 0 {
		fmt.Fprintf(mcpStderr, "gty mcp %s: needs a name\n", verb)
		return outcome.ExitUsage
	}
	name := inv.Positionals[0]
	targetPath := globalMCPConfigPath()
	if inv.Flags["scope"] == mcp.ScopeProject {
		targetPath = projectMCPConfigPath(cwd)
	}
	cfg, err := mcp.LoadConfig(targetPath)
	if err != nil {
		fmt.Fprintln(mcpStderr, "gty:", err)
		return outcome.ExitError
	}
	if !cfg.SetDisabled(name, disabled) {
		fmt.Fprintf(mcpStderr, "gty mcp %s: no server named %q\n", verb, name)
		return outcome.ExitError
	}
	if err := cfg.Save(targetPath); err != nil {
		fmt.Fprintln(mcpStderr, "gty:", err)
		return outcome.ExitError
	}
	if disabled {
		fmt.Fprintf(w, "disabled MCP server %s\n", name)
	} else {
		fmt.Fprintf(w, "enabled MCP server %s\n", name)
	}
	return outcome.ExitDone
}

func cmdMCPImport(inv cli.Invocation, w io.Writer) int {
	srcArg := ""
	if len(inv.Positionals) > 0 {
		srcArg = inv.Positionals[0]
	}
	sources, err := mcp.ParseImportSource(srcArg)
	if err != nil {
		fmt.Fprintln(mcpStderr, "gty mcp import:", err)
		return outcome.ExitUsage
	}
	existing, err := mcp.LoadConfig(globalMCPConfigPath())
	if err != nil {
		fmt.Fprintln(mcpStderr, "gty:", err)
		return outcome.ExitError
	}
	home, _ := os.UserHomeDir()
	plan, err := mcp.PlanImport(sources, home, os.Getenv("XDG_CONFIG_HOME"), existing)
	if err != nil {
		fmt.Fprintln(mcpStderr, "gty:", err)
		return outcome.ExitError
	}

	apply := inv.Bools["apply"]
	modeLabel := "dry-run"
	if apply {
		modeLabel = "apply"
	}
	fmt.Fprintf(w, "mcp import (%s): %d to add · %d deduplicated · %d skipped\n",
		modeLabel, len(plan.ToAdd), len(plan.Deduped), len(plan.Skipped))
	for _, item := range plan.ToAdd {
		fmt.Fprintf(w, "  + %s (%s, %s, %s)\n", item.Config.Name, item.Source, item.Config.Transport, mcpEndpointSummary(item.Config))
		for _, note := range item.SecretsStripped {
			fmt.Fprintf(w, "      note: %s\n", note)
		}
	}
	for _, d := range plan.Deduped {
		fmt.Fprintf(w, "  = %s (%s): %s\n", d.Name, d.Source, d.Reason)
	}
	for _, s := range plan.Skipped {
		fmt.Fprintf(w, "  ! %s (%s): %s\n", s.Name, s.Source, s.Reason)
	}
	for _, warn := range plan.Warnings {
		fmt.Fprintf(w, "  warn: %s\n", warn)
	}
	if !apply {
		if len(plan.ToAdd) > 0 {
			fmt.Fprintln(w, "re-run with --apply to write imported servers to", globalMCPConfigPath())
		}
		return outcome.ExitDone
	}
	added, err := mcp.ApplyImport(plan, existing, globalMCPConfigPath())
	if err != nil {
		fmt.Fprintln(mcpStderr, "gty:", err)
		return outcome.ExitError
	}
	fmt.Fprintf(w, "imported %d MCP server(s) into %s\n", added, globalMCPConfigPath())
	return outcome.ExitDone
}

func cmdMCPLogin(inv cli.Invocation, cwd string, w io.Writer) int {
	if len(inv.Positionals) == 0 {
		fmt.Fprintln(mcpStderr, "gty mcp login: needs a server name")
		return outcome.ExitUsage
	}
	name := inv.Positionals[0]
	servers, err := collectAllMCPServers(cwd, mcpConfigPath())
	if err != nil {
		fmt.Fprintln(mcpStderr, "gty:", err)
		return outcome.ExitError
	}
	item, ok := findCollectedServer(servers, name)
	if !ok {
		fmt.Fprintf(mcpStderr, "gty mcp login: no server named %q\n", name)
		return outcome.ExitError
	}
	if item.Config.Scope == mcp.ScopeProject {
		trust, _ := mcp.LoadTrustStore(mcp.DefaultTrustPath())
		if err := mcp.CheckProjectApproval(trust, cwd, item.Config); err != nil {
			fmt.Fprintln(mcpStderr, "gty:", err)
			return outcome.ExitError
		}
	}
	kr, err := mcpKeyringFn()
	if err != nil {
		fmt.Fprintln(mcpStderr, "gty:", err)
		return outcome.ExitError
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	fmt.Fprintf(w, "opening browser to sign in to MCP server %s…\n", name)
	if _, err := mcp.OAuthLogin(ctx, item.Config, mcp.OAuthLoginOptions{
		HTTPClient:  mcpHTTPClient,
		OpenBrowser: mcpOpenBrowserFn,
		Keyring:     kr,
	}); err != nil {
		fmt.Fprintln(mcpStderr, "gty:", err)
		return outcome.ExitError
	}
	fmt.Fprintf(w, "signed in to MCP server %s (token saved in OS keyring)\n", name)
	return outcome.ExitDone
}

func cmdMCPLogout(inv cli.Invocation, cwd string, w io.Writer) int {
	if len(inv.Positionals) == 0 {
		fmt.Fprintln(mcpStderr, "gty mcp logout: needs a server name")
		return outcome.ExitUsage
	}
	name := inv.Positionals[0]
	srv := mcp.ServerConfig{Name: name}
	if servers, err := collectAllMCPServers(cwd, mcpConfigPath()); err == nil {
		if item, ok := findCollectedServer(servers, name); ok {
			srv = item.Config
		}
	}
	kr, err := mcpKeyringFn()
	if err != nil {
		fmt.Fprintln(mcpStderr, "gty:", err)
		return outcome.ExitError
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	existed, err := mcp.DeleteOAuthToken(ctx, kr, srv)
	if err != nil {
		fmt.Fprintln(mcpStderr, "gty:", err)
		return outcome.ExitError
	}
	if existed {
		fmt.Fprintf(w, "removed OAuth credentials for MCP server %s\n", name)
	} else {
		fmt.Fprintf(w, "no stored OAuth credentials for MCP server %s\n", name)
	}
	return outcome.ExitDone
}

func cmdMCPResetProjectChoices(inv cli.Invocation, cwd string, w io.Writer) int {
	trust, err := mcp.LoadTrustStore(mcp.DefaultTrustPath())
	if err != nil {
		fmt.Fprintln(mcpStderr, "gty:", err)
		return outcome.ExitError
	}
	var removed int
	if inv.Bools["all"] || cwd == "" {
		removed, err = trust.ResetAll()
	} else {
		removed, err = trust.ResetRepo(cwd)
	}
	if err != nil {
		fmt.Fprintln(mcpStderr, "gty:", err)
		return outcome.ExitError
	}
	fmt.Fprintf(w, "reset %d project MCP trust choice(s)\n", removed)
	return outcome.ExitDone
}

func mcpEndpointSummary(s mcp.ServerConfig) string {
	if s.Transport == mcp.HTTP {
		return redact.Redact(s.URL)
	}
	if len(s.Args) == 0 {
		return s.Command
	}
	return redact.Redact(s.Command + " " + strings.Join(s.Args, " "))
}

func sortedMapKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// parseKeyValueFlag splits a single K=V or comma-separated K1=V1,K2=V2 string
// into a map. Splitting on a comma only occurs when the following segment
// begins with a valid key assignment so commas inside values are preserved.
func parseKeyValueFlag(raw string, allowColon bool) (map[string]string, error) {
	segments := splitKVSegments(raw, allowColon)
	out := make(map[string]string, len(segments))
	for _, seg := range segments {
		seg = strings.TrimSpace(seg)
		if seg == "" {
			continue
		}
		k, v, ok := strings.Cut(seg, "=")
		if !ok && allowColon {
			k, v, ok = strings.Cut(seg, ":")
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if !ok || k == "" {
			return nil, fmt.Errorf("expected KEY=VALUE (got %q)", redact.Redact(seg))
		}
		out[k] = v
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("expected KEY=VALUE")
	}
	return out, nil
}

func splitKVSegments(raw string, allowColon bool) []string {
	parts := strings.Split(raw, ",")
	if len(parts) <= 1 {
		return parts
	}
	out := []string{parts[0]}
	for _, p := range parts[1:] {
		if startsWithKVKey(strings.TrimSpace(p), allowColon) {
			out = append(out, p)
		} else {
			out[len(out)-1] += "," + p
		}
	}
	return out
}

func startsWithKVKey(s string, allowColon bool) bool {
	sep := strings.IndexByte(s, '=')
	if sep < 0 && allowColon {
		sep = strings.IndexByte(s, ':')
	}
	if sep <= 0 {
		return false
	}
	key := s[:sep]
	return !strings.ContainsAny(key, " \t\r\n")
}
