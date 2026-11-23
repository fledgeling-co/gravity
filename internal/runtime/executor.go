// Package runtime assembles the tested components into a running agent (PRD §5.2,
// §7): the tool executor here maps a model-issued tool call to its implementation,
// and loop.go drives a turn. The components (model transport, edit engine, shell,
// workspace, plan, session) are built and tested on their own; this package is the
// wiring the PRD calls "the runtime" that the loop logic consults.
package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/lprhodes/gravity/internal/edit"
	"github.com/lprhodes/gravity/internal/model"
	"github.com/lprhodes/gravity/internal/plan"
	"github.com/lprhodes/gravity/internal/sandbox"
	"github.com/lprhodes/gravity/internal/shell"
	"github.com/lprhodes/gravity/internal/tools"
	"github.com/lprhodes/gravity/internal/workspace"
)

// ToolResult is what a tool call produced, fed back to the model as a
// FunctionResponse and recorded as an observation (LOOP-2).
type ToolResult struct {
	Output  string
	IsError bool
}

// Executor runs a model-issued tool call against the real subsystems. It owns no
// loop state; the loop driver calls Execute and records the result. The
// `delegate` tool is handled by the loop driver, which can build subagents, not
// here.
type Executor struct {
	WS     *workspace.Workspace
	Edit   *edit.Engine
	Shell  *shell.Runner
	Jobs   *shell.JobManager
	Plan   *plan.Plan
	Ignore *workspace.Ignorer
	// OnTopic receives update_topic calls (PROMPT-7); nil ignores them.
	OnTopic func(title, summary string)
	// Sandbox is the OS sandbox every command runs under (SBX-1); the zero value
	// (StateNone) runs unwrapped, which only an explicit --no-sandbox should pick.
	Sandbox sandbox.State
	// Home is the user's home, for the sandbox's credential read-deny rules (SBX-3).
	Home string
	// MCP routes a namespaced server tool name to its MCP client (EXT-1); nil means
	// no MCP servers are configured.
	MCP map[string]mcpRoute
	// MCPDeferred is the searchable index of MCP tools that are NOT declared to the
	// model because the server set exceeds the defer threshold (EXT-3). It is empty
	// when every MCP tool is declared directly. tool_search searches it and
	// mcp_invoke calls into MCP by name; both are declared in the deferred case.
	MCPDeferred []MCPToolDoc
	// AllowedTools, when non-nil, restricts which tools this executor will run
	// (AGENT-2): a subagent gets only its kind's subset, so a read-only subagent
	// cannot write. nil means every tool is allowed (the primary agent).
	AllowedTools map[string]bool
	// LSP is the configured language servers (EDIT-8); after a successful edit the
	// file is diagnosed with the matching server and the findings are appended to
	// the tool result. Empty means no diagnostics.
	LSP []edit.LSPServer
}

// diagnose runs the configured LSP for path's language over the file's current
// contents and returns the rendered, capped diagnostics (EDIT-8), or "" when no
// server serves the language, none is configured, or the server reports nothing.
func (e *Executor) diagnose(path string) string {
	if len(e.LSP) == 0 {
		return ""
	}
	ext := filepath.Ext(path)
	var srv *edit.LSPServer
	for i := range e.LSP {
		for _, lg := range e.LSP[i].Langs {
			if lg == ext {
				srv = &e.LSP[i]
				break
			}
		}
	}
	if srv == nil {
		return ""
	}
	// Resolve through the workspace so a path cannot escape it (same validation as
	// the write), and run the language server under the same sandbox policy as
	// run_command (SBX-1) so a configured server is not an unsandboxed subprocess.
	abs, err := e.WS.Resolve(path)
	if err != nil {
		return ""
	}
	data, err := os.ReadFile(abs)
	if err != nil {
		return ""
	}
	run := *srv
	run.Dir = e.WS.Root
	if e.Sandbox == sandbox.StateBwrap || e.Sandbox == sandbox.StatePartial {
		state, root, home := e.Sandbox, e.WS.Root, e.Home
		run.Wrap = func(argv []string) []string {
			wrapped, _, werr := sandbox.WrapCommand(state, root, home, sandbox.NetworkPolicy{}, argv)
			if werr != nil {
				return argv
			}
			return wrapped
		}
	}
	ds, err := run.Diagnose(context.Background(), "file://"+abs, string(data), 10*time.Second)
	if err != nil || len(ds) == 0 {
		return ""
	}
	out := edit.RenderDiagnostics(path, ds)
	const cap = 8000 // TOOL-4: bound what reaches the model
	if len(out) > cap {
		out = out[:cap] + "\n…(diagnostics truncated)"
	}
	return out
}

