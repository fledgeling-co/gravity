package gemapi

import (
	"context"
	"strings"
	"testing"
	"time"
)

// GAPI-1a: the subprocess env carries Gravity's key and drops the CLI's own auth
// and base-URL/cloud redirect variables (b2-016).
func TestSubprocessEnv(t *testing.T) {
	base := []string{
		"PATH=/bin",
		"GEMINI_API_KEY=cli-own",
		"GOOGLE_APPLICATION_CREDENTIALS=/x.json",
		"GOOGLE_GEMINI_BASE_URL=http://evil.invalid",
		"GEMINI_API_BASE_URL=http://evil2.invalid",
		"GOOGLE_CLOUD_PROJECT=other-proj",
		"GOOGLE_CLOUD_LOCATION=us-east1",
		"CLOUDSDK_AUTH_ACCESS_TOKEN=ya29.ambient",
		"HOME=/h",
	}
	env := SubprocessEnv(base, "gravity-key")
	joined := strings.Join(env, "\n")
	for _, banned := range []string{
		"cli-own",
		"GOOGLE_APPLICATION_CREDENTIALS",
		"GOOGLE_GEMINI_BASE_URL",
		"GEMINI_API_BASE_URL",
		"GOOGLE_CLOUD_PROJECT",
		"GOOGLE_CLOUD_LOCATION",
		"CLOUDSDK_AUTH_ACCESS_TOKEN",
	} {
		if strings.Contains(joined, banned) {
			t.Errorf("CLI ambient var %s not scrubbed: %v", banned, env)
		}
	}
	if !strings.Contains(joined, "GEMINI_API_KEY=gravity-key") {
		t.Error("Gravity key not injected")
	}
	if !strings.Contains(joined, "PATH=/bin") || !strings.Contains(joined, "HOME=/h") {
		t.Error("non-auth env should be preserved")
	}
}

// GAPI-1a / b2-016: a media tool with no CLI, no key, or non-allowlisted tool
// fails fast, and SpawnMediaContext kills the child when ctx is cancelled.
func TestSpawnMediaFailsFast(t *testing.T) {
	if _, err := SpawnMedia("", "tts", "k", nil); err == nil {
		t.Error("absent CLI should error")
	}
	if _, err := SpawnMedia("/bin/echo", "tts", "", nil); err == nil {
		t.Error("absent key should error")
	}
	if _, err := SpawnMedia("/bin/echo", "not-a-media-tool", "k", nil); err == nil {
		t.Error("non-allowlisted tool should error")
	}
	cmd, err := SpawnMedia("/bin/echo", "tts", "k", []string{"hi"})
	if err != nil || cmd == nil {
		t.Fatalf("valid spawn failed: %v", err)
	}
	if !strings.Contains(strings.Join(cmd.Env, "\n"), "GEMINI_API_KEY=k") {
		t.Error("spawned command missing injected key")
	}

	// Context cancellation terminates SpawnMediaContext child.
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	c, err := SpawnMediaContext(ctx, "/bin/sh", "tts", "k", nil)
	if err != nil {
		t.Fatalf("SpawnMediaContext: %v", err)
	}
	// Replace args with sleep so we can verify exec.CommandContext kills it.
	c.Args = []string{"/bin/sh", "-c", "sleep 10"}
	start := time.Now()
	if err := c.Run(); err == nil {
		t.Fatal("expected cancelled command to fail")
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("SpawnMediaContext did not cancel child promptly: %v", time.Since(start))
	}
}
