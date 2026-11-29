package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/fledgeling-co/gravity/internal/account"
	"github.com/fledgeling-co/gravity/internal/acp"
	"github.com/fledgeling-co/gravity/internal/agydrive"
	"github.com/fledgeling-co/gravity/internal/cli"
	"github.com/fledgeling-co/gravity/internal/config"
	"github.com/fledgeling-co/gravity/internal/ext"
	"github.com/fledgeling-co/gravity/internal/mcp"
	"github.com/fledgeling-co/gravity/internal/model"
	"github.com/fledgeling-co/gravity/internal/outcome"
	"github.com/fledgeling-co/gravity/internal/runtime"
)

// cmdModels lists or describes the models in Gravity's registry (MODEL-11,
// MODEL-14), showing thinking levels, per-1M pricing, and the configured
// default model. Passing --live queries the active backend's dynamic catalog
// (falling back cleanly to the static registry with an honest notice).
func cmdModels(inv cli.Invocation, w io.Writer) int {
	reg := model.NewRegistry()
	if inv.Command == "describe" && len(inv.Positionals) > 0 {
		raw := inv.Positionals[0]
		m, ok := reg.Get(raw)
		if !ok {
			var known []string
			for _, item := range reg.List() {
				known = append(known, item.ID)
			}
			res := model.ResolveModelSlug(raw, known)
			if res.AutoCorrected {
				if cm, ok2 := reg.Get(res.Resolved); ok2 {
					fmt.Fprintf(w, "note: %s\n", res.Notice)
					m, ok = cm, true
				}
			}
			if !ok {
				fmt.Fprintf(os.Stderr, "gty models describe: %s\n", res.Notice)
				return outcome.ExitError
			}
		}
		fmt.Fprintf(w, "id:          %s\n", m.ID)
		fmt.Fprintf(w, "description: %s\n", m.Description)
		fmt.Fprintf(w, "levels:      %s\n", joinLevels(m.Levels))
		fmt.Fprintf(w, "price (/1M): input=$%.2f output=$%.2f cached=$%.2f\n",
			m.Price.InputPerM, m.Price.OutputPerM, m.Price.CachedInputPerM)
		return outcome.ExitDone
	}
	fmt.Fprintf(w, "default model: %s (override with model.default or GRAVITY_MODEL_DEFAULT)\n\n", defaultModelID())
	if inv.Bools["live"] {
		cfg := model.CatalogConfig{Static: reg}
		if selectedBackend == "gateway" {
			ep, key, _ := resolveGatewayEndpoint()
			cfg.Backend = model.BackendGateway
			cfg.Endpoint = ep
			cfg.APIKey = key
		} else if key := resolveAPIKey(); key != "" {
			cfg.Backend = model.BackendAPIKey
			cfg.Endpoint = apiHost()
			cfg.APIKey = key
		}
		cat := model.NewCatalog(cfg)
		entries, fromLive, ferr := cat.List(context.Background())
		if ferr != nil {
			fmt.Fprintf(w, "note: live catalog fetch failed (%v); showing static registry\n\n", ferr)
		} else if fromLive {
			fmt.Fprintf(w, "source: live catalog (%d models)\n\n", len(entries))
		}
		for _, e := range entries {
			fmt.Fprintf(w, "%-30s  in=$%-4.2f out=$%-5.2f cached=$%-4.2f  [%s]  %s\n",
				e.ID, e.Price.InputPerM, e.Price.OutputPerM, e.Price.CachedInputPerM,
				joinLevels(e.Levels), e.Description)
		}
		return outcome.ExitDone
	}
	for _, m := range reg.List() {
		fmt.Fprintf(w, "%-22s  in=$%-4.2f out=$%-5.2f cached=$%-4.2f  [%s]  %s\n",
			m.ID, m.Price.InputPerM, m.Price.OutputPerM, m.Price.CachedInputPerM,
			joinLevels(m.Levels), m.Description)
	}
	return outcome.ExitDone
}

func joinLevels(levels []model.ThinkingLevel) string {
	parts := make([]string, len(levels))
	for i, l := range levels {
		parts[i] = string(l)
	}
	return strings.Join(parts, ",")
}

// cmdMigrate plans or applies migrations from agy, claude, or codex into
// Gravity (CFG-6, EXT-13): `gty migrate <agy|claude|codex> [--scope repo|user] [--apply]`.
// Dry-run prints the exact migration plan without touching disk; `--apply`
// writes instructions, skills, and deduplicated secret-free MCP entries with
// timestamped `.bak` backups.
func cmdMigrate(inv cli.Invocation, w io.Writer) int {
	src := strings.ToLower(strings.TrimSpace(inv.Command))
	if src != "agy" && src != "claude" && src != "codex" {
		fmt.Fprintln(os.Stderr, "gty migrate: needs a source: agy, claude, or codex (usage: gty migrate <agy|claude|codex> [--scope=user|repo] [--apply])")
		return outcome.ExitUsage
	}
	scope := strings.TrimSpace(inv.Flags["scope"])
	if scope == "" {
		scope = "user"
	}
	apply := inv.Bools["apply"]
	cwd, _ := os.Getwd()
	home, _ := os.UserHomeDir()

	plan, err := ext.MigrateApply(src, scope, cwd, home, apply)
	if err != nil {
		fmt.Fprintln(os.Stderr, "gty migrate:", err)
		return outcome.ExitError
	}
	fmt.Fprint(w, plan.Format())
	if src == "agy" && scope == "user" {
		rep := evalMigrateFrom(home)
		if rep.Mode != "" {
			fmt.Fprintf(w, "permission.mode: %s\n", rep.Mode)
		}
		if len(rep.Unmapped) > 0 {
			fmt.Fprintf(w, "unmapped settings: %s\n", strings.Join(rep.Unmapped, ", "))
		}
	}
	return outcome.ExitDone
}

