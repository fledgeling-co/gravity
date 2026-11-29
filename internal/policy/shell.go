package policy

import (
	"strconv"
	"strings"
	"unicode/utf8"

	"mvdan.cc/sh/v3/syntax"
)

// cmdAnalysis is the result of parsing a shell command for the classifiers.
type cmdAnalysis struct {
	parseOK bool       // the command parsed as shell
	simple  bool       // a single simple command: no chaining, pipe, redirect, subshell, background or substitution
	argvs   [][]string // leading-literal argv of every CallExpr (argv[0] is always literal)
}

// analyze parses a command string into its simple commands. It replaces
// regex/prefix matching, which has shell-differential bypasses. Anything it
// cannot fully resolve lowers `simple`, so callers fail closed; a word whose
// command name (argv[0]) is not a plain literal is dropped entirely so a shifted
// argv can never produce a misleading match.
func analyze(command string) cmdAnalysis {
	f, err := syntax.NewParser().Parse(strings.NewReader(command), "")
	if err != nil || f == nil {
		return cmdAnalysis{parseOK: false}
	}
	a := cmdAnalysis{parseOK: true, simple: len(f.Stmts) == 1}
	syntax.Walk(f, func(n syntax.Node) bool {
		switch node := n.(type) {
		case *syntax.Stmt:
			if node.Background || node.Negated || len(node.Redirs) > 0 {
				a.simple = false
			}
		case *syntax.BinaryCmd:
			a.simple = false
		case *syntax.Subshell, *syntax.Block, *syntax.IfClause, *syntax.ForClause,
			*syntax.WhileClause, *syntax.CaseClause, *syntax.FuncDecl:
			a.simple = false
		case *syntax.CmdSubst, *syntax.ProcSubst, *syntax.ArithmExp:
			a.simple = false
		case *syntax.CallExpr:
			if len(node.Assigns) > 0 && len(node.Args) > 0 {
				a.simple = false // `VAR=x cmd` is not a plain command
			}
			argv, full := leadingArgv(node.Args)
			if !full {
				a.simple = false
			}
			if len(argv) > 0 {
				a.argvs = append(a.argvs, argv)
			}
		}
		return true
	})
	return a
}

// leadingArgv returns the leading run of fully-literal words and whether every
// word was literal. It stops at the first non-literal word, so a command whose
// name is a variable or substitution yields an empty argv (dropped by analyze).
func leadingArgv(words []*syntax.Word) (argv []string, full bool) {
	full = true
	for _, w := range words {
		s, lit := wordLit(w)
		if !lit {
			full = false
			break
		}
		argv = append(argv, s)
	}
	return argv, full
}

// wordLit returns a word's decoded literal value, properly unescaping POSIX
// unquoted/double-quoted backslashes and decoding ANSI-C $'...' escapes, or
// ("", false) if the word contains any non-literal expansion or malformed escape.
func wordLit(w *syntax.Word) (string, bool) {
	if w == nil {
		return "", false
	}
	var b strings.Builder
	for _, p := range w.Parts {
		switch part := p.(type) {
		case *syntax.Lit:
			s, ok := unescapeUnquotedLit(part.Value)
			if !ok {
				return "", false
			}
			b.WriteString(s)
		case *syntax.SglQuoted:
			if !part.Dollar {
				b.WriteString(part.Value)
				continue
			}
			s, ok := decodeAnsiC(part.Value)
			if !ok {
				return "", false
			}
			b.WriteString(s)
		case *syntax.DblQuoted:
			for _, dp := range part.Parts {
				lit, ok := dp.(*syntax.Lit)
				if !ok {
					return "", false
				}
				s, ok := unescapeDoubleQuotedLit(lit.Value)
				if !ok {
					return "", false
				}
				b.WriteString(s)
			}
		default:
			return "", false
		}
	}
	return b.String(), true
}

// unescapeUnquotedLit unescapes POSIX/bash backslashes in an unquoted Lit
// (`r\m` -> `rm`, `--rec\ursive` -> `--recursive`, `\<nl>` -> “).
func unescapeUnquotedLit(s string) (string, bool) {
	if !strings.ContainsRune(s, '\\') {
		return s, true
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' {
			b.WriteByte(s[i])
			continue
		}
		if i+1 >= len(s) {
			return "", false
		}
		i++
		if s[i] == '\n' {
			continue // line continuation
		}
		b.WriteByte(s[i])
	}
	return b.String(), true
}

