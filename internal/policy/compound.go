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
	Argv           []string // wrapper/path-normalized argv (normalizeCompoundArgv)
	RawArgv        []string // leading literal argv before stripping wrappers/paths
	Dir            string   // deterministic effective dir relative to workspace root ("." or "a/b"); "" when uncertain/escaped
	Dirs           []string // all statically reachable effective dirs (including control-flow branches)
	DirSafe        bool     // true iff Dir is a single statically verified path inside workspace root
	IsCD           bool     // true iff this command is a benign relative `cd` staying inside workspace
	Nested         bool     // true iff inside $(...), `...`, <(...), subshell, pipe, control flow, or sh -c/eval
	HasRedir       bool     // true iff the enclosing statement has I/O redirections
	HasDynamicArgs bool     // true iff one or more arguments after RawArgv were non-literal
}

// CompoundAnalysis is the structured AST analysis of a shell command string.
type CompoundAnalysis struct {
	ParseOK           bool
	SimpleOrCDChain   bool         // single simple command or benign relative `cd` prefix chain with no pipes/redirs/subshells/substitutions
	HasDynamicCmd     bool         // any CallExpr had non-literal command/args
	HasDynamicCmdName bool         // any CallExpr (or wrapped command) had a non-literal command name
	HasRedirect       bool         // any statement had I/O redirections
	HasEscapeCD       bool         // any `cd` escaped workspace or used dynamic/unknown target
	HasOpaqueWrap     bool         // `sh -c`/`eval`/stdin-shell with non-literal body, file redirect, or depth overflow
	HasPipeToShell    bool         // pipeline feeding into sh/bash/zsh/dash/ksh/fish/ash/mksh/eval
	HasGuardrailDir   bool         // command or redirect targeting .git, .gravity, .mcp.json, policy.yaml, or policy.json
	Commands          []SubCommand // every extracted command in execution order
	EffectiveDir      string       // final effective working dir ("." when at root, "" if unsafe/unknown)
}

const maxBranchDirs = 32

type dirState struct {
	dir     string   // deterministic cleaned relative path ("." for root, "a/b" for subdirs)
	safe    bool     // true iff dir is single, deterministic, and statically inside workspace
	altDirs []string // union of reachable dirs after divergent control flow / flag-bearing cd
}

func initialDirState() dirState {
	return dirState{dir: ".", safe: true}
}

func (d dirState) clone() dirState {
	var alts []string
	if len(d.altDirs) > 0 {
		alts = append([]string(nil), d.altDirs...)
	}
	return dirState{dir: d.dir, safe: d.safe, altDirs: alts}
}

func (d dirState) possibleDirs() []string {
	if len(d.altDirs) > 0 {
		return append([]string(nil), d.altDirs...)
	}
	if d.dir != "" {
		return []string{d.dir}
	}
	return nil
}

func (d *dirState) mergeBranches(branches []dirState) {
	if len(branches) == 0 {
		return
	}
	first := branches[0]
	allSameSafe := first.safe && len(first.altDirs) == 0 && first.dir != ""
	if allSameSafe {
		for _, b := range branches[1:] {
			if !b.safe || len(b.altDirs) > 0 || b.dir != first.dir {
				allSameSafe = false
				break
			}
		}
	}
	if allSameSafe {
		*d = first.clone()
		return
	}
	seen := map[string]bool{}
	var merged []string
	for _, b := range branches {
		for _, dir := range b.possibleDirs() {
			if dir == "" || seen[dir] {
				continue
			}
			seen[dir] = true
			merged = append(merged, dir)
			if len(merged) >= maxBranchDirs {
				break
			}
		}
		if len(merged) >= maxBranchDirs {
			break
		}
	}
	d.safe = false
	d.dir = ""
	d.altDirs = merged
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
		dirs := ds.possibleDirs()
		if len(dirs) == 0 {
			dirs = []string{"."}
		}
		for _, r := range st.Redirs {
			an.walkWordSubs(r.Word, ds.clone(), depth)
			an.walkWordSubs(r.Hdoc, ds.clone(), depth)
			if target, ok := wordLit(r.Word); ok {
				for _, dir := range dirs {
					if isGuardrailTarget(dir, target) {
						an.HasGuardrailDir = true
						break
					}
				}
			}
		}
	}
	an.walkCmd(st.Cmd, ds, nested || st.Background, st.Redirs, depth)
}

