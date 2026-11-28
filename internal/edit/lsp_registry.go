package edit

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/fledgeling-co/gravity/internal/errs"
)

// Multi-language LSP auto-detection & user override registry (EDIT-11).
//
// Detection performs PATH lookup only (`exec.LookPath`) and NEVER spawns any
// language server process, preserving PERF-1..3 (1 OS process at idle). User
// overrides come strictly from trusted user configuration — never from
// checked-out repository files (PRD §4.3).

// LSPCandidate is one binary + argv pair that implements a language stack's LSP.
type LSPCandidate struct {
	Binary string
	Args   []string
}

// LSPLanguageSpec describes one built-in language stack supported by EDIT-11.
type LSPLanguageSpec struct {
	Name       string
	LanguageID string
	Extensions []string
	Candidates []LSPCandidate
}

// CustomLSPServer is a user-configured override for one language stack or set
// of file extensions. Setting Disabled=true disables auto-detection for that
// language/extensions.
type CustomLSPServer struct {
	Language   string   `json:"language,omitempty"`
	Extensions []string `json:"extensions,omitempty"`
	Command    string   `json:"command,omitempty"`
	Args       []string `json:"args,omitempty"`
	LanguageID string   `json:"language_id,omitempty"`
	Disabled   bool     `json:"disabled,omitempty"`
}

// DefaultLSPSpecs returns the built-in multi-language LSP catalogue (EDIT-11)
// in deterministic order. Within each stack, the first candidate found on PATH
// wins (e.g. basedpyright-langserver is preferred over pyright-langserver).
func DefaultLSPSpecs() []LSPLanguageSpec {
	return []LSPLanguageSpec{
		{
			Name:       "go",
			LanguageID: "go",
			Extensions: []string{".go"},
			Candidates: []LSPCandidate{
				{Binary: "gopls"},
			},
		},
		{
			Name:       "typescript",
			LanguageID: "typescript",
			Extensions: []string{".ts", ".tsx", ".mts", ".cts", ".js", ".jsx", ".mjs", ".cjs"},
			Candidates: []LSPCandidate{
				{Binary: "typescript-language-server", Args: []string{"--stdio"}},
			},
		},
		{
			Name:       "python",
			LanguageID: "python",
			Extensions: []string{".py", ".pyi"},
			Candidates: []LSPCandidate{
				{Binary: "basedpyright-langserver", Args: []string{"--stdio"}},
				{Binary: "pyright-langserver", Args: []string{"--stdio"}},
			},
		},
		{
			Name:       "rust",
			LanguageID: "rust",
			Extensions: []string{".rs"},
			Candidates: []LSPCandidate{
				{Binary: "rust-analyzer"},
			},
		},
		{
			Name:       "cpp",
			LanguageID: "cpp",
			Extensions: []string{".c", ".h", ".cc", ".cpp", ".cxx", ".hh", ".hpp", ".hxx"},
			Candidates: []LSPCandidate{
				{Binary: "clangd"},
			},
		},
		{
			Name:       "zig",
			LanguageID: "zig",
			Extensions: []string{".zig", ".zon"},
			Candidates: []LSPCandidate{
				{Binary: "zls"},
			},
		},
		{
			Name:       "java",
			LanguageID: "java",
			Extensions: []string{".java"},
			Candidates: []LSPCandidate{
				{Binary: "jdtls"},
			},
		},
	}
}

// DetectLSPServers scans PATH for installed language servers across all
// built-in stacks without spawning any subprocess (EDIT-11, PERF-3).
func DetectLSPServers() []LSPServer {
	return DetectLSPServersWithLookup(exec.LookPath)
}

// DetectLSPServersWithLookup is DetectLSPServers with an injectable binary
// lookup function for deterministic testing.
func DetectLSPServersWithLookup(lookPath func(string) (string, error)) []LSPServer {
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	specs := DefaultLSPSpecs()
	var out []LSPServer
	for _, spec := range specs {
		for _, cand := range spec.Candidates {
			p, err := lookPath(cand.Binary)
			if err != nil || strings.TrimSpace(p) == "" {
				continue
			}
			out = append(out, LSPServer{
				Langs:      append([]string(nil), spec.Extensions...),
				Command:    p,
				Args:       append([]string(nil), cand.Args...),
				LanguageID: spec.LanguageID,
			})
			break
		}
	}
	return out
}

