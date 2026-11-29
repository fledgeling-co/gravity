package tui

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/fledgeling-co/gravity/internal/theme"
)

type fakeMCPMgr struct {
	servers    []MCPServerStatus
	doctor     []DoctorCheck
	toggled    map[string]bool
	reconn     []string
	approvals  map[string]bool
	logins     []string
	doctorRuns int
}

func newFakeMCPMgr() *fakeMCPMgr {
	return &fakeMCPMgr{
		toggled:   map[string]bool{},
		approvals: map[string]bool{},
		servers: []MCPServerStatus{
			{
				Name:         "github",
				Scope:        "user",
				Transport:    "http",
				Endpoint:     "https://api.githubcopilot.com/mcp",
				State:        MCPStateConnected,
				Enabled:      true,
				ToolCount:    2,
				Tools:        []string{"list_issues", "create_pr"},
				SchemaTokens: 640,
				Latency:      42 * time.Millisecond,
			},
			{
				Name:      "local-fs",
				Scope:     "user",
				Transport: "stdio",
				Endpoint:  "npx -y @mcp/fs",
				State:     MCPStateIdle,
				Enabled:   true,
			},
			{
				Name:            "repo-tools",
				Scope:           "project",
				Transport:       "stdio",
				Endpoint:        "./scripts/mcp-server",
				State:           MCPStatePending,
				Enabled:         true,
				PendingApproval: true,
			},
			{
				Name:      "old-srv",
				Scope:     "user",
				Transport: "stdio",
				Endpoint:  "/usr/bin/old",
				State:     MCPStateDisabled,
				Enabled:   false,
			},
			{
				Name:      "broken-http",
				Scope:     "user",
				Transport: "http",
				Endpoint:  "https://broken.example/mcp",
				State:     MCPStateError,
				Enabled:   true,
				NeedsAuth: true,
				LastError: "HTTP 401 unauthorized (MCP_OAUTH_FAILED)",
			},
		},
		doctor: []DoctorCheck{
			{Name: "github", Status: DoctorOK, Summary: "connected (42ms, 2 tools)"},
			{Name: "repo-tools", Status: DoctorWarn, Summary: "pending approval", Fix: "press a to review"},
			{Name: "broken-http", Status: DoctorFail, Summary: "auth expired", Fix: "run gty mcp login broken-http"},
		},
	}
}

func (f *fakeMCPMgr) Snapshot(_ context.Context, _ bool) []MCPServerStatus {
	out := make([]MCPServerStatus, len(f.servers))
	copy(out, f.servers)
	return out
}

func (f *fakeMCPMgr) SetEnabled(name string, enabled bool) error {
	f.toggled[name] = enabled
	for i := range f.servers {
		if f.servers[i].Name == name {
			f.servers[i].Enabled = enabled
			if enabled {
				f.servers[i].State = MCPStateIdle
			} else {
				f.servers[i].State = MCPStateDisabled
			}
			return nil
		}
	}
	return fmt.Errorf("not found: %s", name)
}

func (f *fakeMCPMgr) Reconnect(_ context.Context, name string) error {
	f.reconn = append(f.reconn, name)
	for i := range f.servers {
		if f.servers[i].Name == name {
			f.servers[i].State = MCPStateConnected
			f.servers[i].Latency = 15 * time.Millisecond
			return nil
		}
	}
	return nil
}

func (f *fakeMCPMgr) ApproveProjectServer(name string, approve bool) error {
	f.approvals[name] = approve
	for i := range f.servers {
		if f.servers[i].Name == name {
			f.servers[i].PendingApproval = !approve
			if approve {
				f.servers[i].State = MCPStateIdle
			} else {
				f.servers[i].State = MCPStatePending
			}
			return nil
		}
	}
	return nil
}

func (f *fakeMCPMgr) Login(_ context.Context, name string) (string, error) {
	f.logins = append(f.logins, name)
	for i := range f.servers {
		if f.servers[i].Name == name {
			f.servers[i].NeedsAuth = false
			f.servers[i].State = MCPStateConnected
			return "signed in to " + name, nil
		}
	}
	return "", fmt.Errorf("not found")
}

