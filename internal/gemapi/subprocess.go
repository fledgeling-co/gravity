package gemapi

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// Shelling out to the gemini-api CLI (GAPI-1a). When a media tool spawns the CLI,
// Gravity passes its own active account's credential in the subprocess
// environment and scrubs any ambient auth the CLI would otherwise fall back to,
// so the spend draws on the right account and stays inside Gravity's credit
// accounting. In headless mode a request that cannot be reconciled fails fast
// with a structured error rather than an install prompt.

// authEnvVars are the environment variables the gemini-api CLI reads for auth.
// Gravity sets its own key and clears the rest so the CLI cannot silently use a
// different stored credential.
var authEnvVars = []string{
	"GEMINI_API_KEY",
	"GOOGLE_API_KEY",
	"GOOGLE_APPLICATION_CREDENTIALS",
	"GOOGLE_GENAI_USE_VERTEXAI",
	"GEMINI_API_CONFIG",
}

// SubprocessEnv builds the environment for a gemini-api subprocess (GAPI-1a). It
// starts from base (typically os.Environ()), removes every auth variable the CLI
// might read, and sets GEMINI_API_KEY to the active account's key, so the CLI
// authenticates as exactly the account Gravity chose.
func SubprocessEnv(base []string, apiKey string) []string {
	out := make([]string, 0, len(base)+1)
	for _, kv := range base {
		name := kv
		if i := strings.IndexByte(kv, '='); i >= 0 {
			name = kv[:i]
		}
		if isAuthVar(name) {
			continue // drop the CLI's own stored-auth path
		}
		out = append(out, kv)
	}
	out = append(out, "GEMINI_API_KEY="+apiKey)
	return out
}

func isAuthVar(name string) bool {
	for _, v := range authEnvVars {
		if v == name {
			return true
		}
	}
	return false
}

// CLIAvailable reports whether the gemini-api CLI can be found, by explicit path
// (--gemini-api-bin) or on PATH (GAPI-1).
func CLIAvailable(explicitBin string) (string, bool) {
	if explicitBin != "" {
		if fi, err := os.Stat(explicitBin); err == nil && !fi.IsDir() {
			return explicitBin, true
		}
		return "", false
	}
	if p, err := exec.LookPath("gemini-api"); err == nil {
		return p, true
	}
	return "", false
}

// SpawnMedia builds the command to run a media tool through the gemini-api CLI
// with the active account's credential injected (GAPI-1a). It returns a
// structured, actionable error — never an install prompt — when the CLI is
// absent or no API key is available, which is the headless failure ERR-5
// requires. The caller runs the returned *exec.Cmd.
func SpawnMedia(bin, tool, apiKey string, args []string) (*exec.Cmd, error) {
	if bin == "" {
		return nil, fmt.Errorf("media tool %q needs the gemini-api CLI, which was not found: set --gemini-api-bin or install it, then retry", tool)
	}
	if strings.TrimSpace(apiKey) == "" {
		return nil, fmt.Errorf("media tool %q needs an api-key account with billing (AUTH-16): run gty auth login and select an api-key account", tool)
	}
	cmd := exec.Command(bin, append([]string{tool}, args...)...)
	cmd.Env = SubprocessEnv(os.Environ(), apiKey)
	return cmd, nil
}