// unescapeDoubleQuotedLit unescapes POSIX/bash backslashes inside `"..."`:
// only $, `, ", \, and <newline> are special; any other `\X` stays literal.
func unescapeDoubleQuotedLit(s string) (string, bool) {
	if !strings.ContainsRune(s, '\\') {
		return s, true
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' {
			b.WriteByte(s[i])
			continue
		}
		if i+1 >= len(s) {
			return "", false
		}
		next := s[i+1]
		switch next {
		case '\n':
			i++ // line continuation
		case '$', '`', '"', '\\':
			b.WriteByte(next)
			i++
		default:
			b.WriteByte('\\')
		}
	}
	return b.String(), true
}

// decodeAnsiC decodes bash/zsh/POSIX-2024 ANSI-C $'...' escapes (e.g. $'r\x6d'
// -> "rm", $'\162\155' -> "rm", $'p\u0075sh' -> "push"). Malformed or
// unrecognized escape sequences fail closed and return ("", false).
func decodeAnsiC(s string) (string, bool) {
	if !strings.ContainsRune(s, '\\') {
		return s, true
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' {
			b.WriteByte(s[i])
			continue
		}
		if i+1 >= len(s) {
			return "", false
		}
		i++
		switch s[i] {
		case 'a':
			b.WriteByte('\a')
		case 'b':
			b.WriteByte('\b')
		case 'e', 'E':
			b.WriteByte(0x1b)
		case 'f':
			b.WriteByte('\f')
		case 'n':
			b.WriteByte('\n')
		case 'r':
			b.WriteByte('\r')
		case 't':
			b.WriteByte('\t')
		case 'v':
			b.WriteByte('\v')
		case '\\', '\'', '"', '?':
			b.WriteByte(s[i])
		case 'x':
			start := i + 1
			end := start
			for end < len(s) && end-start < 2 && isHexDigit(s[end]) {
				end++
			}
			if end == start {
				return "", false
			}
			v, err := strconv.ParseUint(s[start:end], 16, 8)
			if err != nil {
				return "", false
			}
			b.WriteByte(byte(v))
			i = end - 1
		case 'u', 'U':
			maxDigits := 4
			if s[i] == 'U' {
				maxDigits = 8
			}
			start := i + 1
			end := start
			for end < len(s) && end-start < maxDigits && isHexDigit(s[end]) {
				end++
			}
			if end == start {
				return "", false
			}
			v, err := strconv.ParseUint(s[start:end], 16, 32)
			if err != nil || !utf8.ValidRune(rune(v)) {
				return "", false
			}
			b.WriteRune(rune(v))
			i = end - 1
		case '0', '1', '2', '3', '4', '5', '6', '7':
			start := i
			end := start + 1
			for end < len(s) && end-start < 3 && s[end] >= '0' && s[end] <= '7' {
				end++
			}
			v, err := strconv.ParseUint(s[start:end], 8, 16)
			if err != nil {
				return "", false
			}
			b.WriteByte(byte(v & 0xff))
			i = end - 1
		case 'c':
			if i+1 >= len(s) {
				return "", false
			}
			i++
			b.WriteByte(s[i] & 0x1f)
		default:
			return "", false
		}
	}
	return b.String(), true
}

func isHexDigit(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}

// leadingWrappers are commands that run another command given in their arguments.
var leadingWrappers = map[string]bool{
	"sudo": true, "env": true, "nice": true, "command": true, "nohup": true,
	"setsid": true, "time": true, "timeout": true, "stdbuf": true, "watch": true,
	"xargs": true, "ionice": true, "chrt": true,
	"builtin": true, "exec": true, "doas": true, "runuser": true,
}

func basename(s string) string {
	if i := strings.LastIndexByte(s, '/'); i >= 0 {
		return s[i+1:]
	}
	return s
}

// prefixTokens tokenizes a Rule.CommandPrefix into argv prefix tokens using
// shell-quote-aware parsing when prefix is a plain command (so a quoted rule
// like `bash -c 'echo hi'` matches AST-parsed argv `["bash", "-c", "echo hi"]`),
// returning nil for empty or whitespace-only prefixes.
func prefixTokens(prefix string) []string {
	trimmed := strings.TrimSpace(prefix)
	if trimmed == "" {
		return nil
	}
	f, err := syntax.NewParser().Parse(strings.NewReader(trimmed), "")
	if err == nil && f != nil && len(f.Stmts) == 1 && len(f.Stmts[0].Redirs) == 0 {
		if call, ok := f.Stmts[0].Cmd.(*syntax.CallExpr); ok && len(call.Assigns) == 0 {
			if toks, full := leadingArgv(call.Args); full && len(toks) > 0 {
				return toks
			}
		}
	}
	return strings.Fields(trimmed)
}

// matchTokens reports whether argv begins with the given non-empty prefix tokens.
func matchTokens(argv, prefix []string) bool {
	if len(prefix) == 0 || len(prefix) > len(argv) {
		return false
	}
	for i, p := range prefix {
		if argv[i] != p {
			return false
		}
	}
	return true
}