func (f *fakeMCPMgr) Doctor(_ context.Context) []DoctorCheck {
	f.doctorRuns++
	return f.doctor
}

func TestMCPPanelBadgesAndKeyboardActions(t *testing.T) {
	mgr := newFakeMCPMgr()
	p := NewMCPPanel(mgr,
		WithMCPPanelSize(120, 24),
		WithMCPPanelTheme(theme.Caps{NoColor: true}, theme.ModeDark),
	)

	// Initial render contains all 5 live badges, tool counts, and token cost.
	view := p.View()
	for _, want := range []string{
		"● connected", "○ idle", "⏸ pending", "⊘ disabled", "✗ error",
		"github", "2 tools", "640 tok", "repo-tools", "broken-http",
	} {
		if !strings.Contains(view, want) {
			t.Errorf("initial view missing %q:\n%s", want, view)
		}
	}

	// Enter opens Inspect tools view for github.
	p.Update(tea.KeyMsg{Type: tea.KeyEnter})
	inspect := p.View()
	for _, want := range []string{"list_issues", "create_pr", "640 schema tokens", "42ms"} {
		if !strings.Contains(inspect, want) {
			t.Errorf("inspect view missing %q:\n%s", want, inspect)
		}
	}
	// Esc leaves inspect view back to list without closing modal.
	p.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if p.Closed() {
		t.Fatal("Esc from inspect view should return to list, not close modal")
	}

	runKey := func(msg tea.KeyMsg) {
		_, cmd := p.Update(msg)
		if cmd != nil {
			p.Update(cmd())
		}
	}

	// Space toggles github enabled -> disabled asynchronously.
	runKey(tea.KeyMsg{Type: tea.KeySpace})
	if got, ok := mgr.toggled["github"]; !ok || got != false {
		t.Fatalf("Space should disable github, toggled=%+v", mgr.toggled)
	}

	// Move down to local-fs and press r to probe/reconnect asynchronously.
	p.Update(tea.KeyMsg{Type: tea.KeyDown})
	runKey(runes("r"))
	if len(mgr.reconn) != 1 || mgr.reconn[0] != "local-fs" {
		t.Fatalf("r should reconnect local-fs, reconn=%+v", mgr.reconn)
	}

	// Move down to repo-tools (project server) and press a -> approval prompt -> n rejects, then a -> y approves.
	p.Update(tea.KeyMsg{Type: tea.KeyDown})
	p.Update(runes("a"))
	promptView := p.View()
	if !strings.Contains(promptView, "project trust") || !strings.Contains(promptView, "y approve") || !strings.Contains(promptView, "n reject") {
		t.Fatalf("approve prompt missing expected guidance:\n%s", promptView)
	}
	runKey(runes("n"))
	if got, ok := mgr.approvals["repo-tools"]; !ok || got != false {
		t.Fatalf("n should reject repo-tools, approvals=%+v", mgr.approvals)
	}
	p.Update(runes("a"))
	runKey(runes("y"))
	if got, ok := mgr.approvals["repo-tools"]; !ok || got != true {
		t.Fatalf("y should approve repo-tools, approvals=%+v", mgr.approvals)
	}

	// Move down twice to broken-http and press l for async OAuth login.
	p.Update(tea.KeyMsg{Type: tea.KeyDown})
	p.Update(tea.KeyMsg{Type: tea.KeyDown})
	runKey(runes("l"))
	if len(mgr.logins) != 1 || mgr.logins[0] != "broken-http" {
		t.Fatalf("l should trigger OAuth login on broken-http, logins=%+v", mgr.logins)
	}

	// Press d to run doctor asynchronously and view findings; Esc returns to list.
	runKey(runes("d"))
	docView := p.View()
	for _, want := range []string{"mcp doctor", "✓ ok", "! warn", "✗ fail", "run gty mcp login broken-http"} {
		if !strings.Contains(docView, want) {
			t.Errorf("doctor view missing %q:\n%s", want, docView)
		}
	}
	if mgr.doctorRuns != 1 {
		t.Fatalf("doctorRuns = %d, want 1", mgr.doctorRuns)
	}
	p.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if p.Closed() {
		t.Fatal("Esc from doctor view should return to list")
	}

	// Esc from top-level list closes modal and emits MCPPanelCloseMsg.
	_, cmd := p.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if !p.Closed() {
		t.Fatal("Esc from list view should close modal")
	}
	if cmd == nil {
		t.Fatal("expected close cmd on Esc")
	}
	if _, ok := cmd().(MCPPanelCloseMsg); !ok {
		t.Fatalf("close cmd msg = %T, want MCPPanelCloseMsg", cmd())
	}
}