func (an *CompoundAnalysis) walkCmd(cmd syntax.Command, ds *dirState, nested bool, redirs []*syntax.Redirect, depth int) {
	if cmd == nil {
		return
	}
	switch node := cmd.(type) {
	case *syntax.CallExpr:
		an.walkCallExpr(node, ds, nested, redirs, depth)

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
			// `X || Y`: Y runs only if X failed — propagate both reachable exit dirs.
			an.SimpleOrCDChain = false
			pre := ds.clone()
			xDS := pre.clone()
			an.walkStmt(node.X, &xDS, true, depth)
			yDS := pre.clone()
			an.walkStmt(node.Y, &yDS, true, depth)
			ds.mergeBranches([]dirState{xDS, yDS})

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
		// `if ...; then ...; elif ...; else ...; fi` runs in the current shell;
		// propagate all reachable branch exit directories into ds.
		an.SimpleOrCDChain = false
		condDS := ds.clone()
		var exits []dirState
		sawElse := false
		for cur := node; cur != nil; cur = cur.Else {
			if len(cur.Cond) == 0 {
				sawElse = true
				elseDS := condDS.clone()
				for _, st := range cur.Then {
					an.walkStmt(st, &elseDS, true, depth)
				}
				exits = append(exits, elseDS)
				continue
			}
			for _, st := range cur.Cond {
				an.walkStmt(st, &condDS, true, depth)
			}
			thenDS := condDS.clone()
			for _, st := range cur.Then {
				an.walkStmt(st, &thenDS, true, depth)
			}
			exits = append(exits, thenDS)
		}
		if !sawElse {
			exits = append(exits, condDS)
		}
		ds.mergeBranches(exits)

	case *syntax.WhileClause:
		// `while`/`until` runs in the current shell; 0 iterations exits at condDS,
		// >=1 iterations exits at loopDS.
		an.SimpleOrCDChain = false
		condDS := ds.clone()
		for _, st := range node.Cond {
			an.walkStmt(st, &condDS, true, depth)
		}
		loopDS := condDS.clone()
		for _, st := range node.Do {
			an.walkStmt(st, &loopDS, true, depth)
		}
		ds.mergeBranches([]dirState{condDS, loopDS})

	case *syntax.ForClause:
		// `for` runs in the current shell; 0 iterations keeps entry ds, >=1 exits at loopDS.
		an.SimpleOrCDChain = false
		if wl, ok := node.Loop.(*syntax.WordIter); ok {
			for _, w := range wl.Items {
				an.walkWordSubs(w, ds.clone(), depth)
			}
		}
		entry := ds.clone()
		loopDS := ds.clone()
		for _, st := range node.Do {
			an.walkStmt(st, &loopDS, true, depth)
		}
		ds.mergeBranches([]dirState{entry, loopDS})

	case *syntax.CaseClause:
		// `case` runs in the current shell; propagate all branch exit directories.
		an.SimpleOrCDChain = false
		an.walkWordSubs(node.Word, ds.clone(), depth)
		entry := ds.clone()
		exits := []dirState{entry}
		for _, item := range node.Items {
			for _, p := range item.Patterns {
				an.walkWordSubs(p, ds.clone(), depth)
			}
			caseDS := entry.clone()
			for _, st := range item.Stmts {
				an.walkStmt(st, &caseDS, true, depth)
			}
			exits = append(exits, caseDS)
		}
		ds.mergeBranches(exits)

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

func (an *CompoundAnalysis) walkCallExpr(node *syntax.CallExpr, ds *dirState, nested bool, redirs []*syntax.Redirect, depth int) {
	hasRedir := len(redirs) > 0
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
			an.HasDynamicCmdName = true
			return
		}
	}

	// Track `cd` (plain or `builtin cd`) even when redirects or env assignments
	// are attached (`cd .git/hooks 2>/dev/null && rm pre-commit`, `FOO=1 cd ...`),
	// while keeping SimpleOrCDChain=false and IsCD=false whenever redirs/assigns exist.
	if isPlainCD(rawArgv) {
		cdArgs := cdArguments(rawArgv)
		cdEnvOverride := hasCDEnvOverride(node.Assigns)
		benignCD := !hasRedir && len(node.Assigns) == 0
		if !cdEnvOverride && full {
			if ds.safe {
				if nextDir, ok := evalSafeCD(ds.dir, cdArgs); ok {
					ds.dir = nextDir
					ds.altDirs = nil
					an.Commands = append(an.Commands, SubCommand{
						Argv:     []string{"cd", nextDir},
						RawArgv:  rawArgv,
						Dir:      nextDir,
						Dirs:     []string{nextDir},
						DirSafe:  true,
						IsCD:     benignCD,
						Nested:   nested,
						HasRedir: hasRedir,
					})
					return
				}
			} else if len(ds.altDirs) > 0 {
				var nextAlts []string
				allOK := true
				for _, cur := range ds.altDirs {
					nd, ok := evalSafeCD(cur, cdArgs)
					if !ok {
						allOK = false
						break
					}
					nextAlts = append(nextAlts, nd)
				}
				if allOK {
					ds.altDirs = dedupDirs(nextAlts)
					an.Commands = append(an.Commands, SubCommand{
						Argv:     []string{"cd", cdArgs[len(cdArgs)-1]},
						RawArgv:  rawArgv,
						Dir:      "",
						Dirs:     ds.possibleDirs(),
						DirSafe:  false,
						IsCD:     false,
						Nested:   nested,
						HasRedir: hasRedir,
					})
					return
				}
			}
		}
		// Any escaping, dynamic, absolute, home, CDPATH-overridden, or flag-bearing
		// `cd` taints directory tracking and fails closed — while still recording
		// any literal target path in altDirs so subsequent guardrail/PathPrefix
		// checks (e.g. `cd -P .git/hooks && rm pre-commit`) still trigger.
		an.HasEscapeCD = true
		an.SimpleOrCDChain = false
		prevDirs := ds.possibleDirs()
		ds.safe = false
		ds.dir = ""
		ds.altDirs = candidateCDTargets(prevDirs, cdArgs)
		strippedCD, _, _ := normalizeCompoundArgv(rawArgv, full)
		an.Commands = append(an.Commands, SubCommand{
			Argv:           strippedCD,
			RawArgv:        rawArgv,
			Dir:            "",
			Dirs:           ds.possibleDirs(),
			DirSafe:        false,
			IsCD:           false,
			Nested:         nested,
			HasRedir:       hasRedir,
			HasDynamicArgs: !full,
		})
		return
	}

	stripped, opaqueWrap, dynamicCmdName := normalizeCompoundArgv(rawArgv, full)
	if opaqueWrap {
		an.HasOpaqueWrap = true
		an.SimpleOrCDChain = false
	}
	if dynamicCmdName {
		an.HasDynamicCmdName = true
		an.SimpleOrCDChain = false
	}
	dirs := ds.possibleDirs()
	sub := SubCommand{
		Argv:           stripped,
		RawArgv:        rawArgv,
		Dir:            ds.dir,
		Dirs:           dirs,
		DirSafe:        ds.safe,
		IsCD:           false,
		Nested:         nested,
		HasRedir:       hasRedir,
		HasDynamicArgs: !full,
	}
	an.Commands = append(an.Commands, sub)

	// Check effective-directory guardrail edits across all reachable directories
	// (e.g. `cd .git/hooks && rm pre-commit`, `if true; then cd .git/hooks; fi; rm pre-commit`).
	if isGuardrailCommandDirs(dirs, stripped) {
		an.HasGuardrailDir = true
	}

	// Recursively unwrap `sh -c`, `bash -lc`, `fish --command`, `eval`, etc.
	if inner, isWrap, wrapOpaque := parseShellWrapper(stripped); isWrap {
		an.SimpleOrCDChain = false
		if !full || wrapOpaque || inner == "" {
			an.HasOpaqueWrap = true
			return
		}
		innerDS := ds.clone()
		an.walkScript(inner, &innerDS, true, depth+1)
		return
	}

	// Unwrap or fail closed on stdin-fed shell scripts (`bash <<< '...'`,
	// `sh <<'EOF' ... EOF`, `sh < script.sh`) and dynamic shell flags (`bash $FLAGS ...`).
	if len(stripped) > 0 && isShellInterpreter(stripped[0]) {
		if !full {
			an.HasOpaqueWrap = true
			an.SimpleOrCDChain = false
		}
		if hasRedir {
			an.walkShellStdinRedirs(redirs, ds, depth)
		}
	}
}

