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
			if e.benign() {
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
// the edited text, a KEY=<redacted:…> line takes the real value (including all
// lines of a multi-line quoted dotenv value) for that key from the file on disk
// and skips its adjacent placeholder continuation lines, so inserting or
// deleting lines above a multi-line secret never corrupts it. A line the agent
// changed to a literal value keeps the agent's value; a new key keeps whatever
// the agent wrote. Wholly redacted non-KEY=VALUE lines are restored from the
// original unparsed entries rather than arbitrary shifted line indexes.
func Rehydrate(edited, real string) string {
	type realKV struct {
		rawValue  string
		contLines int
	}
	type unparsedLine struct {
		idx  int
		line string
		used bool
	}

	realLines := strings.Split(real, "\n")
	byPrefix := map[string][]realKV{}
	byKey := map[string][]realKV{}
	var unparsed []*unparsedLine
	unparsedByIdx := map[int]*unparsedLine{}

	for _, e := range parseDotenv(real) {
		if !e.Parsed {
			if e.Start >= 0 && e.Start < len(realLines) {
				u := &unparsedLine{idx: e.Start, line: realLines[e.Start]}
				unparsed = append(unparsed, u)
				unparsedByIdx[e.Start] = u
			}
			continue
		}
		if e.Start < 0 || e.End >= len(realLines) {
			continue
		}
		origEq := strings.IndexByte(realLines[e.Start], '=')
		if origEq <= 0 {
			continue
		}
		parts := make([]string, 0, e.End-e.Start+1)
		parts = append(parts, realLines[e.Start][origEq+1:])
		for j := e.Start + 1; j <= e.End; j++ {
			parts = append(parts, realLines[j])
		}
		kv := realKV{
			rawValue:  strings.Join(parts, "\n"),
			contLines: e.End - e.Start,
		}
		pref := strings.TrimSpace(e.Prefix)
		byPrefix[pref] = append(byPrefix[pref], kv)
		if e.Key != "" && e.Key != pref {
			byKey[e.Key] = append(byKey[e.Key], kv)
		}
	}

	prefCursor := map[string]int{}
	keyCursor := map[string]int{}
	lookupKV := func(prefix, bareKey string) (realKV, bool) {
		if list := byPrefix[prefix]; len(list) > 0 {
			idx := prefCursor[prefix]
			if idx >= len(list) {
				idx = len(list) - 1
			} else {
				prefCursor[prefix] = idx + 1
			}
			return list[idx], true
		}
		if list := byKey[bareKey]; len(list) > 0 {
			idx := keyCursor[bareKey]
			if idx >= len(list) {
				idx = len(list) - 1
			} else {
				keyCursor[bareKey] = idx + 1
			}
			return list[idx], true
		}
		return realKV{}, false
	}

	editedLines := strings.Split(edited, "\n")
	res := make([]string, 0, len(editedLines))
	for i := 0; i < len(editedLines); i++ {
		line := editedLines[i]
		if !strings.Contains(line, "<redacted:") {
			res = append(res, line)
			continue
		}
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "#") {
			if eq := strings.IndexByte(line, '='); eq > 0 && strings.HasPrefix(strings.TrimSpace(line[eq+1:]), "<redacted:") {
				prefix := strings.TrimSpace(line[:eq])
				bareKey := strings.TrimSpace(strings.TrimPrefix(prefix, "export "))
				if kv, ok := lookupKV(prefix, bareKey); ok {
					res = append(res, line[:eq+1]+kv.rawValue)
					// Skip adjacent placeholder continuation lines emitted for this multi-line entry.
					for skipped := 0; skipped < kv.contLines && i+1 < len(editedLines); skipped++ {
						if strings.TrimSpace(editedLines[i+1]) != "<redacted:secret>" {
							break
						}
						i++
					}
					continue
				}
			}
		}
		if trimmed == "<redacted:secret>" {
			if u, ok := unparsedByIdx[i]; ok && !u.used {
				u.used = true
				res = append(res, u.line)
				continue
			}
			restored := false
			for _, u := range unparsed {
				if !u.used {
					u.used = true
					res = append(res, u.line)
					restored = true
					break
				}
			}
			if restored {
				continue
			}
		}
		res = append(res, line)
	}
	return strings.Join(res, "\n")
}