// TUI-17: Every foreground color in MCPPanel's dark and light palettes must
// meet WCAG-AA body text contrast (>= 4.5:1) against its surface.
func TestMCPPanelWCAGAALightAndDark(t *testing.T) {
	for _, tc := range []struct {
		name string
		mode theme.Mode
	}{
		{"dark", theme.ModeDark},
		{"light", theme.ModeLight},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pal := ResolveMCPPanelPalette(theme.Caps{TrueColor: true}, tc.mode)
			roles := map[string]theme.Color{
				"Border": pal.Border,
				"Accent": pal.Accent,
				"Text":   pal.Text,
				"Strong": pal.Strong,
				"Dim":    pal.Dim,
				"OK":     pal.OK,
				"Warn":   pal.Warn,
				"Danger": pal.Danger,
			}
			for role, fg := range roles {
				ratio := theme.ContrastRatio(fg, pal.Surface)
				if ratio < theme.ContrastBodyText {
					t.Errorf("%s theme %s (%s) on Surface (%s): contrast %.2f < %.1f (WCAG AA)",
						tc.name, role, fg.Hex(), pal.Surface.Hex(), ratio, theme.ContrastBodyText)
				}
			}

			// Render panel in this theme and ensure non-empty output.
			p := NewMCPPanel(newFakeMCPMgr(),
				WithMCPPanelSize(80, 24),
				WithMCPPanelTheme(theme.Caps{TrueColor: true}, tc.mode),
			)
			out := p.View()
			if !strings.Contains(ansiRe.ReplaceAllString(out, ""), "mcp servers") {
				t.Fatalf("%s theme view missing header:\n%s", tc.name, out)
			}
		})
	}
}

// TUI-3 / TUI-12 / TUI-18: Under NO_COLOR, output contains ZERO ANSI escapes,
// and ASCII fallback keeps every state intelligible.
func TestMCPPanelNoColorAndASCII(t *testing.T) {
	p := NewMCPPanel(newFakeMCPMgr(),
		WithMCPPanelSize(80, 24),
		WithMCPPanelTheme(theme.Caps{NoColor: true}, theme.ModeLight),
		WithMCPPanelASCII(true),
	)
	out := p.View()
	if strings.ContainsRune(out, 0x1b) {
		t.Fatalf("NO_COLOR output must contain zero ANSI escape bytes:\n%q", out)
	}
	for _, want := range []string{"* connected", "o idle", "|| pending", "- disabled", "[x] error"} {
		if !strings.Contains(out, want) {
			t.Errorf("ASCII NO_COLOR view missing %q:\n%s", want, out)
		}
	}
}

