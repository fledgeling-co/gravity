package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	xterm "github.com/charmbracelet/x/term"

	"github.com/fledgeling-co/gravity/internal/account"
	"github.com/fledgeling-co/gravity/internal/cli"
	"github.com/fledgeling-co/gravity/internal/config"
	"github.com/fledgeling-co/gravity/internal/diag"
	"github.com/fledgeling-co/gravity/internal/gemapi"
	"github.com/fledgeling-co/gravity/internal/mcp"
	"github.com/fledgeling-co/gravity/internal/model"
	"github.com/fledgeling-co/gravity/internal/outcome"
	"github.com/fledgeling-co/gravity/internal/policy"
	"github.com/fledgeling-co/gravity/internal/redact"
	"github.com/fledgeling-co/gravity/internal/theme"
)

// The CLI screens drawn in the design of record (docs/design/tui/specs/doctor,
// auth, usage): one glyph-led row per item coloured by state, a header naming
// the command, and the fix under anything that needs one. Colour degrades with
// the terminal (lipgloss drops it when stdout is not a colour terminal).

type cliStyles struct {
	st            theme.Styles
	ok, warn, bad lipgloss.Style
}

func newCLIStyles() cliStyles {
	caps := theme.Detect()
	c := cliStyles{st: theme.NewStylesForMode(caps, theme.Mode(setting("theme")))}
	if caps.NoColor {
		c.ok, c.warn, c.bad = lipgloss.NewStyle(), lipgloss.NewStyle(), lipgloss.NewStyle()
	} else {
		c.ok = lipgloss.NewStyle().Foreground(lipgloss.Color("#81C995"))
		c.warn = lipgloss.NewStyle().Foreground(lipgloss.Color("#F6C445"))
		c.bad = lipgloss.NewStyle().Foreground(lipgloss.Color("#F28B82"))
	}
	return c
}

func padTo(s string, n int) string {
	if w := lipgloss.Width(s); w < n {
		return s + strings.Repeat(" ", n-w)
	}
	return s + " "
}

// cmdDoctor runs the token-free checks (LOG-3) and prints the doctor frame.
// With --bundle (or --bundle=<path>), it also writes a redacted tar.gz
// diagnostic archive whose contents match diag.BundleContents (LOG-4).
func cmdDoctor(inv cli.Invocation, w io.Writer) int {
	c := newCLIStyles()
	results := diag.NewDoctor(standardChecks()...).Run()
	if inv.Bools["bundle"] || inv.Flags["bundle"] != "" {
		dst := strings.TrimSpace(inv.Flags["bundle"])
		cwd, _ := os.Getwd()
		if dst == "" {
			// CWE-377: an O_EXCL 0600 file in a private 0700 dir, never a
			// guessable timestamp path in shared /tmp.
			data, err := buildDoctorBundle(results, redactorFor(cwd))
			if err == nil {
				dst, err = writeExclusiveTemp("gravity-doctor-*", "gravity-doctor-*.tar.gz", data)
			}
			if err != nil {
				fmt.Fprintln(os.Stderr, "gty doctor --bundle:", err)
				return outcome.ExitError
			}
		} else if err := writeDoctorBundle(dst, results, redactorFor(cwd)); err != nil {
			fmt.Fprintln(os.Stderr, "gty doctor --bundle:", err)
			return outcome.ExitError
		}
		fmt.Fprintf(w, "wrote redacted diagnostic bundle: %s\n", dst)
		fmt.Fprintf(w, "contents: %s\n", strings.Join(diag.BundleContents, ", "))
		return outcome.ExitDone
	}
	fmt.Fprintln(w, c.st.Accent.Render(fmt.Sprintf("gty doctor   ·   %d checks", len(results))))
	fmt.Fprintln(w)
	ok, warn, missing, failed := 0, 0, 0, 0
	for _, r := range results {
		glyph, style := "✓", c.ok
		switch {
		case !r.Pass && r.Optional:
			glyph, style = "✗", c.bad
			missing++
		case !r.Pass:
			glyph, style = "✗", c.bad
			failed++
		case r.Warn:
			glyph, style = "⚠", c.warn
			warn++
		default:
			ok++
		}
		fmt.Fprintln(w, style.Render(glyph+" "+padTo(r.Name, 14)+r.Detail))
		if r.Fix != "" && (!r.Pass || r.Warn) {
			fmt.Fprintln(w, c.st.Dim.Render(strings.Repeat(" ", 16)+"fix  "+r.Fix))
		}
	}
	fmt.Fprintln(w)
	sum := fmt.Sprintf("%d ok", ok)
	if warn > 0 {
		sum += fmt.Sprintf(" · %d warning", warn)
		if warn > 1 {
			sum += "s"
		}
	}
	if failed > 0 {
		sum += fmt.Sprintf(" · %d failed", failed)
	}
	if missing > 0 {
		sum += fmt.Sprintf(" · %d missing (optional)", missing)
	}
	fmt.Fprintln(w, c.st.Text.Render(sum))
	if failed > 0 {
		return outcome.ExitError
	}
	return outcome.ExitDone
}

