package sandbox

import (
	"path/filepath"
	"strings"
	"testing"
)

// Panel #9: SBX-3 ReadDenyPaths and SeatbeltProfile must deny common home
// credential files (.git-credentials, .netrc, .npmrc, .pypirc, .docker/config.json,
// .kube, .gnupg, and Gemini OAuth token files).
func TestPanel9ReadDenyCredentialPaths(t *testing.T) {
	home := "/Users/alice"
	prof := SeatbeltProfile("/Users/alice/work", home, NetworkPolicy{})
	for _, rel := range []string{
		".git-credentials",
		".netrc",
		".npmrc",
		".pypirc",
		filepath.Join(".docker", "config.json"),
		".kube",
		".gnupg",
		filepath.Join(".gemini", "mcp-oauth-tokens-v2.json"),
		filepath.Join(".gemini", "oauth_creds.json"),
	} {
		abs := filepath.Join(home, rel)
		if !ReadDenied(abs, home) {
			t.Errorf("ReadDenied(%q) = false, want true", abs)
		}
		if !strings.Contains(prof, abs) {
			t.Errorf("SeatbeltProfile missing read deny for %q", abs)
		}
	}
}