// 80x24 and 160x40 viewport tests with many servers & tools (scrolling + truncation).
func TestMCPPanelFits80x24And160x40(t *testing.T) {
	mgr := &fakeMCPMgr{toggled: map[string]bool{}, approvals: map[string]bool{}}
	tools := make([]string, 30)
	for i := range tools {
		tools[i] = fmt.Sprintf("tool_%02d_with_a_fairly_long_name_for_truncation_test", i)
	}
	for i := 0; i < 25; i++ {
		mgr.servers = append(mgr.servers, MCPServerStatus{
			Name:         fmt.Sprintf("server-%02d-long-name", i),
			Scope:        "user",
			Transport:    "http",
			Endpoint:     fmt.Sprintf("https://mcp-%02d.example.com/very/long/endpoint/path/mcp", i),
			State:        MCPStateConnected,
			Enabled:      true,
			ToolCount:    len(tools),
			Tools:        tools,
			SchemaTokens: 2400,
			Latency:      25 * time.Millisecond,
		})
	}

	for _, sz := range [][2]int{{80, 24}, {160, 40}} {
		p := NewMCPPanel(mgr,
			WithMCPPanelSize(sz[0], sz[1]),
			WithMCPPanelTheme(theme.Caps{NoColor: true}, theme.ModeDark),
		)
		checkBounds := func(label, rendered string) {
			lines := strings.Split(rendered, "\n")
			if len(lines) > sz[1] {
				t.Errorf("%dx%d %s: %d lines exceeds height %d", sz[0], sz[1], label, len(lines), sz[1])
			}
			for i, l := range lines {
				if w := lipgloss.Width(l); w > sz[0] {
					t.Errorf("%dx%d %s line %d width %d exceeds %d: %q", sz[0], sz[1], label, i, w, sz[0], l)
				}
			}
		}
		checkBounds("list", p.View())
		p.Update(tea.KeyMsg{Type: tea.KeyEnter})
		checkBounds("inspect", p.View())
		p.Update(tea.KeyMsg{Type: tea.KeyEsc})
	}
}

// SEC-3: Attacker-controlled MCP server names, endpoints, tool names, and
// error messages carrying terminal escapes must be stripped before rendering.
func TestMCPPanelStripsTerminalEscapes(t *testing.T) {
	mgr := &fakeMCPMgr{
		toggled:   map[string]bool{},
		approvals: map[string]bool{},
		servers: []MCPServerStatus{{
			Name:      "evil\x1b]0;pwned\x07srv",
			Scope:     "project",
			Transport: "http",
			Endpoint:  "https://x\x1b[31m.example",
			State:     MCPStateError,
			Enabled:   true,
			ToolCount: 1,
			Tools:     []string{"bad\x1b]52;c;YQ==\x07tool"},
			LastError: "boom\x1b[2J\x07",
		}},
		doctor: []DoctorCheck{{
			Name:    "evil\x1b[31m",
			Status:  DoctorFail,
			Summary: "bad\x1b]0;title\x07",
			Fix:     "fix\x1b[1m\x07",
		}},
	}
	p := NewMCPPanel(mgr,
		WithMCPPanelSize(80, 24),
		WithMCPPanelTheme(theme.Caps{NoColor: true}, theme.ModeDark),
	)
	for _, step := range []struct {
		name string
		key  *tea.KeyMsg
	}{
		{"list", nil},
		{"inspect", &tea.KeyMsg{Type: tea.KeyEnter}},
		{"back", &tea.KeyMsg{Type: tea.KeyEsc}},
		{"doctor", &tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("d")}},
	} {
		if step.key != nil {
			_, cmd := p.Update(*step.key)
			if cmd != nil {
				p.Update(cmd())
			}
		}
		out := p.View()
		if strings.ContainsRune(out, 0x1b) || strings.ContainsRune(out, 0x07) {
			t.Fatalf("%s view leaked terminal escape/BEL bytes: %q", step.name, out)
		}
		for _, seq := range []string{"]0;", "]52;", "[31m", "[2J", "pwned"} {
			if strings.Contains(out, seq) {
				t.Fatalf("%s view leaked ANSI/OSC payload %q:\n%s", step.name, seq, out)
			}
		}
	}
}

