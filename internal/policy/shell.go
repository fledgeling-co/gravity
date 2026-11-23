package policy

import (
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// cmdAnalysis is the result of parsing a shell command for the classifiers.
type cmdAnalysis struct {
	parseOK bool       // the command parsed as shell
	simple  bool       // a single simple command: no chaining, pipe, redirect, subshell, background or substitution
	argvs   [][]string // argv of every CallExpr whose words are all literal
}

// analyze parses a command string into its simple commands and reports whether
// the whole thing is one simple command. Anything it cannot resolve — an
// expansion, a substitution, a parse error — lowers `simple`, so callers fail
// closed. This replaces regex/prefix matching, which has shell-differential
// bypasses (newline chaining, `rm --recursive`, `VAR=x cmd`, extra spaces).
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
		case *syntax.BinaryCmd: // && || | |&
			a.simple = false
		case *syntax.Subshell, *syntax.Block, *syntax.IfClause, *syntax.ForClause,
			*syntax.WhileClause, *syntax.CaseClause, *syntax.FuncDecl:
			a.simple = false
		case *syntax.CmdSubst, *syntax.ProcSubst, *syntax.ArithmExp:
			a.simple = false
		case *syntax.CallExpr:
			if len(node.Assigns) > 0 && len(node.Args) > 0 {
				// `VAR=x cmd` runs cmd with an env assignment — not a plain command
				a.simple = false
			}
			argv, ok := argvLiteral(node.Args)
			if !ok {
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

// argvLiteral converts words to literal argv, reporting false if any word has a
// non-literal part (an expansion or substitution).
func argvLiteral(words []*syntax.Word) ([]string, bool) {
	var argv []string
	allLit := true
	for _, w := range words {
		s, lit := wordLit(w)
		if !lit {
			allLit = false
			continue
		}
		argv = append(argv, s)
	}
	return argv, allLit
}

func wordLit(w *syntax.Word) (string, bool) {
	var b strings.Builder
	for _, p := range w.Parts {
		switch part := p.(type) {
		case *syntax.Lit:
			b.WriteString(part.Value)
		case *syntax.SglQuoted:
			b.WriteString(part.Value)
		case *syntax.DblQuoted:
			for _, dp := range part.Parts {
				lit, ok := dp.(*syntax.Lit)
				if !ok {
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

// stripEnvAndPath normalises an argv for rule matching: it reduces argv[0] to its
// basename (so /usr/bin/git matches a `git` prefix) and drops a leading `sudo`,
// `env`, `nice` or `command` wrapper so a wrapper cannot hide the real command.
func stripEnvAndPath(argv []string) []string {
	out := append([]string{}, argv...)
	for len(out) > 1 {
		head := basename(out[0])
		if head == "sudo" || head == "env" || head == "nice" || head == "command" || head == "nohup" || head == "setsid" || head == "time" {
			out = out[1:]
			continue
		}
		break
	}
	if len(out) > 0 {
		out[0] = basename(out[0])
	}
	return out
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
