package gemapi

import (
	"strings"
	"testing"
)

// GAPI-1a: the subprocess env carries Gravity's key and drops the CLI's own auth.
func TestSubprocessEnv(t *testing.T) {
	base := []string{"PATH=/bin", "GEMINI_API_KEY=cli-own", "GOOGLE_APPLICATION_CREDENTIALS=/x.json", "HOME=/h"}
	env := SubprocessEnv(base, "gravity-key")
	joined := strings.Join(env, "\n")
	if strings.Contains(joined, "cli-own") || strings.Contains(joined, "GOOGLE_APPLICATION_CREDENTIALS") {
		t.Errorf("CLI's own auth not scrubbed: %v", env)
	}
	if !strings.Contains(joined, "GEMINI_API_KEY=gravity-key") {
		t.Error("Gravity key not injected")
	}
	if !strings.Contains(joined, "PATH=/bin") || !strings.Contains(joined, "HOME=/h") {
		t.Error("non-auth env should be preserved")
	}
}

// GAPI-1a: a media tool with no CLI or no key fails fast with an actionable error,
// never an install prompt.
func TestSpawnMediaFailsFast(t *testing.T) {
	if _, err := SpawnMedia("", "tts", "k", nil); err == nil {
		t.Error("absent CLI should error")
	}
	if _, err := SpawnMedia("/bin/echo", "tts", "", nil); err == nil {
		t.Error("absent key should error")
	}
	cmd, err := SpawnMedia("/bin/echo", "tts", "k", []string{"hi"})
	if err != nil || cmd == nil {
		t.Fatalf("valid spawn failed: %v", err)
	}
	if !strings.Contains(strings.Join(cmd.Env, "\n"), "GEMINI_API_KEY=k") {
		t.Error("spawned command missing injected key")
	}
}
