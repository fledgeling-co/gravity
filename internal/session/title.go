package session

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unicode"
	"unicode/utf8"
)

// Terminal window title sanitization, formatting, auto-title generation, and
// zero-subprocess git branch detection (SESS-8, SEC-3, PERF-1..3).

const (
	maxWindowTitleRunes = 120
	maxAutoTitleRunes   = 60
)

// SanitizeWindowTitle removes all 7-bit and 8-bit (raw or UTF-8) ANSI/CSI/OSC/
// DCS/SOS/PM/APC escape sequences, BEL, C0/C1 control characters, DEL, and
// bidi/invisible format runes from s, collapses whitespace to single spaces,
// and caps length so hostile session titles or repo names can never inject
// terminal escape sequences (SESS-8, SEC-3).
func SanitizeWindowTitle(s string) string {
	if s == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(s))
	lastSpace := true
	runeCount := 0

	for i := 0; i < len(s) && runeCount < maxWindowTitleRunes; {
		if s[i] == 0x1b {
			i = skip7BitEscape(s, i)
			continue
		}
		if c1, w, ok := peekC1Control(s, i); ok {
			i = skip8BitEscape(s, i, c1, w)
			continue
		}
		r, sz := utf8.DecodeRuneInString(s[i:])
		i += sz
		if r == utf8.RuneError && sz == 1 {
			continue
		}
		switch {
		case r == '\r' || r == '\n' || r == '\t' || unicode.IsSpace(r):
			if !lastSpace {
				b.WriteByte(' ')
				lastSpace = true
				runeCount++
			}
		case r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f):
			continue
		case isBidiOrFormatControl(r):
			continue
		default:
			b.WriteRune(r)
			lastSpace = false
			runeCount++
		}
	}
	return strings.TrimSpace(b.String())
}