// outputCap bounds a tool result's text (TOOL-4); CapOutput shapes the overflow.
const grepMatchCap = 200

// Execute dispatches a tool call to its implementation (§9). An unknown tool is
// an error result, not a panic, so a hallucinated tool name ends the call
// cleanly.
func (e *Executor) Execute(ctx context.Context, call model.FunctionCall) ToolResult {
	if e.AllowedTools != nil && !e.AllowedTools[call.Name] {
		return errResult("tool %q is not available to this subagent", call.Name)
	}
	switch call.Name {
	case "view_file":
		return e.viewFile(call.Args)
	case "view_file_outline":
		return e.outline(call.Args)
	case "grep_search":
		return e.grep(call.Args)
	case "find_by_name":
		return e.findByName(call.Args)
	case "list_dir":
		return e.listDir(call.Args)
	case "edit":
		return e.applyEdit(call.Args)
	case "write_to_file":
		return e.writeFile(call.Args)
	case "run_command":
		return e.runCommand(ctx, call.Args)
	case "command_status":
		return e.commandStatus(call.Args)
	case "update_plan":
		return e.updatePlan(call.Args)
	case "update_topic":
		return e.updateTopic(call.Args)
	case "tool_search":
		return e.toolSearch(call.Args)
	case "mcp_invoke":
		return e.mcpInvoke(ctx, call.Args)
	default:
		if route, ok := e.MCP[call.Name]; ok {
			out, isErr, err := route.Call(ctx, call.Args)
			if err != nil {
				return errResult("mcp call %s: %v", call.Name, err)
			}
			return ToolResult{Output: out, IsError: isErr}
		}
		return errResult("unknown tool %q", call.Name)
	}
}

func (e *Executor) viewFile(args map[string]any) ToolResult {
	path := argString(args, "path")
	if path == "" {
		return errResult("view_file needs a path")
	}
	v, err := e.WS.View(path)
	if err != nil {
		return errResult("%v", err)
	}
	if v.Binary {
		return ToolResult{Output: fmt.Sprintf("%s is a binary file (%d bytes)", v.Path, v.Size)}
	}
	if v.Truncated {
		return ToolResult{Output: fmt.Sprintf("%s (%d lines, %s)\n--- head ---\n%s\n--- tail ---\n%s",
			v.Path, v.Lines, v.Note, v.Head, v.Tail)}
	}
	// Record the read in the edit engine's tracker so a later edit of this file is
	// allowed (EDIT-1) and a change on disk since is caught (EDIT-2). Only a whole
	// text file is recorded; a truncated or binary one cannot be edited anyway.
	if e.Edit != nil {
		if real, rerr := e.WS.Resolve(path); rerr == nil {
			if data, derr := os.ReadFile(real); derr == nil {
				e.Edit.NoteRead(path, data)
			}
		}
	}
	return ToolResult{Output: v.Content}
}

func (e *Executor) outline(args map[string]any) ToolResult {
	path := argString(args, "path")
	real, err := e.WS.Resolve(path)
	if err != nil {
		return errResult("%v", err)
	}
	data, err := os.ReadFile(real)
	if err != nil {
		return errResult("%v", err)
	}
	var lines []string
	if strings.HasSuffix(path, ".go") {
		lines = goOutline(data)
	}
	if lines == nil {
		lines = heuristicOutline(data)
	}
	if len(lines) == 0 {
		return ToolResult{Output: "no top-level symbols found in " + path}
	}
	return ToolResult{Output: strings.Join(lines, "\n")}
}

// goOutline lists Go top-level declarations with line numbers, via the parser.
func goOutline(src []byte) []string {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "src.go", src, parser.SkipObjectResolution)
	if err != nil {
		return nil // fall back to the heuristic
	}
	var out []string
	for _, d := range f.Decls {
		switch decl := d.(type) {
		case *ast.FuncDecl:
			recv := ""
			if decl.Recv != nil && len(decl.Recv.List) > 0 {
				recv = "(" + typeString(decl.Recv.List[0].Type) + ") "
			}
			out = append(out, fmt.Sprintf("L%d\tfunc %s%s", fset.Position(decl.Pos()).Line, recv, decl.Name.Name))
		case *ast.GenDecl:
			for _, spec := range decl.Specs {
				switch s := spec.(type) {
				case *ast.TypeSpec:
					out = append(out, fmt.Sprintf("L%d\ttype %s", fset.Position(s.Pos()).Line, s.Name.Name))
				case *ast.ValueSpec:
					for _, n := range s.Names {
						out = append(out, fmt.Sprintf("L%d\t%s %s", fset.Position(n.Pos()).Line, decl.Tok, n.Name))
					}
				}
			}
		}
	}
	return out
}

