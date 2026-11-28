package policy

import (
	"path/filepath"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// Compound shell statement AST precision (POL-7).
//
// Walks shell ASTs produced by mvdan.cc/sh/v3/syntax across &&, ||, ;, |,
// subshells (...), brace groups {...}, command substitutions $(...) and
// backticks, process substitutions, control-flow clauses, and recursive
// wrappers (`sh -c`, `bash -lc`, `eval`).
//
// Benign relative `cd <subdir>` prefixes that stay inside the workspace update
// the effective working directory for subsequent commands in an `&&`/`;` chain
// so `cd subdir && git status` evaluates `git status` in `subdir` without
// falsely prompting on `cd` (claude-code#28240). Any escaping `cd` (`..`, `/`,
// `~`, `-`, `$VAR`, bare `cd`), destructive command, command substitution,
// pipe-to-shell, opaque wrapper, or unparseable syntax still fails closed.

const maxCompoundUnwrapDepth = 8

// SubCommand is one command node extracted from a compound shell AST together
// with the effective working directory in force when it executes.
type SubCommand struct {
	Argv     []string // wrapper/path-normalized argv (stripEnvAndPath)
	RawArgv  []string // leading literal argv before stripping wrappers/paths
	Dir      string   // effective dir relative to workspace root ("." or "a/b"); "" when uncertain/escaped
	DirSafe  bool     // true iff Dir is a statically verified path inside workspace root
	IsCD     bool     // true iff this command is a benign relative `cd` staying inside workspace
	Nested   bool     // true iff inside $(...), `...`, <(...), subshell, pipe, control flow, or sh -c/eval
	HasRedir bool     // true iff the enclosing statement has I/O redirections
}

// CompoundAnalysis is the structured AST analysis of a shell command string.
type CompoundAnalysis struct {
	ParseOK         bool
	SimpleOrCDChain bool         // single simple command or benign relative `cd` prefix chain with no pipes/redirs/subshells/substitutions
	HasDynamicCmd   bool         // any CallExpr had non-literal command/args
	HasRedirect     bool         // any statement had I/O redirections
	HasEscapeCD     bool         // any `cd` escaped workspace or used dynamic/unknown target
	HasOpaqueWrap   bool         // `sh -c`/`eval` with non-literal body or depth overflow
	HasPipeToShell  bool         // pipeline feeding into sh/bash/zsh/dash/ksh/eval
	HasGuardrailDir bool         // command or redirect targeting .git/hooks, .git/config, .gravity, or policy.json
	Commands        []SubCommand // every extracted command in execution order
	EffectiveDir    string       // final effective working dir ("." when at root, "" if unsafe/unknown)
}

type dirState struct {
	dir  string // cleaned relative path ("." for root, "a/b" for subdirs)
	safe bool
}

func initialDirState() dirState {
	return dirState{dir: ".", safe: true}
}

func (d dirState) clone() dirState {
	return dirState{dir: d.dir, safe: d.safe}
}

// AnalyzeCompound parses command with mvdan.cc/sh/v3/syntax and walks every
// compound construct, tracking effective working directory across benign `cd`
// prefixes while failing closed on unparseable or escaping constructs (POL-7).
func AnalyzeCompound(command string) CompoundAnalysis {
	an := CompoundAnalysis{
		ParseOK:         true,
		SimpleOrCDChain: true,
		EffectiveDir:    ".",
	}
	ds := initialDirState()
	an.walkScript(command, &ds, false, 0)
	if !an.ParseOK {
		an.SimpleOrCDChain = false
		an.EffectiveDir = ""
		return an
	}
	if ds.safe {
		an.EffectiveDir = ds.dir
	} else {
		an.EffectiveDir = ""
	}
	return an
}

func (an *CompoundAnalysis) walkScript(script string, ds *dirState, nested bool, depth int) {
	if depth > maxCompoundUnwrapDepth {
		an.HasOpaqueWrap = true
		an.SimpleOrCDChain = false
		return
	}
	f, err := syntax.NewParser().Parse(strings.NewReader(script), "")
	if err != nil || f == nil {
		an.ParseOK = false
		an.SimpleOrCDChain = false
		return
	}
	if len(f.Stmts) == 0 {
		an.SimpleOrCDChain = false
		return
	}
	if len(f.Stmts) > 1 {
		// Multiple top-level statements (newline or `;`) are compound; allow
		// SimpleOrCDChain only if every earlier statement is a benign `cd`.
		an.walkStmtList(f.Stmts, ds, nested, depth)
		return
	}
	an.walkStmt(f.Stmts[0], ds, nested, depth)
}

func (an *CompoundAnalysis) walkStmtList(stmts []*syntax.Stmt, ds *dirState, nested bool, depth int) {
	nonCDCount := 0
	for _, st := range stmts {
		before := len(an.Commands)
		an.walkStmt(st, ds, nested, depth)
		for _, c := range an.Commands[before:] {
			if !c.IsCD {
				nonCDCount++
			}
		}
	}
	if nonCDCount > 1 {
		an.SimpleOrCDChain = false
	}
}

func (an *CompoundAnalysis) walkStmt(st *syntax.Stmt, ds *dirState, nested bool, depth int) {
	if st == nil {
		return
	}
	hasRedir := len(st.Redirs) > 0
	if st.Background || st.Negated || hasRedir {
		an.SimpleOrCDChain = false
	}
	if hasRedir {
		an.HasRedirect = true
		for _, r := range st.Redirs {
			an.walkWordSubs(r.Word, ds.clone(), depth)
			an.walkWordSubs(r.Hdoc, ds.clone(), depth)
			if target, ok := wordLit(r.Word); ok && isGuardrailTarget(ds.dir, target) {
				an.HasGuardrailDir = true
			}
		}
	}
	an.walkCmd(st.Cmd, ds, nested || st.Background, hasRedir, depth)
}

func (an *CompoundAnalysis) walkCmd(cmd syntax.Command, ds *dirState, nested, hasRedir bool, depth int) {
	if cmd == nil {
		return
	}
	switch node := cmd.(type) {
	case *syntax.CallExpr:
		an.walkCallExpr(node, ds, nested, hasRedir, depth)

	case *syntax.BinaryCmd:
		switch node.Op {
		case syntax.AndStmt:
			// `X && Y`: Y runs only if X succeeds, so X's dirState carries into Y.
			before := len(an.Commands)
			an.walkStmt(node.X, ds, nested, depth)
			xNonCD := countNonCD(an.Commands[before:])
			beforeY := len(an.Commands)
			an.walkStmt(node.Y, ds, nested, depth)
			yNonCD := countNonCD(an.Commands[beforeY:])
			// Only keep SimpleOrCDChain when X is purely benign cd prefixes
			// (no other commands) and Y has at most one non-cd command.
			if xNonCD > 0 || yNonCD > 1 {
				an.SimpleOrCDChain = false
			}

		case syntax.OrStmt:
			// `X || Y`: Y runs only if X failed — dirState after X is uncertain
			// if X changed directories.
			an.SimpleOrCDChain = false
			pre := ds.clone()
			an.walkStmt(node.X, ds, true, depth)
			yDS := pre.clone()
			an.walkStmt(node.Y, &yDS, true, depth)
			if ds.dir != yDS.dir || ds.safe != yDS.safe {
				ds.safe = false
				ds.dir = ""
			}

		case syntax.Pipe, syntax.PipeAll:
			an.SimpleOrCDChain = false
			leftDS := ds.clone()
			rightDS := ds.clone()
			an.walkStmt(node.X, &leftDS, true, depth)
			beforeRight := len(an.Commands)
			an.walkStmt(node.Y, &rightDS, true, depth)
			// Detect destructive pipe-to-shell (e.g. `curl ... | sh`, `cat x | bash`).
			for _, c := range an.Commands[beforeRight:] {
				if len(c.Argv) > 0 && isShellInterpreter(c.Argv[0]) {
					an.HasPipeToShell = true
				}
			}

		default:
			an.SimpleOrCDChain = false
			an.walkStmt(node.X, ds, true, depth)
			an.walkStmt(node.Y, ds, true, depth)
		}

	case *syntax.Subshell:
		// `( ... )` runs in a child subshell; cd inside does not leak outside.
		an.SimpleOrCDChain = false
		subDS := ds.clone()
		for _, st := range node.Stmts {
			an.walkStmt(st, &subDS, true, depth)
		}

	case *syntax.Block:
		// `{ ...; }` runs in the current shell; cd inside affects ds.
		an.SimpleOrCDChain = false
		for _, st := range node.Stmts {
			an.walkStmt(st, ds, true, depth)
		}

	case *syntax.IfClause:
		an.SimpleOrCDChain = false
		for cur := node; cur != nil; cur = cur.Else {
			condDS := ds.clone()
			for _, st := range cur.Cond {
				an.walkStmt(st, &condDS, true, depth)
			}
			thenDS := condDS.clone()
			for _, st := range cur.Then {
				an.walkStmt(st, &thenDS, true, depth)
			}
		}

	case *syntax.WhileClause:
		an.SimpleOrCDChain = false
		loopDS := ds.clone()
		for _, st := range node.Cond {
			an.walkStmt(st, &loopDS, true, depth)
		}
		for _, st := range node.Do {
			an.walkStmt(st, &loopDS, true, depth)
		}

	case *syntax.ForClause:
		an.SimpleOrCDChain = false
		if wl, ok := node.Loop.(*syntax.WordIter); ok {
			for _, w := range wl.Items {
				an.walkWordSubs(w, ds.clone(), depth)
			}
		}
		loopDS := ds.clone()
		for _, st := range node.Do {
			an.walkStmt(st, &loopDS, true, depth)
		}

	case *syntax.CaseClause:
		an.SimpleOrCDChain = false
		an.walkWordSubs(node.Word, ds.clone(), depth)
		for _, item := range node.Items {
			for _, p := range item.Patterns {
				an.walkWordSubs(p, ds.clone(), depth)
			}
			caseDS := ds.clone()
			for _, st := range item.Stmts {
				an.walkStmt(st, &caseDS, true, depth)
			}
		}

	case *syntax.FuncDecl:
		an.SimpleOrCDChain = false
		fnDS := ds.clone()
		an.walkStmt(node.Body, &fnDS, true, depth)

	case *syntax.TimeClause:
		an.SimpleOrCDChain = false
		an.walkStmt(node.Stmt, ds, true, depth)

	case *syntax.CoprocClause:
		an.SimpleOrCDChain = false
		subDS := ds.clone()
		an.walkStmt(node.Stmt, &subDS, true, depth)

	case *syntax.DeclClause:
		an.SimpleOrCDChain = false
		for _, assign := range node.Args {
			an.walkAssignSubs(assign, ds.clone(), depth)
		}

	case *syntax.TestClause:
		an.SimpleOrCDChain = false
		syntax.Walk(node, func(n syntax.Node) bool {
			if w, ok := n.(*syntax.Word); ok {
				an.walkWordSubs(w, ds.clone(), depth)
				return false
			}
			return true
		})

	default:
		an.SimpleOrCDChain = false
		syntax.Walk(cmd, func(n syntax.Node) bool {
			if cs, ok := n.(*syntax.CmdSubst); ok {
				subDS := ds.clone()
				for _, st := range cs.Stmts {
					an.walkStmt(st, &subDS, true, depth)
				}
				return false
			}
			return true
		})
	}
}

func (an *CompoundAnalysis) walkCallExpr(node *syntax.CallExpr, ds *dirState, nested, hasRedir bool, depth int) {
	// Always walk command substitutions inside env assignments and arguments.
	for _, assign := range node.Assigns {
		an.walkAssignSubs(assign, ds.clone(), depth)
	}
	for _, w := range node.Args {
		an.walkWordSubs(w, ds.clone(), depth)
	}

	if len(node.Assigns) > 0 && len(node.Args) > 0 {
		an.SimpleOrCDChain = false
	}
	if len(node.Args) == 0 {
		// Pure assignment (e.g. `X=1` or `X=$(...)`).
		an.SimpleOrCDChain = false
		return
	}

	rawArgv, full := leadingArgv(node.Args)
	if !full || len(rawArgv) == 0 {
		an.HasDynamicCmd = true
		an.SimpleOrCDChain = false
		if len(rawArgv) == 0 {
			return
		}
	}

	// Check for `cd` (plain or `builtin cd`), without wrappers.
	if isPlainCD(rawArgv) && !hasRedir && len(node.Assigns) == 0 {
		cdArgs := cdArguments(rawArgv)
		if full && ds.safe {
			if nextDir, ok := evalSafeCD(ds.dir, cdArgs); ok {
				ds.dir = nextDir
				an.Commands = append(an.Commands, SubCommand{
					Argv:     []string{"cd", nextDir},
					RawArgv:  rawArgv,
					Dir:      nextDir,
					DirSafe:  true,
					IsCD:     true,
					Nested:   nested,
					HasRedir: false,
				})
				return
			}
		}
		// Any escaping, dynamic, absolute, home, or flag-bearing `cd` taints
		// directory tracking and fails closed.
		an.HasEscapeCD = true
		an.SimpleOrCDChain = false
		ds.safe = false
		ds.dir = ""
		an.Commands = append(an.Commands, SubCommand{
			Argv:     stripEnvAndPath(rawArgv),
			RawArgv:  rawArgv,
			Dir:      "",
			DirSafe:  false,
			IsCD:     false,
			Nested:   nested,
			HasRedir: hasRedir,
		})
		return
	}

	stripped, opaqueWrap := normalizeCompoundArgv(rawArgv)
	if opaqueWrap {
		an.HasOpaqueWrap = true
		an.SimpleOrCDChain = false
	}
	sub := SubCommand{
		Argv:     stripped,
		RawArgv:  rawArgv,
		Dir:      ds.dir,
		DirSafe:  ds.safe,
		IsCD:     false,
		Nested:   nested,
		HasRedir: hasRedir,
	}
	an.Commands = append(an.Commands, sub)

	// Check effective-directory guardrail edits (e.g. `cd .git/hooks && rm pre-commit`).
	if isGuardrailCommand(ds.dir, stripped) {
		an.HasGuardrailDir = true
	}

	// Recursively unwrap `sh -c`, `bash -lc`, `eval`, etc.
	if inner, isWrap, wrapOpaque := parseShellWrapper(stripped); isWrap {
		an.SimpleOrCDChain = false
		if !full || wrapOpaque || inner == "" {
			an.HasOpaqueWrap = true
			return
		}
		innerDS := ds.clone()
		an.walkScript(inner, &innerDS, true, depth+1)
	}
}

func (an *CompoundAnalysis) walkAssignSubs(assign *syntax.Assign, ds dirState, depth int) {
	if assign == nil {
		return
	}
	an.walkWordSubs(assign.Value, ds, depth)
	if assign.Array != nil {
		for _, elem := range assign.Array.Elems {
			an.walkWordSubs(elem.Value, ds, depth)
		}
	}
}

// walkWordSubs walks every Command Substitution $(...) / `...` and Process
// Substitution <(...) / >(...) embedded inside a word (including inside double
// quotes).
func (an *CompoundAnalysis) walkWordSubs(w *syntax.Word, ds dirState, depth int) {
	if w == nil {
		return
	}
	syntax.Walk(w, func(n syntax.Node) bool {
		switch part := n.(type) {
		case *syntax.CmdSubst:
			an.SimpleOrCDChain = false
			subDS := ds.clone()
			for _, st := range part.Stmts {
				an.walkStmt(st, &subDS, true, depth)
			}
			return false
		case *syntax.ProcSubst:
			an.SimpleOrCDChain = false
			subDS := ds.clone()
			for _, st := range part.Stmts {
				an.walkStmt(st, &subDS, true, depth)
			}
			return false
		case *syntax.ArithmExp:
			an.SimpleOrCDChain = false
		}
		return true
	})
}

func isPlainCD(rawArgv []string) bool {
	if len(rawArgv) == 0 {
		return false
	}
	if rawArgv[0] == "cd" {
		return true
	}
	return rawArgv[0] == "builtin" && len(rawArgv) >= 2 && rawArgv[1] == "cd"
}

func cdArguments(rawArgv []string) []string {
	if len(rawArgv) >= 2 && rawArgv[0] == "builtin" && rawArgv[1] == "cd" {
		return rawArgv[2:]
	}
	return rawArgv[1:]
}

// evalSafeCD computes the next workspace-relative directory for `cd <args>`.
// Returns ("", false) for bare `cd` (goes to $HOME), `cd -` ($OLDPWD), flags,
// absolute paths, `~` paths, NUL/control characters, or ANY `..` segment
// (preventing logical-vs-physical symlink `..` escapes).
func evalSafeCD(curDir string, args []string) (string, bool) {
	if len(args) == 2 && args[0] == "--" {
		args = args[1:]
	}
	if len(args) != 1 {
		return "", false
	}
	target := args[0]
	if target == "" || target == "-" || strings.HasPrefix(target, "-") {
		return "", false
	}
	if strings.HasPrefix(target, "~") || filepath.IsAbs(target) {
		return "", false
	}
	if strings.ContainsRune(target, '\x00') {
		return "", false
	}
	for _, seg := range strings.Split(filepath.ToSlash(target), "/") {
		if seg == ".." {
			return "", false
		}
	}
	if curDir == "" {
		curDir = "."
	}
	next := filepath.Clean(filepath.Join(curDir, target))
	if next == ".." || strings.HasPrefix(next, ".."+string(filepath.Separator)) || filepath.IsAbs(next) {
		return "", false
	}
	return filepath.ToSlash(next), true
}

// wrapperValueFlags lists the exact option flags that consume a separate
// following argument token for each supported wrapper command, so boolean
// flags (e.g. `sudo -n`, `sudo -E`, `command -p`) never eat the wrapped
// command name.
var wrapperValueFlags = map[string]map[string]bool{
	"sudo": {
		"-u": true, "--user": true,
		"-g": true, "--group": true,
		"-C": true, "--close-from": true,
		"-D": true, "--chdir": true,
		"-h": true, "--host": true,
		"-p": true, "--prompt": true,
		"-r": true, "--role": true,
		"-t": true, "--type": true,
		"-T": true, "--command-timeout": true,
		"-U": true, "--other-user": true,
		"-R": true, "--chroot": true,
	},
	"env": {
		"-u": true, "--unset": true,
		"-C": true, "--chdir": true,
		"-P": true, "-a": true,
		"--block-signal": true, "--default-signal": true, "--ignore-signal": true,
	},
	"nice": {
		"-n": true, "--adjustment": true,
	},
	"timeout": {
		"-k": true, "--kill-after": true,
		"-s": true, "--signal": true,
	},
	"time": {
		"-f": true, "--format": true,
		"-o": true, "--output": true,
	},
	"stdbuf": {
		"-i": true, "--input": true,
		"-o": true, "--output": true,
		"-e": true, "--error": true,
	},
	"watch": {
		"-n": true, "--interval": true,
	},
	"xargs": {
		"-a": true, "--arg-file": true,
		"-d": true, "--delimiter": true,
		"-E": true, "-I": true, "-L": true, "-l": true,
		"-n": true, "--max-args": true,
		"-P": true, "--max-procs": true,
		"-s": true, "--max-chars": true,
		"-J": true, "-R": true, "-S": true,
	},
	"ionice": {
		"-c": true, "--class": true,
		"-n": true, "--classdata": true,
		"-p": true, "-P": true, "-u": true,
	},
	"command": {},
	"nohup":   {},
	"setsid":  {},
	"chrt":    {},
}

// normalizeCompoundArgv strips leading wrappers one layer at a time using
// explicit per-wrapper flag tables (handling `--`, `sudo -n`, `sudo -E`,
// `sudo --`, `command -p`, `env KEY=VAL`, `timeout 5`, and failing closed via
// opaque=true on `env -S` / `--split-string`).
func normalizeCompoundArgv(argv []string) (stripped []string, opaque bool) {
	out := append([]string(nil), argv...)
	for len(out) > 1 {
		head := basename(out[0])
		if !leadingWrappers[head] {
			break
		}
		if head == "env" {
			// Check for -S / --split-string even when the payload is embedded in
			// a single final flag token (e.g. `env --split-string="cmd"`).
			for _, tok := range out[1:] {
				if tok == "--" || !strings.HasPrefix(tok, "-") || tok == "-" {
					break
				}
				if isEnvSplitStringFlag(tok) {
					opaque = true
					break
				}
			}
		}
		valFlags := wrapperValueFlags[head]
		out = out[1:]
		for len(out) > 1 {
			tok := out[0]
			if tok == "--" {
				out = out[1:]
				break
			}
			if !strings.HasPrefix(tok, "-") || tok == "-" {
				break
			}
			out = out[1:]
			if flagTakesNextToken(tok, valFlags) && len(out) > 1 {
				out = out[1:]
			}
		}
		// `env` and `sudo` allow leading KEY=VAL environment assignments before the command.
		if head == "env" || head == "sudo" {
			for len(out) > 1 && isEnvAssignToken(out[0]) {
				out = out[1:]
			}
		}
		// `timeout` and `chrt` take one positional parameter (duration / priority) before the command.
		if (head == "timeout" || head == "chrt") && len(out) > 1 {
			out = out[1:]
		}
	}
	if len(out) > 0 {
		out[0] = basename(out[0])
	}
	return out, opaque
}

func flagTakesNextToken(tok string, valFlags map[string]bool) bool {
	if strings.Contains(tok, "=") {
		return false
	}
	if strings.HasPrefix(tok, "--") {
		return valFlags[tok]
	}
	if len(tok) < 2 || tok[0] != '-' {
		return false
	}
	// Walk short-flag cluster left-to-right: if an interior char takes a value
	// (e.g. `-uroot`), the remainder of tok is its attached argument (0 extra
	// tokens consumed). Only if the final char takes a value (e.g. `-u`, `-nu`)
	// does it consume the next argv token.
	for i := 1; i < len(tok); i++ {
		if valFlags["-"+tok[i:i+1]] {
			return i == len(tok)-1
		}
	}
	return false
}

func isEnvSplitStringFlag(tok string) bool {
	if tok == "-S" || tok == "--split-string" || strings.HasPrefix(tok, "--split-string=") {
		return true
	}
	return len(tok) >= 2 && tok[0] == '-' && tok[1] != '-' && strings.ContainsRune(tok[1:], 'S')
}

func isEnvAssignToken(tok string) bool {
	i := strings.IndexByte(tok, '=')
	return i > 0 && !strings.HasPrefix(tok, "-")
}

// parseShellWrapper parses `eval [--] <cmd...>` and POSIX/bash/zsh/dash/ksh
// `-c` invocations (e.g. `bash --rcfile /dev/null -c '...'`, `sh -c -e '...'`,
// `sh -c -- '...'`), distinguishing short-flag clusters containing `'c'` from
// long options like `--rcfile` or `--norc` and failing closed when ambiguous.
func parseShellWrapper(argv []string) (inner string, isWrap bool, opaque bool) {
	if len(argv) == 0 {
		return "", false, false
	}
	switch basename(argv[0]) {
	case "eval":
		rest := argv[1:]
		if len(rest) > 0 && rest[0] == "--" {
			rest = rest[1:]
		}
		joined := strings.Join(rest, " ")
		return joined, true, strings.TrimSpace(joined) == ""

	case "sh", "bash", "zsh", "dash", "ksh":
		sawC := false
		i := 1
		for i < len(argv) {
			tok := argv[i]
			if tok == "--" || tok == "-" {
				i++
				break
			}
			// Value-taking long and short shell options before the `-c` payload.
			if tok == "--rcfile" || tok == "--init-file" || tok == "-o" || tok == "+o" || tok == "-O" || tok == "+O" {
				if i+1 >= len(argv) {
					return "", sawC, true
				}
				i += 2
				continue
			}
			if strings.HasPrefix(tok, "--") {
				// Long option (e.g. --login, --norc, --rcfile=/dev/null): never treat as -c.
				i++
				continue
			}
			if len(tok) >= 2 && (tok[0] == '-' || tok[0] == '+') {
				if tok[0] == '-' && strings.ContainsRune(tok[1:], 'c') {
					sawC = true
				}
				last := tok[len(tok)-1]
				if (last == 'o' || last == 'O') && i+1 < len(argv) {
					i += 2
					continue
				}
				i++
				continue
			}
			break
		}
		if !sawC {
			return "", false, false
		}
		if i >= len(argv) {
			return "", true, true
		}
		return argv[i], true, false
	}
	return "", false, false
}

func isShellInterpreter(name string) bool {
	switch basename(name) {
	case "sh", "bash", "zsh", "dash", "ksh", "eval":
		return true
	}
	return false
}

func countNonCD(cmds []SubCommand) int {
	n := 0
	for _, c := range cmds {
		if !c.IsCD {
			n++
		}
	}
	return n
}

func isGuardrailTarget(curDir, target string) bool {
	if target == "" {
		return false
	}
	joined := target
	if !filepath.IsAbs(target) && curDir != "" && curDir != "." {
		joined = filepath.Join(curDir, target)
	}
	clean := filepath.ToSlash(filepath.Clean(joined))
	for _, protected := range []string{".git/hooks", ".git/config", ".gravity", ".mcp.json", "policy.json", "policy.yaml"} {
		if clean == protected ||
			strings.HasPrefix(clean, protected+"/") ||
			strings.Contains(clean, "/"+protected+"/") ||
			strings.HasSuffix(clean, "/"+protected) {
			return true
		}
	}
	return false
}

func isGuardrailCommand(curDir string, argv []string) bool {
	if len(argv) == 0 {
		return false
	}
	mutating := false
	switch argv[0] {
	case "rm", "mv", "cp", "chmod", "chown", "tee", "ln", "touch", "truncate", "dd":
		mutating = true
	case "sed":
		for _, a := range argv[1:] {
			if a == "-i" || strings.HasPrefix(a, "-i") || a == "--in-place" {
				mutating = true
				break
			}
		}
	}
	if !mutating {
		return false
	}
	if curDir != "" && isGuardrailTarget(".", curDir) {
		return true
	}
	for _, a := range argv[1:] {
		if strings.HasPrefix(a, "-") {
			continue
		}
		if isGuardrailTarget(curDir, a) {
			return true
		}
	}
	return false
}

// IsDestructiveCompound classifies compound shell commands using the full AST
// evaluator (POL-4, POL-7). It fails closed on unparseable syntax, opaque shell
// wrappers (`sh -c $X`, `eval $X`), pipe-to-shell (`curl ... | sh`), effective-
// directory guardrail edits (`cd .git/hooks && rm pre-commit`), and any nested
// destructive sub-command inside &&, ||, ;, |, (...), {...}, $(...), backticks,
// `sh -c`, or `eval`.
func IsDestructiveCompound(command string) (bool, string) {
	if name, ok := rawDestructive(command); ok {
		return true, name
	}
	an := AnalyzeCompound(command)
	if !an.ParseOK {
		return true, "unparseable"
	}
	if an.HasOpaqueWrap {
		return true, "opaque-shell-wrapper"
	}
	if an.HasPipeToShell {
		return true, "pipe-to-shell"
	}
	if an.HasGuardrailDir {
		return true, "guardrail-edit"
	}
	for _, sub := range an.Commands {
		if sub.IsCD {
			continue
		}
		if name, ok := destructiveArgv(sub.Argv); ok {
			return true, name
		}
	}
	return false, ""
}

// IsReadOnlyCompound reports whether command is a single read-only command OR
// a benign workspace-contained `cd <relpath> && <read-only>` chain (POL-7).
// Rejects escaping `cd`, redirects, pipes, command substitutions, subshells,
// path-specified binaries, dangerous flags, and any destructive command.
func IsReadOnlyCompound(command string) bool {
	if d, _ := IsDestructiveCompound(command); d {
		return false
	}
	an := AnalyzeCompound(command)
	if !an.ParseOK || !an.SimpleOrCDChain || an.HasDynamicCmd || an.HasRedirect || an.HasEscapeCD || an.HasOpaqueWrap {
		return false
	}
	nonCD := 0
	for _, sub := range an.Commands {
		if sub.IsCD {
			continue
		}
		nonCD++
		if !isReadOnlySubCommand(sub) {
			return false
		}
	}
	return nonCD == 1
}

func isReadOnlySubCommand(sub SubCommand) bool {
	if len(sub.RawArgv) == 0 || strings.Contains(sub.RawArgv[0], "/") {
		return false
	}
	for _, arg := range sub.RawArgv[1:] {
		for _, bad := range dangerousReadFlags {
			if arg == bad || strings.HasPrefix(arg, bad+"=") {
				return false
			}
		}
	}
	for _, p := range readOnlyCommands {
		if matchTokens(sub.RawArgv, p) {
			return true
		}
	}
	return false
}

// EvaluateCompound evaluates policy rules across compound shell statements
// using AST decomposition and per-subcommand effective directory tracking
// (POL-1, POL-7):
//   - Deny always wins across every sub-command (including inside &&, ||, ;, |,
//     subshells, $(...), backticks, `sh -c`, `eval`) and effective path.
//   - Benign relative `cd <relpath>` prefixes staying inside the workspace do
//     not trigger false Ask prompts when followed by an allowed command (e.g.
//     `cd subdir && git status` with an `Allow: git` rule).
//   - Escaping `cd` (`cd ..`, `cd /`, `cd ~`, `cd $VAR`), dynamic commands,
//     redirects, pipes, substitutions, subshells, wrappers, and unparseable
//     syntax NEVER auto-allow (fail closed).
func (p Policy) EvaluateCompound(a Action) (Decision, bool) {
	if a.Command == "" {
		return p.evalArgv(nil, a)
	}
	an := AnalyzeCompound(a.Command)
	if !an.ParseOK {
		// Unparseable command: only non-command Deny/Ask rules can apply; never auto-allow.
		d, m := p.evalArgv(nil, a)
		if d == Deny {
			return Deny, true
		}
		return Ask, m
	}

	anyMatch := false
	allAllow := true
	nonCDCount := 0

	for _, sub := range an.Commands {
		if sub.IsCD {
			// Check if an explicit Deny rule targets `cd` or the target directory.
			cdAction := effectiveSubAction(a, sub)
			if d, m := p.evalArgv(sub.Argv, cdAction); d == Deny {
				return Deny, m
			}
			continue
		}
		nonCDCount++
		subAct := effectiveSubAction(a, sub)
		d, m := p.evalArgv(sub.Argv, subAct)
		if m {
			anyMatch = true
		}
		if d == Deny {
			return Deny, true
		}
		if d != Allow {
			allAllow = false
		}
	}

	if nonCDCount > 0 && an.SimpleOrCDChain && !an.HasDynamicCmd && !an.HasRedirect &&
		!an.HasEscapeCD && !an.HasOpaqueWrap && !an.HasPipeToShell && !an.HasGuardrailDir && allAllow {
		return Allow, true
	}
	return Ask, anyMatch
}

func effectiveSubAction(base Action, sub SubCommand) Action {
	out := base
	if sub.DirSafe && sub.Dir != "" && sub.Dir != "." {
		if out.Path == "" {
			out.Path = sub.Dir
		} else if !filepath.IsAbs(out.Path) {
			out.Path = filepath.ToSlash(filepath.Clean(filepath.Join(sub.Dir, out.Path)))
		}
	}
	return out
}