// evalMigrateFrom reads real agy files under home/.gemini (GEMINI.md,
// antigravity-cli/settings.json, config/mcp_config.json, skills, rules) and
// deduplicates MCP entries against Gravity's existing MCP config.
func evalMigrateFrom(home string) config.MigrationReport {
	a := readAgySettings(home)
	routerKeys := map[string]bool{}
	if cfgs, err := mcp.LoadConfig(filepath.Join(config.ConfigDir(), "mcp.json")); err == nil {
		for _, s := range cfgs.Servers {
			if s.Command != "" {
				routerKeys[s.Command] = true
			}
			if s.URL != "" {
				routerKeys[s.URL] = true
			}
		}
	}
	return config.MigrateAgy(a, routerKeys)
}

func readAgySettings(home string) config.AgySettings {
	var a config.AgySettings
	if home == "" {
		return a
	}
	gemDir := filepath.Join(home, ".gemini")
	if _, err := os.Stat(filepath.Join(gemDir, "GEMINI.md")); err == nil {
		a.InstructionFiles = append(a.InstructionFiles, filepath.Join(gemDir, "GEMINI.md"))
	}
	// Read antigravity-cli/settings.json (agy 1.5+) or legacy settings.json.
	for _, rel := range []string{filepath.Join("antigravity-cli", "settings.json"), "settings.json"} {
		data, err := os.ReadFile(filepath.Join(gemDir, rel))
		if err != nil {
			continue
		}
		var raw map[string]any
		if json.Unmarshal(data, &raw) != nil {
			continue
		}
		for k, v := range raw {
			switch k {
			case "agentMode":
				if s, ok := v.(string); ok && a.Mode == "" {
					a.Mode = s
				}
			case "mcpServers":
				parseMCPMap(v, &a.MCP)
			default:
				if a.Extra == nil {
					a.Extra = map[string]string{}
				}
				a.Extra[k] = fmt.Sprint(v)
			}
		}
		break
	}
	// Read antigravity-cli's config/mcp_config.json if present.
	if data, err := os.ReadFile(filepath.Join(gemDir, "config", "mcp_config.json")); err == nil {
		var raw map[string]any
		if json.Unmarshal(data, &raw) == nil {
			parseMCPMap(raw["mcpServers"], &a.MCP)
		}
	}
	// Discover skills and rules directories.
	for _, dir := range []string{filepath.Join(gemDir, "antigravity-cli", "skills"), filepath.Join(gemDir, "skills")} {
		if ents, err := os.ReadDir(dir); err == nil {
			for _, e := range ents {
				if e.IsDir() {
					a.Skills = append(a.Skills, e.Name())
				}
			}
		}
	}
	if ents, err := os.ReadDir(filepath.Join(gemDir, "rules")); err == nil {
		for _, e := range ents {
			if !e.IsDir() {
				a.Rules = append(a.Rules, e.Name())
			}
		}
	}
	return a
}

func parseMCPMap(raw any, out *[]config.AgyMCPServer) {
	m, ok := raw.(map[string]any)
	if !ok {
		return
	}
	for name, entry := range m {
		em, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		srv := config.AgyMCPServer{Name: name}
		if c, ok := em["command"].(string); ok {
			srv.Command = c
		}
		if u, ok := em["url"].(string); ok {
			srv.URL = u
		} else if u, ok := em["serverUrl"].(string); ok {
			srv.URL = u
		}
		if srv.Command != "" || srv.URL != "" {
			*out = append(*out, srv)
		}
	}
}

// acpTurnRunner keeps per-session conversation history across session/prompt
// turns so multi-turn ACP clients (editors, Harbor) retain context (EXT-6).
type acpTurnRunner struct {
	mu        sync.Mutex
	histories map[string][]model.Content
	driveSess map[string]*acpDriveSession
}

type acpDriveSession struct {
	mu        sync.Mutex
	sess      *agydrive.Session
	remoteSID string
}

func newACPTurnRunner() *acpTurnRunner {
	return &acpTurnRunner{
		histories: map[string][]model.Content{},
		driveSess: map[string]*acpDriveSession{},
	}
}

func (r *acpTurnRunner) closeAll() {
	r.mu.Lock()
	defer r.mu.Unlock()
	for id, ds := range r.driveSess {
		if ds != nil && ds.sess != nil {
			_ = ds.sess.Close()
		}
		delete(r.driveSess, id)
	}
}