func typeString(e ast.Expr) string {
	switch t := e.(type) {
	case *ast.StarExpr:
		return "*" + typeString(t.X)
	case *ast.Ident:
		return t.Name
	default:
		return ""
	}
}

// heuristicOutline matches lines that look like a top-level declaration in common
// languages (no leading indentation, a declaration keyword). It is deliberately a
// heuristic for languages without a built-in parser; Go uses the real parser.
var declRe = regexp.MustCompile(`^(export\s+)?(async\s+)?(public\s+|private\s+|protected\s+|static\s+)*(func|function|def|class|struct|interface|type|enum|trait|impl|fn|const|var|let)\b`)

func heuristicOutline(src []byte) []string {
	var out []string
	for i, line := range strings.Split(string(src), "\n") {
		if line == "" || line[0] == ' ' || line[0] == '\t' {
			continue
		}
		if declRe.MatchString(line) {
			out = append(out, fmt.Sprintf("L%d\t%s", i+1, strings.TrimRight(line, "{ ")))
		}
	}
	return out
}

func (e *Executor) grep(args map[string]any) ToolResult {
	query := argString(args, "query")
	if query == "" {
		return errResult("grep_search needs a query")
	}
	re, err := regexp.Compile(query)
	if err != nil {
		return errResult("invalid regex: %v", err)
	}
	root, err := e.WS.Resolve(argStringOr(args, "path", "."))
	if err != nil {
		return errResult("%v", err)
	}
	var matches []string
	capped := false
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || capped {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		if e.Ignore != nil && rel != "." && e.Ignore.Match(rel, d.IsDir()) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil || workspace.IsBinary(data) {
			return nil
		}
		for ln, line := range strings.Split(string(data), "\n") {
			if re.MatchString(line) {
				matches = append(matches, fmt.Sprintf("%s:%d: %s", rel, ln+1, strings.TrimSpace(line)))
				if len(matches) >= grepMatchCap {
					capped = true
					return filepath.SkipAll
				}
			}
		}
		return nil
	})
	if len(matches) == 0 {
		return ToolResult{Output: "no matches for /" + query + "/"}
	}
	out := strings.Join(matches, "\n")
	if capped {
		out += fmt.Sprintf("\n… stopped at %d matches", grepMatchCap)
	}
	return ToolResult{Output: out}
}

func (e *Executor) findByName(args map[string]any) ToolResult {
	pattern := argString(args, "pattern")
	if pattern == "" {
		return errResult("find_by_name needs a pattern")
	}
	root, err := e.WS.Resolve(".")
	if err != nil {
		return errResult("%v", err)
	}
	var found []string
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		if e.Ignore != nil && rel != "." && e.Ignore.Match(rel, d.IsDir()) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		if ok, _ := filepath.Match(pattern, filepath.Base(p)); ok {
			found = append(found, rel)
		}
		return nil
	})
	sort.Strings(found)
	if len(found) == 0 {
		return ToolResult{Output: "no files matching " + pattern}
	}
	return ToolResult{Output: strings.Join(found, "\n")}
}

func (e *Executor) listDir(args map[string]any) ToolResult {
	real, err := e.WS.Resolve(argStringOr(args, "path", "."))
	if err != nil {
		return errResult("%v", err)
	}
	entries, err := os.ReadDir(real)
	if err != nil {
		return errResult("%v", err)
	}
	var out []string
	for _, en := range entries {
		if en.IsDir() {
			out = append(out, en.Name()+"/")
		} else {
			info, _ := en.Info()
			size := int64(0)
			if info != nil {
				size = info.Size()
			}
			out = append(out, fmt.Sprintf("%s\t%d bytes", en.Name(), size))
		}
	}
	sort.Strings(out)
	return ToolResult{Output: strings.Join(out, "\n")}
}