// writeDoctorBundle writes a 0600 tar.gz archive containing every item named in
// diag.BundleContents, scrubbed through red — the workspace redactor carrying
// the API key, redact.env values and workspace secret-file literals, not just
// the default patterns (LOG-2, LOG-4, SEC-2).
func writeDoctorBundle(dst string, results []diag.CheckResult, red *redact.Redactor) error {
	data, err := buildDoctorBundle(results, red)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	return os.WriteFile(dst, data, 0o600)
}

// buildDoctorBundle renders the redacted diagnostic tar.gz archive in memory.
func buildDoctorBundle(results []diag.CheckResult, red *redact.Redactor) ([]byte, error) {
	if red == nil {
		return nil, fmt.Errorf("doctor bundle needs a redactor")
	}
	var doctorBuf strings.Builder
	for _, r := range results {
		status := "PASS"
		switch {
		case !r.Pass && r.Optional:
			status = "MISSING (optional)"
		case !r.Pass:
			status = "FAIL"
		case r.Warn:
			status = "WARN"
		}
		fmt.Fprintf(&doctorBuf, "%-18s %-14s %s\n", status, r.Name, r.Detail)
		if r.Fix != "" && (!r.Pass || r.Warn) {
			fmt.Fprintf(&doctorBuf, "                   fix: %s\n", r.Fix)
		}
	}

	var cfgBuf strings.Builder
	if resolved, err := configResolver().List(); err == nil {
		for _, rv := range resolved {
			fmt.Fprintf(&cfgBuf, "%-28s %-16s (%s)\n", rv.Key, rv.Value, rv.Source)
		}
	}

	versions := fmt.Sprintf("gty: %s\ngo:  %s\nos:  %s/%s\n", version, goruntime.Version(), goruntime.GOOS, goruntime.GOARCH)
	diagText := "no diagnostic log recorded in this invocation (pass --log-file=<path> on a run to capture one)\n"
	if logPath := diagLogPath(); logPath != "" {
		if raw, err := os.ReadFile(logPath); err == nil {
			diagText = string(raw)
		}
	}

	entries := []struct {
		name string
		body string
	}{
		{"manifest.txt", strings.Join(diag.BundleContents, "\n") + "\n"},
		{"versions.txt", versions},
		{"doctor.txt", doctorBuf.String()},
		{"config.txt", cfgBuf.String()},
		{"diagnostic.log", diagText},
	}

	var archive bytes.Buffer
	gz := gzip.NewWriter(&archive)
	tw := tar.NewWriter(gz)
	now := time.Now().UTC()
	for _, e := range entries {
		clean := []byte(red.Redact(e.body))
		hdr := &tar.Header{
			Name:    "gravity-doctor/" + e.name,
			Mode:    0o600,
			Size:    int64(len(clean)),
			ModTime: now,
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return nil, err
		}
		if _, err := tw.Write(clean); err != nil {
			return nil, err
		}
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	if err := gz.Close(); err != nil {
		return nil, err
	}
	return archive.Bytes(), nil
}

// standardChecks are the token-free diagnostic checks (LOG-3): the sandbox,
// account state, the agy binary, backend reachability, the api key, MCP servers,
// the terminal, the config directory and the optional gemini-api CLI.
func standardChecks() []diag.Check {
	return []diag.Check{
		{Name: "sandbox", Run: func() diag.CheckResult {
			if _, err := exec.LookPath("bwrap"); err == nil {
				return diag.CheckResult{Name: "sandbox", Pass: true, Detail: "bubblewrap available"}
			}
			if _, err := exec.LookPath("sandbox-exec"); err == nil {
				return diag.CheckResult{Name: "sandbox", Pass: true, Detail: "sandbox-exec available"}
			}
			return diag.CheckResult{Name: "sandbox", Pass: false, Detail: "no OS sandbox — commands would run unsandboxed",
				Fix: "install bubblewrap (Linux), or run with --no-sandbox knowingly"}
		}},
		{Name: "account", Run: func() diag.CheckResult {
			store, _ := account.Load(accountsPath())
			if store != nil {
				if a, ok := store.Active(); ok {
					if a.TOSDisabled {
						return diag.CheckResult{Name: "account", Pass: false,
							Detail: a.ID + " is disabled for a terms-of-service violation",
							Fix:    account.DecideRefusal(account.RefusalTOSViolation).Fix}
					}
					return diag.CheckResult{Name: "account", Pass: true, Detail: a.ID + " · " + string(a.Mode) + " signed in"}
				}
			}
			if resolveAPIKey() != "" {
				return diag.CheckResult{Name: "account", Pass: true, Detail: "api-key from the environment or keychain"}
			}
			return diag.CheckResult{Name: "account", Pass: true, Warn: true, Detail: "not signed in",
				Fix: "gty auth login, or /login in the TUI"}
		}},
		{Name: "agy binary", Run: func() diag.CheckResult {
			if p, err := exec.LookPath("agy"); err == nil {
				return diag.CheckResult{Name: "agy binary", Pass: true, Detail: displayDir(p)}
			}
			return diag.CheckResult{Name: "agy binary", Pass: true, Warn: true,
				Detail: "not found — only the subscription backend needs it", Fix: "install agy to use a Google subscription"}
		}},
		{Name: "backend", Run: func() diag.CheckResult {
			host := strings.TrimPrefix(strings.TrimPrefix(apiHost(), "https://"), "http://")
			if u, err := url.Parse(apiHost()); err == nil && u.Host != "" {
				host = u.Host
			}
			addr := host
			if !strings.Contains(addr, ":") {
				addr += ":443"
			}
			conn, err := net.DialTimeout("tcp", addr, 3*time.Second)
			if err != nil {
				return diag.CheckResult{Name: "backend", Pass: false, Detail: host + " unreachable",
					Fix: "check the network or proxy; the error was: " + err.Error()}
			}
			conn.Close()
			return diag.CheckResult{Name: "backend", Pass: true, Detail: host + " reachable"}
		}},
		{Name: "api-key", Run: func() diag.CheckResult {
			if resolveAPIKey() == "" {
				return diag.CheckResult{Name: "api-key", Pass: true, Warn: true,
					Detail: "none configured — deep research and media tools are off",
					Fix:    "gty usage --explain to set up a key, or /login in the TUI"}
			}
			return diag.CheckResult{Name: "api-key", Pass: true, Detail: "found (environment or keychain)"}
		}},
		{Name: "mcp", Run: func() diag.CheckResult {
			cfg, err := mcp.LoadConfig(mcpConfigPath())
			if err != nil {
				return diag.CheckResult{Name: "mcp", Pass: false, Detail: "config unreadable", Fix: err.Error()}
			}
			if len(cfg.Servers) == 0 {
				return diag.CheckResult{Name: "mcp", Pass: true, Detail: "no servers configured"}
			}
			return diag.CheckResult{Name: "mcp", Pass: true, Detail: fmt.Sprintf("%d servers configured", len(cfg.Servers))}
		}},
		{Name: "network", Run: func() diag.CheckResult {
			cwd, _ := os.Getwd()
			pol, perr := loadPolicy(cwd)
			if perr != nil {
				return diag.CheckResult{Name: "network", Pass: false, Detail: perr.Error(), Fix: "fix the JSON in the named policy.json (or remove it)"}
			}
			var hosts []string
			for _, r := range pol.Rules {
				if r.Effect == policy.Allow && r.Host != "" {
					hosts = append(hosts, r.Host)
				}
			}
			if len(hosts) == 0 {
				return diag.CheckResult{Name: "network", Pass: true, Detail: "sandboxed commands are offline (no hosts allowed)"}
			}
			if goruntime.GOOS != "darwin" {
				return diag.CheckResult{Name: "network", Pass: true, Warn: true,
					Detail: fmt.Sprintf("%d hosts allowed, but the allowlist proxy is enforced on macOS only; sandboxed commands here stay offline", len(hosts)),
					Fix:    "run the command outside the sandbox (--no-sandbox) if it needs the network"}
			}
			return diag.CheckResult{Name: "network", Pass: true, Detail: fmt.Sprintf("%d hosts allowed through the loopback proxy: %s", len(hosts), strings.Join(hosts, ", "))}
		}},
		{Name: "terminal", Run: func() diag.CheckResult {
			caps := theme.Detect()
			depth := "256 colour"
			switch {
			case caps.NoColor:
				depth = "no colour"
			case caps.TrueColor:
				depth = "truecolor"
			}
			detail := depth
			if cols, rows, err := xterm.GetSize(os.Stdout.Fd()); err == nil {
				detail += fmt.Sprintf(" · %dx%d", cols, rows)
			}
			return diag.CheckResult{Name: "terminal", Pass: true, Detail: detail}
		}},
		{Name: "config", Run: func() diag.CheckResult {
			dir := config.ConfigDir()
			if err := os.MkdirAll(dir, 0o700); err != nil {
				return diag.CheckResult{Name: "config", Pass: false, Detail: err.Error(), Fix: "check permissions on " + dir}
			}
			return diag.CheckResult{Name: "config", Pass: true, Detail: displayDir(dir)}
		}},
		{Name: "gemini-api", Run: func() diag.CheckResult {
			if p, ok := gemapi.CLIAvailable(""); ok {
				return diag.CheckResult{Name: "gemini-api", Pass: true, Detail: displayDir(p)}
			}
			return diag.CheckResult{Name: "gemini-api", Pass: false, Optional: true,
				Detail: "not installed — media tools are off (deep research still works)",
				Fix:    "install the gemini-api CLI, or pass --gemini-api-bin <path> (optional)"}
		}},
	}
}

// authList prints the auth frame: accounts as a table, the active one marked ❯.
func authList(w io.Writer, accts []account.Account, active account.Account, envKey bool) {
	c := newCLIStyles()
	fmt.Fprintln(w, c.st.Accent.Render("gty auth list")+c.st.Dim.Render("    ·    gty auth switch <id> · gty auth login to add"))
	fmt.Fprintln(w)
	fmt.Fprintln(w, c.st.Dim.Render("  "+padTo("ACCOUNT", 24)+padTo("MODE", 16)+padTo("TIER", 14)+"STATE"))
	fmt.Fprintln(w, c.st.Dim.Render("  "+strings.Repeat("─", 66)))
	if len(accts) == 0 && envKey {
		fmt.Fprintln(w, c.st.Accent.Render("❯ ")+c.st.Strong.Render(padTo("api-key", 24))+padTo("api-key", 16)+padTo("—", 14)+"from the environment or keychain")
		return
	}
	for _, a := range accts {
		state := "ready"
		if a.TOSDisabled {
			state = c.bad.Render("disabled (terms of service)")
		}
		tier := a.Tier
		if tier == "" {
			tier = "—"
		}
		row := padTo(a.ID, 24) + padTo(string(a.Mode), 16) + padTo(tier, 14) + state
		if a.ID == active.ID {
			fmt.Fprintln(w, c.st.Accent.Render("❯ ")+c.st.Strong.Render(row))
		} else {
			fmt.Fprintln(w, "  "+c.st.Text.Render(row))
		}
	}
	if len(accts) > 1 {
		fmt.Fprintln(w)
		fmt.Fprintln(w, c.st.Dim.Render("failover   when the active account hits its limit, calls move to the next account in this list"))
	}
}

// usageView prints the usage frame: the account, what can be read locally, and
// where the balance lives (the public API does not report plan credits).
func usageView(w io.Writer, key bool) int {
	c := newCLIStyles()
	fmt.Fprintln(w, c.st.Accent.Render("gty usage"))
	store, _ := account.Load(accountsPath())
	acct := "api-key from the environment or keychain"
	if store != nil {
		if a, ok := store.Active(); ok {
			acct = a.ID + "  (" + string(a.Mode) + ")"
		}
	}
	if !key && acct == "api-key from the environment or keychain" {
		acct = "not signed in"
	}
	fmt.Fprintln(w, c.st.Dim.Render("account  "+acct+"    ·    as of "+time.Now().Format("15:04")))
	fmt.Fprintln(w)
	fmt.Fprintln(w, c.st.Dim.Render("api-key account"))
	if key {
		fmt.Fprintln(w, "  "+c.st.Strong.Render("plan credits")+"   "+c.st.Text.Render("not readable from the API — see https://aistudio.google.com/billing"))
		fmt.Fprintln(w, "  "+c.st.Strong.Render("prices")+"         "+c.st.Text.Render(priceLine()))
	} else {
		fmt.Fprintln(w, "  "+c.bad.Render("no key")+"   "+c.st.Text.Render("gty usage --explain to set one up, or /login in the TUI"))
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w, c.st.Dim.Render("subscription quota is read per model during a run on a subscription account (AUTH-15)"))
	if !key {
		return outcome.ExitError
	}
	return outcome.ExitDone
}

// priceLine summarises the built-in models' per-million prices (§8.2).
func priceLine() string {
	var parts []string
	for _, md := range model.NewRegistry().List() {
		parts = append(parts, fmt.Sprintf("%s $%.2f/$%.2f", strings.TrimPrefix(md.ID, "gemini-4-"), md.Price.InputPerM, md.Price.OutputPerM))
	}
	return strings.Join(parts, " · ") + " per 1M in/out"
}