// MergeCustomLSPServers merges user-configured LSP server overrides onto
// auto-detected servers (EDIT-11). Overrides matching a detected server's
// language or overlapping extensions replace (or disable) the detected entry;
// new languages are appended. lookPath is optional and used to resolve bare
// command names on PATH.
func MergeCustomLSPServers(detected []LSPServer, custom []CustomLSPServer, lookPath func(string) (string, error)) ([]LSPServer, error) {
	out := make([]LSPServer, len(detected))
	for i, s := range detected {
		out[i] = cloneLSPServer(s)
	}
	if len(custom) == 0 {
		return out, nil
	}

	specByName := map[string]LSPLanguageSpec{}
	for _, sp := range DefaultLSPSpecs() {
		specByName[strings.ToLower(sp.Name)] = sp
		specByName[strings.ToLower(sp.LanguageID)] = sp
	}
	// Common aliases for built-in stacks.
	specByName["ts"] = specByName["typescript"]
	specByName["js"] = specByName["typescript"]
	specByName["javascript"] = specByName["typescript"]
	specByName["py"] = specByName["python"]
	specByName["rs"] = specByName["rust"]
	specByName["c"] = specByName["cpp"]
	specByName["c++"] = specByName["cpp"]

	for _, c := range custom {
		langKey := strings.ToLower(strings.TrimSpace(c.Language))
		spec, hasSpec := specByName[langKey]

		exts, err := normalizeExtensions(c.Extensions)
		if err != nil {
			return nil, err
		}
		if len(exts) == 0 && hasSpec {
			exts = append([]string(nil), spec.Extensions...)
		}
		langID := strings.TrimSpace(c.LanguageID)
		if langID == "" && hasSpec {
			langID = spec.LanguageID
		}
		if langID == "" {
			langID = langKey
		}

		if c.Disabled {
			if len(exts) == 0 && langID == "" {
				return nil, errs.New(errs.ReasonInvalidConfigValue,
					"disabled custom LSP server must specify language or extensions", nil)
			}
			out = removeMatchingLSPServers(out, langID, exts)
			continue
		}

		cmd := strings.TrimSpace(c.Command)
		if cmd == "" {
			return nil, errs.New(errs.ReasonInvalidConfigValue,
				fmt.Sprintf("custom LSP server for %q requires a command", firstNonEmpty(c.Language, langID)),
				map[string]string{"language": firstNonEmpty(c.Language, langID)})
		}
		if strings.ContainsAny(cmd, "\r\n\x00") {
			return nil, errs.New(errs.ReasonInvalidConfigValue,
				"custom LSP server command contains unsupported control characters", nil)
		}
		for _, a := range c.Args {
			if strings.ContainsAny(a, "\r\n\x00") {
				return nil, errs.New(errs.ReasonInvalidConfigValue,
					"custom LSP server argument contains unsupported control characters", nil)
			}
		}
		if len(exts) == 0 {
			return nil, errs.New(errs.ReasonInvalidConfigValue,
				fmt.Sprintf("custom LSP server for unknown language %q must specify extensions", firstNonEmpty(c.Language, cmd)),
				map[string]string{"language": c.Language})
		}
		if lookPath != nil && !filepath.IsAbs(cmd) && !strings.ContainsRune(cmd, filepath.Separator) {
			if resolved, lerr := lookPath(cmd); lerr == nil && resolved != "" {
				cmd = resolved
			}
		}

		srv := LSPServer{
			Langs:      exts,
			Command:    cmd,
			Args:       append([]string(nil), c.Args...),
			LanguageID: langID,
		}
		out = removeMatchingLSPServers(out, langID, exts)
		out = append(out, srv)
	}
	return out, nil
}