// SanitizePath removes all 7-bit and 8-bit (raw or UTF-8) ANSI/CSI/OSC/DCS/
// SOS/PM/APC escape sequences, C0/C1 control characters (including BEL, CR, LF,
// TAB, and NUL), DEL, Unicode line/paragraph separators, and bidi/invisible
// format runes from a filesystem path without truncating length or collapsing
// legitimate spaces (SEC-3).
func SanitizePath(s string) string {
	if s == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(s))

	for i := 0; i < len(s); {
		if s[i] == 0x1b {
			i = skip7BitEscape(s, i)
			continue
		}
		if c1, w, ok := peekC1Control(s, i); ok {
			i = skip8BitEscape(s, i, c1, w)
			continue
		}
		r, sz := utf8.DecodeRuneInString(s[i:])
		i += sz
		if r == utf8.RuneError && sz == 1 {
			continue
		}
		switch {
		case r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f):
			continue
		case r == 0x2028 || r == 0x2029: // Unicode line / paragraph separators
			continue
		case isBidiOrFormatControl(r):
			continue
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// peekC1Control detects either a raw 8-bit C1 byte (0x80..0x9f, which is never
// a valid UTF-8 leading byte) or a UTF-8 encoded C1 rune (U+0080..U+009F = 0xc2 0x80..0x9f).
func peekC1Control(s string, i int) (code byte, width int, ok bool) {
	b := s[i]
	if b >= 0x80 && b <= 0x9f {
		return b, 1, true
	}
	if b == 0xc2 && i+1 < len(s) && s[i+1] >= 0x80 && s[i+1] <= 0x9f {
		return s[i+1], 2, true
	}
	return 0, 0, false
}

func skip7BitEscape(s string, i int) int {
	i++ // consume ESC
	if i >= len(s) {
		return i
	}
	switch s[i] {
	case '[': // CSI
		return skipCSIBody(s, i+1)
	case ']': // OSC
		return skipStringTerminated(s, i+1, true)
	case 'P', 'X', '^', '_': // DCS, SOS, PM, APC
		return skipStringTerminated(s, i+1, false)
	default:
		if s[i] >= 0x20 && s[i] <= 0x2f {
			for i < len(s) && s[i] >= 0x20 && s[i] <= 0x2f {
				i++
			}
			if i < len(s) && s[i] >= 0x30 && s[i] <= 0x7e {
				i++
			}
			return i
		}
		if s[i] >= 0x30 && s[i] <= 0x7e {
			return i + 1
		}
		return i
	}
}

func skip8BitEscape(s string, i int, c1 byte, width int) int {
	i += width
	switch c1 {
	case 0x9b: // CSI
		return skipCSIBody(s, i)
	case 0x9d: // OSC
		return skipStringTerminated(s, i, true)
	case 0x90, 0x98, 0x9e, 0x9f: // DCS, SOS, PM, APC
		return skipStringTerminated(s, i, false)
	default:
		return i
	}
}

func skipCSIBody(s string, i int) int {
	for i < len(s) && s[i] >= 0x30 && s[i] <= 0x3f {
		i++
	}
	for i < len(s) && s[i] >= 0x20 && s[i] <= 0x2f {
		i++
	}
	if i < len(s) && s[i] >= 0x40 && s[i] <= 0x7e {
		i++
	}
	return i
}

func skipStringTerminated(s string, i int, allowBEL bool) int {
	for i < len(s) {
		if allowBEL && s[i] == 0x07 {
			return i + 1
		}
		if s[i] == 0x1b && i+1 < len(s) && s[i+1] == '\\' {
			return i + 2
		}
		if c1, w, ok := peekC1Control(s, i); ok && c1 == 0x9c {
			return i + w
		}
		i++
	}
	return i
}

func isBidiOrFormatControl(r rune) bool {
	return (r >= 0x202a && r <= 0x202e) || // LRE, RLE, PDF, LRO, RLO
		(r >= 0x2066 && r <= 0x2069) || // LRI, RLI, FSI, PDI
		r == 0x200e || r == 0x200f || // LRM, RLM
		r == 0xfeff // BOM
}

// FormatWindowTitle formats the terminal window title for OSC 0/2 (SESS-8):
//   - title and repo -> "gty — <title> · <repo>" (unless equal)
//   - title only     -> "gty — <title>"
//   - repo only      -> "gty — <repo>"
//   - neither        -> "gty"
//
// Both inputs are sanitized against escape sequences and control characters.
func FormatWindowTitle(title, repo string) string {
	t := SanitizeWindowTitle(title)
	r := SanitizeWindowTitle(repo)
	var out string
	switch {
	case t != "" && r != "" && t != r:
		out = "gty — " + t + " · " + r
	case t != "":
		out = "gty — " + t
	case r != "":
		out = "gty — " + r
	default:
		return "gty"
	}
	runes := []rune(out)
	if len(runes) > maxWindowTitleRunes {
		return strings.TrimSpace(string(runes[:maxWindowTitleRunes-1])) + "…"
	}
	return out
}

// AutoTitle derives a concise single-line title from the first user prompt.
func AutoTitle(prompt string) string {
	clean := SanitizeWindowTitle(prompt)
	if clean == "" {
		return ""
	}
	runes := []rune(clean)
	if len(runes) <= maxAutoTitleRunes {
		return clean
	}
	// Prefer breaking on a word boundary within the second half of the budget.
	cut := maxAutoTitleRunes - 1
	for i := cut; i >= maxAutoTitleRunes/2; i-- {
		if runes[i] == ' ' {
			cut = i
			break
		}
	}
	return strings.TrimSpace(string(runes[:cut])) + "…"
}

const maxGitHeadBytes = 4096

func readSmallRegularFile(path string, maxBytes int64) ([]byte, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, os.ErrInvalid
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fstat, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fstat.Mode().IsRegular() {
		return nil, os.ErrInvalid
	}
	return io.ReadAll(io.LimitReader(f, maxBytes))
}

// DetectGitBranch reads the active git branch for dir by walking up to `.git/HEAD`
// without spawning a git subprocess (preserving PERF-1..3). Returns "" when dir
// is not inside a git repository.
func DetectGitBranch(dir string) string {
	if dir == "" {
		return ""
	}
	cur, err := filepath.Abs(dir)
	if err != nil {
		return ""
	}
	for {
		dotGit := filepath.Join(cur, ".git")
		fi, err := os.Lstat(dotGit)
		if err == nil {
			headPath := ""
			if fi.IsDir() {
				headPath = filepath.Join(dotGit, "HEAD")
			} else if fi.Mode().IsRegular() {
				// Git worktree or submodule: `.git` is a file containing `gitdir: <path>`.
				if raw, rerr := readSmallRegularFile(dotGit, maxGitHeadBytes); rerr == nil {
					line := strings.TrimSpace(string(raw))
					if gd, ok := strings.CutPrefix(line, "gitdir:"); ok {
						gd = strings.TrimSpace(gd)
						if !filepath.IsAbs(gd) {
							gd = filepath.Join(cur, gd)
						}
						headPath = filepath.Join(gd, "HEAD")
					}
				}
			}
			if headPath != "" {
				if headBytes, herr := readSmallRegularFile(headPath, maxGitHeadBytes); herr == nil {
					return parseGitHead(string(headBytes))
				}
			}
			return ""
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return ""
		}
		cur = parent
	}
}

func parseGitHead(content string) string {
	line := strings.TrimSpace(content)
	if ref, ok := strings.CutPrefix(line, "ref:"); ok {
		ref = strings.TrimSpace(ref)
		ref = strings.TrimPrefix(ref, "refs/heads/")
		return SanitizeWindowTitle(ref)
	}
	if len(line) >= 7 {
		return SanitizeWindowTitle(line[:7])
	}
	return SanitizeWindowTitle(line)
}