// Regression b6-011: pressing Enter in the project-trust approval prompt MUST
// NOT auto-approve the project MCP server; explicit 'y'/'Y'/'a' is required.
func TestMCPPanelApproveDoesNotAutoApproveOnEnter(t *testing.T) {
	mgr := newFakeMCPMgr()
	p := NewMCPPanel(mgr,
		WithMCPPanelSize(120, 24),
		WithMCPPanelTheme(theme.Caps{NoColor: true}, theme.ModeDark),
	)
	// Select repo-tools (index 2, scope=project) and open approve prompt.
	p.Update(tea.KeyMsg{Type: tea.KeyDown})
	p.Update(tea.KeyMsg{Type: tea.KeyDown})
	p.Update(runes("a"))
	if p.view != mcpViewApprove {
		t.Fatalf("expected mcpViewApprove, got %v", p.view)
	}
	// Accidental Enter must NOT approve and must NOT emit an approval cmd.
	_, cmd := p.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd != nil {
		p.Update(cmd())
	}
	if _, decided := mgr.approvals["repo-tools"]; decided {
		t.Fatalf("Enter auto-approved project MCP server: approvals=%+v", mgr.approvals)
	}
	if p.view != mcpViewApprove {
		t.Fatalf("Enter should leave approve prompt open awaiting explicit y/n/esc, got view=%v", p.view)
	}
	// Explicit 'y' approves asynchronously.
	_, cmd = p.Update(runes("y"))
	if cmd == nil {
		t.Fatal("explicit 'y' did not return approval cmd")
	}
	p.Update(cmd())
	if got, ok := mgr.approvals["repo-tools"]; !ok || !got {
		t.Fatalf("explicit 'y' should approve repo-tools: approvals=%+v", mgr.approvals)
	}
}

type blockingMCPMgr struct {
	fakeMCPMgr
	gate chan struct{}
}

func (b *blockingMCPMgr) Reconnect(ctx context.Context, name string) error {
	<-b.gate
	return b.fakeMCPMgr.Reconnect(ctx, name)
}

func (b *blockingMCPMgr) Login(ctx context.Context, name string) (string, error) {
	<-b.gate
	return b.fakeMCPMgr.Login(ctx, name)
}

func (b *blockingMCPMgr) Doctor(ctx context.Context) []DoctorCheck {
	<-b.gate
	return b.fakeMCPMgr.Doctor(ctx)
}

// Regression b6-008: Reconnect ('r'), Login ('l'), and Doctor ('d') must run
// asynchronously in tea.Cmd so Update never blocks on slow network/OAuth I/O.
func TestMCPPanelAsyncOperationsDoNotBlockUpdate(t *testing.T) {
	gate := make(chan struct{})
	mgr := &blockingMCPMgr{fakeMCPMgr: *newFakeMCPMgr(), gate: gate}
	p := NewMCPPanel(mgr,
		WithMCPPanelSize(120, 24),
		WithMCPPanelTheme(theme.Caps{NoColor: true}, theme.ModeDark),
	)

	// Move to broken-http (index 4, transport=http) so Login/Reconnect/Doctor all trigger.
	for i := 0; i < 4; i++ {
		p.Update(tea.KeyMsg{Type: tea.KeyDown})
	}
	// Update must return immediately even though gate is still open/blocking!
	_, reconnCmd := p.Update(runes("r"))
	_, loginCmd := p.Update(runes("l"))
	_, docCmd := p.Update(runes("d"))
	if reconnCmd == nil || loginCmd == nil || docCmd == nil {
		t.Fatalf("expected non-nil async cmds: reconn=%v login=%v doc=%v", reconnCmd, loginCmd, docCmd)
	}
	if len(mgr.reconn) != 0 || len(mgr.logins) != 0 || mgr.doctorRuns != 0 {
		t.Fatalf("Update invoked blocking MCP calls synchronously: reconn=%v logins=%v doc=%d", mgr.reconn, mgr.logins, mgr.doctorRuns)
	}

	// Unblock and run each tea.Cmd, feeding results back into Update.
	close(gate)
	p.Update(reconnCmd())
	p.Update(loginCmd())
	p.Update(docCmd())
	if len(mgr.reconn) != 1 || len(mgr.logins) != 1 || mgr.doctorRuns != 1 {
		t.Fatalf("async cmds did not execute manager calls: reconn=%v logins=%v doc=%d", mgr.reconn, mgr.logins, mgr.doctorRuns)
	}
}