// LoadUserLSPConfig reads optional user-only LSP overrides from path (e.g.
// `$XDG_CONFIG_HOME/gravity/lsp.json`). A missing file returns (nil, nil).
// Accepts either `{"servers": {"python": {"command": "...", "args": [...]}}}`
// or `{"servers": [{"language": "python", ...}]}`.
func LoadUserLSPConfig(path string) ([]CustomLSPServer, error) {
	if strings.TrimSpace(path) == "" {
		return nil, nil
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var root struct {
		Servers json.RawMessage `json:"servers"`
	}
	if err := json.Unmarshal(data, &root); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	raw := strings.TrimSpace(string(root.Servers))
	if raw == "" || raw == "null" {
		return nil, nil
	}
	if strings.HasPrefix(raw, "[") {
		var list []CustomLSPServer
		if err := json.Unmarshal(root.Servers, &list); err != nil {
			return nil, fmt.Errorf("parse %s servers array: %w", path, err)
		}
		return list, nil
	}
	var byLang map[string]CustomLSPServer
	if err := json.Unmarshal(root.Servers, &byLang); err != nil {
		return nil, fmt.Errorf("parse %s servers map: %w", path, err)
	}
	keys := make([]string, 0, len(byLang))
	for k := range byLang {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]CustomLSPServer, 0, len(keys))
	for _, k := range keys {
		item := byLang[k]
		if item.Language == "" {
			item.Language = k
		}
		out = append(out, item)
	}
	return out, nil
}

// MatchLSPServer returns the first configured LSPServer serving filePath's
// extension, or (nil, false) if none matches.
func MatchLSPServer(servers []LSPServer, filePath string) (*LSPServer, bool) {
	ext := strings.ToLower(filepath.Ext(filePath))
	if ext == "" {
		return nil, false
	}
	for i := range servers {
		for _, lg := range servers[i].Langs {
			if strings.EqualFold(lg, ext) {
				cp := cloneLSPServer(servers[i])
				return &cp, true
			}
		}
	}
	return nil, false
}

// LanguageIDForFile returns the standard LSP languageId for filePath's
// extension, falling back to fallback when unrecognized.
func LanguageIDForFile(filePath, fallback string) string {
	switch strings.ToLower(filepath.Ext(filePath)) {
	case ".go":
		return "go"
	case ".ts", ".mts", ".cts":
		return "typescript"
	case ".tsx":
		return "typescriptreact"
	case ".js", ".mjs", ".cjs":
		return "javascript"
	case ".jsx":
		return "javascriptreact"
	case ".py", ".pyi":
		return "python"
	case ".rs":
		return "rust"
	case ".c", ".h":
		return "c"
	case ".cc", ".cpp", ".cxx", ".hh", ".hpp", ".hxx":
		return "cpp"
	case ".zig", ".zon":
		return "zig"
	case ".java":
		return "java"
	default:
		return fallback
	}
}

func cloneLSPServer(s LSPServer) LSPServer {
	cp := s
	if len(s.Langs) > 0 {
		cp.Langs = append([]string(nil), s.Langs...)
	}
	if len(s.Args) > 0 {
		cp.Args = append([]string(nil), s.Args...)
	}
	return cp
}

func normalizeExtensions(exts []string) ([]string, error) {
	if len(exts) == 0 {
		return nil, nil
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(exts))
	for _, e := range exts {
		e = strings.ToLower(strings.TrimSpace(e))
		if e == "" {
			continue
		}
		if !strings.HasPrefix(e, ".") {
			e = "." + e
		}
		if strings.ContainsAny(e, " \t\r\n/\\\x00") || len(e) < 2 {
			return nil, errs.New(errs.ReasonInvalidConfigValue,
				fmt.Sprintf("invalid file extension %q in custom LSP server", e), nil)
		}
		if !seen[e] {
			seen[e] = true
			out = append(out, e)
		}
	}
	return out, nil
}

func removeMatchingLSPServers(servers []LSPServer, langID string, exts []string) []LSPServer {
	extSet := make(map[string]bool, len(exts))
	for _, e := range exts {
		extSet[strings.ToLower(e)] = true
	}
	out := make([]LSPServer, 0, len(servers))
	for _, s := range servers {
		if langID != "" && strings.EqualFold(s.LanguageID, langID) {
			continue
		}
		// Keep any extensions on s that aren't claimed by the override.
		if len(extSet) > 0 {
			var remaining []string
			for _, lg := range s.Langs {
				if !extSet[strings.ToLower(lg)] {
					remaining = append(remaining, lg)
				}
			}
			if len(remaining) == 0 {
				continue
			}
			s.Langs = remaining
		}
		out = append(out, s)
	}
	return out
}

func firstNonEmpty(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}