func (an *CompoundAnalysis) walkShellStdinRedirs(redirs []*syntax.Redirect, ds *dirState, depth int) {
	for _, r := range redirs {
		if r == nil {
			continue
		}
		// Only inspect redirects feeding stdin (fd 0 or default unset).
		if r.N != nil && r.N.Value != "0" {
			continue
		}
		switch r.Op {
		case syntax.RdrIn, syntax.RdrInOut:
			// `sh < script.sh`: file contents are unknown statically -> fail closed.
			an.HasOpaqueWrap = true
			an.SimpleOrCDChain = false
		case syntax.WordHdoc:
			// `bash <<< '...'`: recursively inspect literal herestring; dynamic fails closed.
			an.SimpleOrCDChain = false
			if body, ok := wordLit(r.Word); ok {
				if strings.TrimSpace(body) != "" {
					innerDS := ds.clone()
					an.walkScript(body, &innerDS, true, depth+1)
				}
			} else {
				an.HasOpaqueWrap = true
			}
		case syntax.Hdoc, syntax.DashHdoc:
			// `sh <<'EOF' ... EOF` / `sh <<EOF ... EOF`: inspect literal heredoc; dynamic fails closed.
			an.SimpleOrCDChain = false
			if body, ok := heredocLit(r.Word, r.Hdoc); ok {
				if strings.TrimSpace(body) != "" {
					innerDS := ds.clone()
					an.walkScript(body, &innerDS, true, depth+1)
				}
			} else {
				an.HasOpaqueWrap = true
			}
		}
	}
}

