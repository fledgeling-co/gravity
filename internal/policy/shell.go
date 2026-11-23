package policy

import (
	"strings"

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

// wordLit returns a word's literal value, or false if it has any non-literal
// part or contains a backslash (whose shell unescaping we do not replicate —
// failing closed is safer than guessing).
func wordLit(w *syntax.Word) (string, bool) {
	var b strings.Builder
	for _, p := range w.Parts {
		switch part := p.(type) {
		case *syntax.Lit:
			if strings.ContainsRune(part.Value, '\\') {
				return "", false
			}
			b.WriteString(part.Value)
		case *syntax.SglQuoted:
			b.WriteString(part.Value)
		case *syntax.DblQuoted:
			for _, dp := range part.Parts {
				lit, ok := dp.(*syntax.Lit)
				if !ok || strings.ContainsRune(lit.Value, '\\') {
					return "", false
				}
				b.WriteString(lit.Value)
			}
		default:
			return "", false
		}
	}
	return b.String(), true
}

// leadingWrappers are commands that run another command given in their arguments.
var leadingWrappers = map[string]bool{
	"sudo": true, "env": true, "nice": true, "command": true, "nohup": true,
	"setsid": true, "time": true, "timeout": true, "stdbuf": true, "watch": true,
	"xargs": true, "ionice": true, "chrt": true,
}

// stripEnvAndPath normalises an argv for rule matching: it reduces argv[0] to its
// basename and drops a leading wrapper and that wrapper's option flags and their
// values, so a wrapper cannot hide the real command.
func stripEnvAndPath(argv []string) []string {
	out := append([]string{}, argv...)
	for len(out) > 1 {
		head := basename(out[0])
		if !leadingWrappers[head] {
			break
		}
		// drop the wrapper, then its leading option flags (and a value token when
		// the flag is given separately, e.g. `nice -n 10`)
		out = out[1:]
		for len(out) > 1 && strings.HasPrefix(out[0], "-") {
			takesValue := !strings.Contains(out[0], "=")
			out = out[1:]
			if takesValue && len(out) > 1 && !strings.HasPrefix(out[0], "-") {
				// heuristic: a short option like -n consumes the next token
				if len(out) > 0 {
					out = out[1:]
				}
			}
		}
	}
	if len(out) > 0 {
		out[0] = basename(out[0])
	}
	return out
}

// wrapperInner returns the inner command string a wrapper carries, for recursive
// classification: `sh -c "<cmd>"`, `bash -lc "<cmd>"`, `eval <cmd>`.
func wrapperInner(argv []string) string {
	if len(argv) < 2 {
		return ""
	}
	switch basename(argv[0]) {
	case "sh", "bash", "zsh", "dash", "ksh":
		for i := 1; i < len(argv); i++ {
			if strings.HasPrefix(argv[i], "-") && strings.Contains(argv[i], "c") && i+1 < len(argv) {
				return argv[i+1]
			}
		}
	case "eval":
		return strings.Join(argv[1:], " ")
	}
	return ""
}

func basename(s string) string {
	if i := strings.LastIndexByte(s, '/'); i >= 0 {
		return s[i+1:]
	}
	return s
}

// matchTokens reports whether argv begins with the given prefix tokens.
func matchTokens(argv, prefix []string) bool {
	if len(prefix) > len(argv) {
		return false
	}
	for i, p := range prefix {
		if argv[i] != p {
			return false
		}
	}
	return true
}
