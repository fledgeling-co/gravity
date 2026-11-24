package runtime

import (
	"os"
	"path/filepath"
	"testing"
)

// TestMain gives every test in this package its own HOME and XDG directories
// and a dummy API key, so no test reads or writes the user's real config, state
// or keychain.
func TestMain(m *testing.M) {
	home, err := os.MkdirTemp("", "gravity-test-home-")
	if err != nil {
		panic(err)
	}
	for k, v := range map[string]string{
		"HOME":            home,
		"XDG_CONFIG_HOME": filepath.Join(home, ".config"),
		"XDG_STATE_HOME":  filepath.Join(home, ".local", "state"),
		"XDG_CACHE_HOME":  filepath.Join(home, ".cache"),
		"GEMINI_API_KEY":  "test-dummy-key",
	} {
		os.Setenv(k, v)
	}
	code := m.Run()
	os.RemoveAll(home)
	os.Exit(code)
}