// heredocLit extracts the literal script body of a heredoc redirect. Quoted
// delimiters (`<<'EOF'`, `<<"EOF"`, `<<\EOF`) disable outer expansion so the
// raw body is passed straight to the inner shell parser; unquoted delimiters
// (`<<EOF`) fail closed if any parameter/command expansion is present.
func heredocLit(delim, hdoc *syntax.Word) (string, bool) {
	if hdoc == nil {
		return "", true
	}
	quoted := wordIsQuoted(delim)
	var b strings.Builder
	for _, p := range hdoc.Parts {
		lit, ok := p.(*syntax.Lit)
		if !ok {
			return "", false
		}
		if quoted {
			b.WriteString(lit.Value)
		} else {
			s, ok := unescapeDoubleQuotedLit(lit.Value)
			if !ok {
				return "", false
			}
			b.WriteString(s)
		}
	}
	return b.String(), true
}

func wordIsQuoted(w *syntax.Word) bool {
	if w == nil {
		return false
	}
	for _, p := range w.Parts {
		switch part := p.(type) {
		case *syntax.SglQuoted, *syntax.DblQuoted:
			return true
		case *syntax.Lit:
			if strings.ContainsRune(part.Value, '\\') {
				return true
			}
		}
	}
	return false
}

func hasCDEnvOverride(assigns []*syntax.Assign) bool {
	for _, a := range assigns {
		if a == nil || a.Name == nil {
			continue
		}
		switch a.Name.Value {
		case "CDPATH", "HOME", "OLDPWD":
			return true
		}
	}
	return false
}

