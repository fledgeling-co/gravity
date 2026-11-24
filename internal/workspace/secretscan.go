package workspace

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// One redaction path (WS-6): the values in the workspace's secret files are
// collected once per run so every tool output — `cat .env`, `grep`, `printenv`,
// a test log that echoes a token — is scrubbed of them, not only view_file. The
// scan is bounded: it skips ignored and dependency directories and large files.

const (
	maxSecretScanFiles = 200
	maxSecretFileSize  = 256 << 10
)

// SecretValues returns the values in the workspace's secret files that a read
// would redact: every non-benign dotenv value in each form it can appear in, and
// the whole content of a raw key file. Values shorter than 6 characters are left
// out so a redaction cannot blank common words. truncated reports that the scan
// stopped at its file cap or skipped an oversized secret file, so some values may
// be missing and the caller should say so rather than fail open in silence.
func SecretValues(root string, skip func(rel string, dir bool) bool) (vals []string, truncated bool) {
	seen := map[string]bool{}
	add := func(v string) {
		v = strings.Trim(strings.TrimSpace(v), `"'`)
		if len(v) >= 6 && !seen[v] {
			seen[v] = true
			vals = append(vals, v)
		}
	}
	files := 0
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if files >= maxSecretScanFiles {
			truncated = true
			return filepath.SkipAll
		}
		rel, _ := filepath.Rel(root, p)
		if rel != "." && skip != nil && skip(rel, d.IsDir()) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			switch d.Name() {
			case "node_modules", ".git", "vendor", ".venv", "dist", "build":
				return filepath.SkipDir
			}
			return nil
		}
		if !IsSecretFile(d.Name()) {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		if info.Size() > maxSecretFileSize {
			truncated = true
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		files++
		if RawKeyFile(d.Name()) {
			add(string(data))
			return nil
		}
		for _, e := range parseDotenv(string(data)) {
			if e.Parsed && isBenignValue(e.Key, e.Value) {
				continue
			}
			for _, f := range e.secretForms() { // an unparsed line is a value: fail closed
				add(f)
			}
		}
		return nil
	})
	return vals, truncated
}

// Rehydrate makes an edit to a redacted secret file value-preserving (WS-6): in
// the edited text, a KEY=<redacted:…> line takes the real value for that key
// from the file on disk, so a placeholder is never written over a real value. A
// line the agent changed to a literal value keeps the agent's value; a new key
// keeps whatever the agent wrote. Lines that were wholly redacted (not
// KEY=VALUE) are restored from the original by position when unchanged.
func Rehydrate(edited, real string) string {
	realVals := map[string]string{}
	realLines := strings.Split(real, "\n")
	for _, line := range realLines {
		if eq := strings.IndexByte(line, '='); eq > 0 {
			realVals[strings.TrimSpace(line[:eq])] = line[eq+1:]
		}
	}
	out := strings.Split(edited, "\n")
	for i, line := range out {
		if !strings.Contains(line, "<redacted:") {
			continue
		}
		if eq := strings.IndexByte(line, '='); eq > 0 {
			key := strings.TrimSpace(line[:eq])
			if v, ok := realVals[key]; ok && strings.HasPrefix(strings.TrimSpace(line[eq+1:]), "<redacted:") {
				out[i] = line[:eq+1] + v
			}
			continue
		}
		if strings.TrimSpace(line) == "<redacted:secret>" && i < len(realLines) {
			out[i] = realLines[i]
		}
	}
	return strings.Join(out, "\n")
}