func (e *Executor) applyEdit(args map[string]any) ToolResult {
	path := argString(args, "path")
	rawEdits, _ := args["edits"].([]any)
	if path == "" || len(rawEdits) == 0 {
		return errResult("edit needs a path and a non-empty edits list")
	}
	var edits []edit.Edit
	for _, re := range rawEdits {
		m, _ := re.(map[string]any)
		edits = append(edits, edit.Edit{
			Target:        argString(m, "target"),
			Replacement:   argString(m, "replacement"),
			AllowMultiple: argBool(m, "allow_multiple"),
		})
	}
	res, err := e.Edit.ApplyGated(path, edits)
	if err != nil {
		return errResult("%v", err)
	}
	msg := fmt.Sprintf("edited %s (%d change(s))", path, len(res.Rungs))
	if res.Syntax.NewlyBroken {
		if res.Reverted {
			msg += "\nreverted: " + res.Syntax.Report(path)
		} else {
			msg += "\nwarning: " + res.Syntax.Report(path)
		}
	}
	if !res.Reverted {
		if d := e.diagnose(path); d != "" {
			msg += "\n--- diagnostics ---\n" + d
		}
	}
	return ToolResult{Output: msg, IsError: res.Reverted}
}

func (e *Executor) writeFile(args map[string]any) ToolResult {
	path := argString(args, "path")
	if path == "" {
		return errResult("write_to_file needs a path")
	}
	content := argString(args, "content")
	if err := e.Edit.Write(path, []byte(content)); err != nil {
		return errResult("%v", err)
	}
	msg := fmt.Sprintf("wrote %s (%d bytes)", path, len(content))
	if d := e.diagnose(path); d != "" {
		msg += "\n--- diagnostics ---\n" + d
	}
	return ToolResult{Output: msg}
}

func (e *Executor) runCommand(ctx context.Context, args map[string]any) ToolResult {
	command := argString(args, "command")
	if command == "" {
		return errResult("run_command needs a command")
	}
	// cwd must stay inside the workspace (§9.3): resolve it like any path, and
	// default to the workspace root rather than the process's own cwd.
	dir := e.WS.Root
	if c := argString(args, "cwd"); c != "" {
		resolved, err := e.WS.Resolve(c)
		if err != nil {
			return errResult("cwd %q is outside the workspace: %v", c, err)
		}
		dir = resolved
	}
	opts := shell.Options{Dir: dir}
	if e.Sandbox == sandbox.StateBwrap || e.Sandbox == sandbox.StatePartial {
		state, root, home := e.Sandbox, e.WS.Root, e.Home
		opts.Wrap = func(argv []string) []string {
			wrapped, _, err := sandbox.WrapCommand(state, root, home, sandbox.NetworkPolicy{}, argv)
			if err != nil {
				return argv
			}
			return wrapped
		}
	}
	if argBool(args, "background") {
		ready := shell.ReadySpec{}
		if port := argInt(args, "ready_port"); port > 0 {
			ready.Port = port
		}
		id, err := e.Jobs.Start(command, opts, ready)
		if err != nil {
			return errResult("%v", err)
		}
		return ToolResult{Output: "started background job " + id}
	}
	res := e.Shell.Run(ctx, command, opts)
	out := shell.ShapeOutput(res.Output, 200)
	status := fmt.Sprintf("exit %d", res.ExitCode)
	if res.TimedOut {
		status = "timed out"
	}
	return ToolResult{Output: fmt.Sprintf("%s\n--- output ---\n%s", status, out), IsError: res.ExitCode != 0 || res.TimedOut}
}

func (e *Executor) commandStatus(args map[string]any) ToolResult {
	id := argString(args, "job_id")
	if id == "" {
		return errResult("command_status needs a job_id")
	}
	st, err := e.Jobs.Status(id, argFloat(args, "wait_seconds"))
	if err != nil {
		return errResult("%v", err)
	}
	state := "running"
	if !st.Running {
		state = fmt.Sprintf("exited %d", st.ExitCode)
	}
	ready := ""
	if st.Ready {
		ready = " (ready)"
	}
	return ToolResult{Output: fmt.Sprintf("%s%s\n--- new output ---\n%s", state, ready, shell.ShapeOutput(st.Output, 200))}
}

func (e *Executor) updatePlan(args map[string]any) ToolResult {
	rawItems, _ := args["items"].([]any)
	if len(rawItems) == 0 {
		return errResult("update_plan needs items")
	}
	np := &plan.Plan{}
	for _, ri := range rawItems {
		m, _ := ri.(map[string]any)
		id := argString(m, "id")
		if id == "" {
			continue
		}
		if err := np.Add(id, argString(m, "text")); err != nil {
			return errResult("%v", err)
		}
		if s := argString(m, "status"); s != "" && plan.ValidStatus(plan.Status(s)) {
			_ = np.SetStatus(id, plan.Status(s))
		}
	}
	*e.Plan = *np
	return ToolResult{Output: fmt.Sprintf("plan updated: %d item(s), %d done", len(rawItems), e.Plan.Count(plan.Done))}
}