func candidateCDTargets(prevDirs, cdArgs []string) []string {
	var target string
	sawDashDash := false
	for _, a := range cdArgs {
		if !sawDashDash && a == "--" {
			sawDashDash = true
			continue
		}
		if !sawDashDash && strings.HasPrefix(a, "-") {
			continue
		}
		target = a
		break
	}
	if target == "" || strings.HasPrefix(target, "~") || strings.ContainsRune(target, '\x00') {
		return nil
	}
	if filepath.IsAbs(target) {
		return []string{filepath.ToSlash(filepath.Clean(target))}
	}
	if len(prevDirs) == 0 {
		prevDirs = []string{"."}
	}
	var out []string
	for _, cur := range prevDirs {
		out = append(out, filepath.ToSlash(filepath.Clean(filepath.Join(cur, target))))
	}
	return dedupDirs(out)
}

func dedupDirs(dirs []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, d := range dirs {
		if d == "" || seen[d] {
			continue
		}
		seen[d] = true
		out = append(out, d)
		if len(out) >= maxBranchDirs {
			break
		}
	}
	return out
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
	"builtin": {},
	"exec": {
		"-a": true,
	},
	"doas": {
		"-u": true, "-C": true,
	},
	"runuser": {
		"-u": true, "--user": true,
		"-g": true, "--group": true,
		"-G": true, "--supp-group": true,
		"-s": true, "--shell": true,
		"-w": true, "--whitelist-environment": true,
		"-c": true, "--command": true,
	},
}