// cmdACP runs the real Agent Client Protocol stdio server (EXT-6, `gty acp`)
// so editors and benchmark harnesses (such as Harbor's `acp:gty`) can drive
// Gravity over JSON-RPC 2.0 with stateful multi-turn sessions.
func cmdACP(w io.Writer) int {
	cwd, _ := os.Getwd()
	runner := newACPTurnRunner()
	defer runner.closeAll()
	srv := &acp.Server{
		Version:    version,
		DefaultCWD: cwd,
		RunTurn:    runner.runTurn,
	}
	if err := srv.Serve(context.Background(), os.Stdin, w); err != nil {
		fmt.Fprintln(os.Stderr, "gty acp:", err)
		return outcome.ExitError
	}
	return outcome.ExitDone
}

// runTurn executes one ACP session/prompt turn through Gravity's real runtime,
// preserving per-session conversation state across turns: MODEL-9 drive-agy
// keeps one live driven ACP session per sessionID; direct/api-key runs retain
// l.History per sessionID.
func (r *acpTurnRunner) runTurn(ctx context.Context, sessionID, cwd, promptText string, emit func(kind, text string)) (string, error) {
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	mode := runtime.PermissionMode(defaultPermissionIn(cwd))
	store, _ := account.Load(accountsPath())
	active, hasActive := account.Account{}, false
	if store != nil {
		active, hasActive = store.Active()
	}
	choice := resolveBackend(active, hasActive, selectedBackend)
	if choice.Blocked != "" {
		return "", fmt.Errorf("%s", choice.Blocked)
	}
	if zdrOnlyEnabledIn(cwd) {
		gwURL, _, gwOpenAI := "", "", false
		if selectedBackend == "gateway" {
			gwURL, _, gwOpenAI = resolveGatewayEndpoint()
		}
		if err := checkZDRForBackend(true, selectedBackend, choice.Mode, gwURL, gwOpenAI); err != nil {
			return "", err
		}
	}
	if choice.Mode == account.Subscription && canDriveAgyIn(cwd, selectedBackend) {
		r.mu.Lock()
		ds := r.driveSess[sessionID]
		if ds == nil {
			ds = &acpDriveSession{}
			r.driveSess[sessionID] = ds
		}
		r.mu.Unlock()

		ds.mu.Lock()
		defer ds.mu.Unlock()
		if ds.sess == nil {
			agyPath := agyBinaryPath()
			if agyPath == "" {
				return "", fmt.Errorf("agy binary not found for subscription ACP turn")
			}
			gtyPath, err := os.Executable()
			if err != nil {
				return "", err
			}
			sess, err := agydrive.SpawnWithOptions(context.Background(), agyPath, "", false, agydrive.SpawnOptions{
				OnPermission: agydrive.AllowOnly("gravity", coreToolNames()...),
			})
			if err != nil {
				return "", err
			}
			if _, err := sess.Client.Initialize(ctx); err != nil {
				_ = sess.Close()
				return "", err
			}
			servers := []agydrive.MCPServer{{
				Name:    "gravity",
				Command: gtyPath,
				Args:    buildACPToolsArgs(cwd, string(mode), "", runAddDirs),
			}}
			sid, err := sess.Client.NewSession(ctx, cwd, servers, agydrive.ToolGuidance)
			if err != nil {
				_ = sess.Close()
				return "", err
			}
			ds.sess = sess
			ds.remoteSID = sid
		}
		ds.sess.Client.SetOnUpdate(func(u agydrive.Update) {
			if u.Kind == "agent_message_chunk" && u.Text != "" {
				emit("agent_message_chunk", u.Text)
			}
		})
		defer ds.sess.Client.SetOnUpdate(nil)
		res, err := ds.sess.Client.PromptFull(ctx, ds.remoteSID, promptText)
		if err != nil {
			return "", err
		}
		return res.StopReason, nil
	}

	l, env, code := prepareLoop(cwd, defaultModelIDIn(cwd), mode, selectedBackend)
	if code != 0 {
		return "", fmt.Errorf("failed to initialize Gravity runtime (exit %d)", code)
	}
	defer env.Close()
	r.mu.Lock()
	if prev := r.histories[sessionID]; len(prev) > 0 {
		l.History = append([]model.Content{}, prev...)
	}
	r.mu.Unlock()
	l.OnText = func(s string) { emit("agent_message_chunk", s) }
	res, err := l.Run(ctx, promptText)
	r.mu.Lock()
	r.histories[sessionID] = append([]model.Content{}, l.History...)
	r.mu.Unlock()
	if err != nil {
		return "", err
	}
	if ctx.Err() != nil {
		return "cancelled", nil
	}
	switch res.Outcome {
	case outcome.Error:
		return "", fmt.Errorf("%s", res.Reason)
	case outcome.NeedsApproval:
		return "refusal", nil
	case outcome.BudgetExhausted:
		return "max_tokens", nil
	case outcome.Stalled:
		return "max_turn_requests", nil
	default:
		return "end_turn", nil
	}
}