func (e *Executor) updateTopic(args map[string]any) ToolResult {
	title := argString(args, "title")
	if title == "" {
		return errResult("update_topic needs a title")
	}
	if e.OnTopic != nil {
		e.OnTopic(title, argString(args, "summary"))
	}
	return ToolResult{Output: "topic: " + title}
}

// toolSearch searches the deferred MCP tool index by intent (EXT-3). It scores
// each tool by how many of the query's words appear in its name or description,
// and returns the best matches with their input schemas so the model can call one
// with mcp_invoke. It is only useful when MCP tools are deferred; with none
// deferred it says so rather than returning nothing silently.
func (e *Executor) toolSearch(args map[string]any) ToolResult {
	query := argString(args, "query")
	if query == "" {
		return errResult("tool_search needs a query")
	}
	if len(e.MCPDeferred) == 0 {
		return ToolResult{Output: "no MCP tools are deferred; the tools you need are already in your declared tools"}
	}
	terms := strings.Fields(strings.ToLower(query))
	type scored struct {
		doc   MCPToolDoc
		score int
	}
	var hits []scored
	for _, d := range e.MCPDeferred {
		hay := strings.ToLower(d.Name + " " + d.Description)
		s := 0
		for _, t := range terms {
			if strings.Contains(hay, t) {
				s++
			}
		}
		if s > 0 {
			hits = append(hits, scored{d, s})
		}
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].score > hits[j].score })
	if len(hits) == 0 {
		return ToolResult{Output: fmt.Sprintf("no MCP tool matched %q; try different words", query)}
	}
	const max = 8
	if len(hits) > max {
		hits = hits[:max]
	}
	type outTool struct {
		Name        string       `json:"name"`
		Description string       `json:"description"`
		Schema      tools.Schema `json:"input_schema"`
	}
	var out []outTool
	for _, h := range hits {
		out = append(out, outTool{h.doc.Name, h.doc.Description, h.doc.Schema})
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	return ToolResult{Output: "Call one of these with mcp_invoke:\n" + string(b)}
}

// mcpInvoke calls an MCP tool by its exact name (EXT-3), the second step after
// tool_search. The dispatch map holds every server tool whether or not it was
// declared, so a deferred tool is callable here without being in the model's
// declared set.
func (e *Executor) mcpInvoke(ctx context.Context, args map[string]any) ToolResult {
	name := argString(args, "name")
	if name == "" {
		return errResult("mcp_invoke needs the tool name")
	}
	route, ok := e.MCP[name]
	if !ok {
		return errResult("no MCP tool named %q (use tool_search to find the exact name)", name)
	}
	var toolArgs map[string]any
	if a, ok := args["arguments"].(map[string]any); ok {
		toolArgs = a
	}
	out, isErr, err := route.Call(ctx, toolArgs)
	if err != nil {
		return errResult("mcp call %s: %v", name, err)
	}
	return ToolResult{Output: out, IsError: isErr}
}

// CoreToolNames is the set of tools the executor handles (everything in the core
// registry except delegate, which the loop driver owns).
func CoreToolNames() []string {
	var names []string
	for _, t := range tools.Core().All() {
		if t.Name != "delegate" {
			names = append(names, t.Name)
		}
	}
	return names
}

func errResult(format string, a ...any) ToolResult {
	return ToolResult{Output: fmt.Sprintf(format, a...), IsError: true}
}

func argString(m map[string]any, k string) string {
	if m == nil {
		return ""
	}
	s, _ := m[k].(string)
	return s
}
func argStringOr(m map[string]any, k, def string) string {
	if s := argString(m, k); s != "" {
		return s
	}
	return def
}
func argBool(m map[string]any, k string) bool {
	if m == nil {
		return false
	}
	b, _ := m[k].(bool)
	return b
}
func argInt(m map[string]any, k string) int {
	return int(argFloat(m, k))
}
func argFloat(m map[string]any, k string) float64 {
	if m == nil {
		return 0
	}
	switch v := m[k].(type) {
	case float64:
		return v
	case int:
		return float64(v)
	}
	return 0
}