// normalizeCompoundArgv strips leading wrappers one layer at a time using
// explicit per-wrapper flag tables (handling `--`, `sudo -n`, `sudo -E`,
// `sudo --`, `command -p`, `builtin`, `exec`, `doas`, `runuser`, `env KEY=VAL`,
// `timeout 5`, and failing closed via opaque=true on `env -S` / `--split-string`
// or `runuser -c` / `--command`). When full is false (a non-literal argument
// terminated rawArgv early) and stripping wrapper layers exhausts all literal
// tokens, dynamicCmd=true signals that the wrapped command name itself is dynamic.
func normalizeCompoundArgv(argv []string, full bool) (stripped []string, opaque bool, dynamicCmd bool) {
	out := append([]string(nil), argv...)
	for len(out) > 0 {
		head := basename(out[0])
		if !leadingWrappers[head] {
			break
		}
		if full && len(out) == 1 {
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
		if head == "runuser" {
			// `runuser -c 'cmd'` / `--command=...` runs a shell command string -> opaque.
			for _, tok := range out[1:] {
				if tok == "--" || !strings.HasPrefix(tok, "-") || tok == "-" {
					break
				}
				if tok == "-c" || tok == "--command" || strings.HasPrefix(tok, "--command=") ||
					(len(tok) >= 2 && tok[0] == '-' && tok[1] != '-' && strings.ContainsRune(tok[1:], 'c')) {
					opaque = true
					break
				}
			}
		}
		valFlags := wrapperValueFlags[head]
		out = out[1:]
		for len(out) > 0 {
			if full && len(out) == 1 {
				break
			}
			tok := out[0]
			if tok == "--" {
				out = out[1:]
				break
			}
			if !strings.HasPrefix(tok, "-") || tok == "-" {
				break
			}
			out = out[1:]
			if flagTakesNextToken(tok, valFlags) && len(out) > 0 && (!full || len(out) > 1) {
				out = out[1:]
			}
		}
		// `env` and `sudo` allow leading KEY=VAL environment assignments before the command.
		if head == "env" || head == "sudo" {
			for len(out) > 0 && (!full || len(out) > 1) && isEnvAssignToken(out[0]) {
				out = out[1:]
			}
		}
		// `timeout` and `chrt` take one positional parameter (duration / priority) before the command.
		if (head == "timeout" || head == "chrt") && len(out) > 0 && (!full || len(out) > 1) {
			out = out[1:]
		}
		if len(out) == 0 && !full {
			dynamicCmd = true
			break
		}
	}
	if len(out) > 0 {
		out[0] = basename(out[0])
	}
	return out, opaque, dynamicCmd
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

	case "sh", "bash", "zsh", "dash", "ksh", "fish", "ash", "mksh":
		sawC := false
		i := 1
		for i < len(argv) {
			tok := argv[i]
			if tok == "--" || tok == "-" {
				i++
				break
			}
			if tok == "--command" {
				if i+1 >= len(argv) {
					return "", true, true
				}
				return argv[i+1], true, false
			}
			if strings.HasPrefix(tok, "--command=") {
				body := strings.TrimPrefix(tok, "--command=")
				return body, true, strings.TrimSpace(body) == ""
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
	case "sh", "bash", "zsh", "dash", "ksh", "fish", "ash", "mksh", "eval":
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
	clean := strings.ToLower(filepath.ToSlash(filepath.Clean(joined)))
	for _, seg := range strings.Split(clean, "/") {
		if seg == ".git" || seg == ".gravity" {
			return true
		}
	}
	base := filepath.Base(clean)
	return base == ".mcp.json" || base == "policy.json" || base == "policy.yaml"
}

func isGuardrailCommandDirs(dirs []string, argv []string) bool {
	if len(dirs) == 0 {
		return isGuardrailCommand(".", argv)
	}
	for _, d := range dirs {
		if isGuardrailCommand(d, argv) {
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
	if an.HasDynamicCmdName {
		return true, "dynamic-command"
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
		if sub.HasDynamicArgs {
			if name, ok := destructiveDynamicArgv(sub.Argv); ok {
				return true, name
			}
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
	if hasDangerousReadFlag(sub.RawArgv[1:]) {
		return false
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
//     subshells, control flow, $(...), backticks, `sh -c`, heredocs, `eval`)
//     and all statically reachable effective paths.
//   - Ask beats Allow (Deny > Ask > Allow), and matched `(Ask, true)` is
//     returned whenever an explicit Ask rule matches or a Deny/Ask restriction
//     cannot be ruled out due to dynamic/opaque/unparseable/escaping constructs.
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
		// Unparseable command: non-command Deny/Ask rules apply, and any command
		// restriction rule cannot be ruled out (fail closed as Ask, true).
		d, m := p.evalArgv(nil, a)
		if d == Deny {
			return Deny, true
		}
		if m && d == Ask {
			return Ask, true
		}
		if p.hasAnyCommandRestriction(a) {
			return Ask, true
		}
		return Ask, false
	}

	explicitAsk := false
	allAllow := true
	nonCDCount := 0

	for _, sub := range an.Commands {
		subActions := effectiveSubActions(a, sub)
		if sub.IsCD {
			// Check if an explicit Deny or Ask rule targets `cd` or the target directory.
			for _, cdAct := range subActions {
				d, m := p.evalArgv(sub.Argv, cdAct)
				if d == Deny {
					return Deny, true
				}
				if m && d == Ask {
					explicitAsk = true
				}
			}
			continue
		}
		nonCDCount++
		subAllowed := true
		for _, subAct := range subActions {
			d, m := p.evalArgv(sub.Argv, subAct)
			if d == Deny {
				return Deny, true
			}
			if m && d == Ask {
				explicitAsk = true
				subAllowed = false
			}
			if d != Allow {
				subAllowed = false
			}
			if sub.HasDynamicArgs && p.hasDynamicCommandRestriction(sub, subAct) {
				explicitAsk = true
				subAllowed = false
			}
		}
		if !subAllowed {
			allAllow = false
		}
	}

	if an.HasDynamicCmdName || an.HasOpaqueWrap {
		if p.hasAnyCommandRestriction(a) {
			explicitAsk = true
		}
	}
	if an.HasEscapeCD {
		if p.hasAnyPathRestriction(a) {
			explicitAsk = true
		}
	}

	if nonCDCount > 0 && an.SimpleOrCDChain && !an.HasDynamicCmd && !an.HasRedirect &&
		!an.HasEscapeCD && !an.HasOpaqueWrap && !an.HasPipeToShell && !an.HasGuardrailDir &&
		!explicitAsk && allAllow {
		return Allow, true
	}
	return Ask, explicitAsk
}

func (p Policy) hasAnyCommandRestriction(a Action) bool {
	for _, r := range p.Rules {
		if r.Effect != Deny && r.Effect != Ask {
			continue
		}
		if len(prefixTokens(r.CommandPrefix)) == 0 {
			continue
		}
		if r.Tool != "" && r.Tool != a.Tool {
			continue
		}
		if r.Host != "" && r.Host != a.Host {
			continue
		}
		return true
	}
	return false
}

func (p Policy) hasAnyPathRestriction(a Action) bool {
	for _, r := range p.Rules {
		if r.Effect != Deny && r.Effect != Ask {
			continue
		}
		if strings.TrimSpace(r.PathPrefix) == "" {
			continue
		}
		if r.Tool != "" && r.Tool != a.Tool {
			continue
		}
		if r.Host != "" && r.Host != a.Host {
			continue
		}
		return true
	}
	return false
}

// hasDynamicCommandRestriction reports whether any Deny or Ask rule could match
// sub once its non-literal trailing arguments are expanded at runtime (e.g.
// `Deny: git push` vs `git $SUB origin main` or `git -C . $SUB`).
func (p Policy) hasDynamicCommandRestriction(sub SubCommand, a Action) bool {
	for _, r := range p.Rules {
		if r.Effect != Deny && r.Effect != Ask {
			continue
		}
		toks := prefixTokens(r.CommandPrefix)
		if len(toks) == 0 {
			continue
		}
		if r.Tool != "" && r.Tool != a.Tool {
			continue
		}
		if r.Host != "" && r.Host != a.Host {
			continue
		}
		if r.PathPrefix != "" && sub.DirSafe && !pathMatches(a.Path, r.PathPrefix, true) {
			continue
		}
		if len(sub.Argv) == 0 {
			return true
		}
		if sub.Argv[0] != toks[0] {
			continue
		}
		if len(sub.Argv) < len(toks) && matchTokens(toks, sub.Argv) {
			return true
		}
		if sub.Argv[0] == "git" && len(toks) >= 2 {
			gitSub, _ := gitSubcommand(sub.Argv[1:])
			if gitSub == "" || gitSub == toks[1] {
				return true
			}
		}
	}
	return false
}

func effectiveSubActions(base Action, sub SubCommand) []Action {
	dirs := sub.Dirs
	if len(dirs) == 0 {
		if sub.Dir != "" {
			dirs = []string{sub.Dir}
		} else {
			return []Action{base}
		}
	}
	out := make([]Action, 0, len(dirs))
	for _, dir := range dirs {
		act := base
		if dir != "" && dir != "." {
			if act.Path == "" {
				act.Path = dir
			} else if !filepath.IsAbs(act.Path) {
				act.Path = filepath.ToSlash(filepath.Clean(filepath.Join(dir, act.Path)))
			}
		}
		out = append(out, act)
	}
	return out
}
