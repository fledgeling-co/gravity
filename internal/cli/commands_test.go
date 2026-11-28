package cli

import "testing"

// CLI-4: every command group in the PRD table is registered with a purpose.
func TestRegistryCoversPRD(t *testing.T) {
	wantGroups := []string{
		"", "sessions", "models", "auth", "config", "mcp", "tools", "policy",
		"migrate", "acp", "eval", "usage", "research", "image", "tts", "music",
		"video", "analyze", "transcribe", "files", "agent", "info", "doctor",
		"plugin", "marketplace", "skills",
		"worktree", "memory", "init", "completions", "update",
		"attach", "logs", "stop", "queue", "agents",
	}
	for _, g := range wantGroups {
		c, ok := LookupCommand(g)
		if !ok {
			t.Errorf("command group %q missing", g)
			continue
		}
		if c.Purpose == "" {
			t.Errorf("command %q has no purpose", g)
		}
	}
	if len(Registry) != len(wantGroups) {
		t.Errorf("registry has %d groups, want %d", len(Registry), len(wantGroups))
	}
}

func TestKnownCommand(t *testing.T) {
	if !KnownCommand("sessions", "resume") {
		t.Error("sessions resume should be known")
	}
	if !KnownCommand("sessions", "delete") {
		t.Error("sessions delete should be known")
	}
	if KnownCommand("sessions", "nonexistent") {
		t.Error("sessions nonexistent is not a command")
	}
	if !KnownCommand("usage", "") {
		t.Error("usage is a leaf and takes no subcommand")
	}
	if KnownCommand("auth", "") {
		t.Error("auth requires a subcommand")
	}
	if KnownCommand("nope", "x") {
		t.Error("unknown group should be unknown")
	}
}
