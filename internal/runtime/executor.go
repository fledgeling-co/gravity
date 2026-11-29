// Package runtime assembles the tested components into a running agent (PRD §5.2,
// §7): the tool executor here maps a model-issued tool call to its implementation,
// and loop.go drives a turn. The components (model transport, edit engine, shell,
// workspace, plan, session) are built and tested on their own; this package is the
// wiring the PRD calls "the runtime" that the loop logic consults.
package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
	"path/filepath"
	"regexp"
	goruntime "runtime"
	"sort"
	"strings"
	"time"

	"github.com/fledgeling-co/gravity/internal/codemode"
	gctx "github.com/fledgeling-co/gravity/internal/ctx"
	"github.com/fledgeling-co/gravity/internal/edit"
	"github.com/fledgeling-co/gravity/internal/errs"
	"github.com/fledgeling-co/gravity/internal/memory"
	"github.com/fledgeling-co/gravity/internal/model"
	"github.com/fledgeling-co/gravity/internal/plan"
	"github.com/fledgeling-co/gravity/internal/redact"
	"github.com/fledgeling-co/gravity/internal/sandbox"
	"github.com/fledgeling-co/gravity/internal/shell"
	"github.com/fledgeling-co/gravity/internal/tools"
	"github.com/fledgeling-co/gravity/internal/workspace"
)

// ToolResult is what a tool call produced, fed back to the model as a
// FunctionResponse and recorded as an observation (LOOP-2).
type ToolResult struct {
	Output  string
	IsError bool
	// Artifact is where the full output was saved when it overflowed the cap
	// (TOOL-4); "" when it fit.
	Artifact string
}

// Executor runs a model-issued tool call against the real subsystems. It owns no
// loop state; the loop driver calls Execute and records the result. The
// `delegate` tool is handled by the loop driver, which can build subagents, not
// here.
type Executor struct {
	WS      *workspace.Workspace
	MultiWS *workspace.MultiWorkspace // optional multi-dir roots (`--add-dir` / `/add-dir`, WS-7)
	Edit    *edit.Engine
	Shell   *shell.Runner
	Jobs    *shell.JobManager
	Plan    *plan.Plan
	Ignore  *workspace.Ignorer
	// OnTopic receives update_topic calls (PROMPT-7); nil ignores them.
	OnTopic func(title, summary string)
	// Sandbox is the OS sandbox every command runs under (SBX-1); the zero value
	// (StateNone) runs unwrapped, which only an explicit --no-sandbox should pick.
	Sandbox sandbox.State
	// CommandRefusal, when set, refuses every model command with it: no boundary
	// is available and none was explicitly waived (SBX-5, fail closed).
	CommandRefusal error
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
	// (AGENT-2, CLI-9): a subagent or `--allowed-tools` run gets only its subset.
	// nil means every non-disallowed tool is allowed.
	AllowedTools map[string]bool
	// DisallowedTools, when non-nil, blocks named tools from executing even if
	// AllowedTools is nil (`--disallowed-tools`, CLI-9).
	DisallowedTools map[string]bool
	// LSP is the configured language servers (EDIT-8); after a successful edit the
	// file is diagnosed with the matching server and the findings are appended to
	// the tool result. Empty means no diagnostics (when LSPPool is nil).
	LSP []edit.LSPServer
	// LSPPool is the lazy sandboxed multi-language LSP pool (EDIT-11, EDIT-12).
	// When non-nil, diagnose() and lsp_query execute through it without spawning
	// any language server at startup (PERF-3).
	LSPPool *edit.LSPPool
	// Memory backs the persistent `save_memory` and `recall_memory` tools (MEM-1).
	Memory *memory.Store
	// CodeMode backs the opt-in `code_mode_exec` sandboxed batch scripting tool
	// (`codemode.enabled=true`, EXT-14a). Strictly nil when disabled.
	CodeMode *codemode.Runner
	// CollapsePassingTests enables smart passing-test output collapsing on exit 0
	// (`test_output.collapse_passing`, CTX-12).
	CollapsePassingTests bool
	// Redactor scrubs every tool output of secret values before the model, the
	// session log or the screen sees it — the one redaction path of WS-6 (SEC-2).
	// nil skips it.
	Redactor *redact.Redactor
	// Rescan refreshes the redactor's secret values after a call that can change a
	// file (an edit, a write, a command, a background command's output), before
	// that call's output is redacted; nil skips it.
	Rescan func()
	// ArtifactDir receives a tool output past the 32 KB cap in full (TOOL-4); ""
	// uses a gravity-artifacts directory under the OS temp dir.
	ArtifactDir string
	// Network is the sandboxed commands' allowlist and its proxy (SBX-4); the
	// zero value is no network.
	Network sandbox.NetworkPolicy
	// GemAPIKey, GemAPIBin and SessionDir back agent-callable Gemini API tools
	// when tools.gemini_api=true (GAPI-1/2/5).
	GemAPIKey  string
	GemAPIBin  string
	SessionDir string
}

// Close shuts down any background shell jobs and pooled language server
// children held by the executor.
func (e *Executor) Close() error {
	if e == nil {
		return nil
	}
	var errsOut []error
	if e.Jobs != nil {
		if err := e.Jobs.Close(); err != nil {
			errsOut = append(errsOut, err)
		}
	}
	if e.LSPPool != nil {
		if err := e.LSPPool.Close(); err != nil {
			errsOut = append(errsOut, err)
		}
	}
	return errors.Join(errsOut...)
}

// resolvePath resolves a model-supplied path against the authorized roots (WS-5,
// WS-7) and refuses any target inside an SBX-3 credential location. The
// single-root Workspace does not apply the credential read-deny itself, so a
// run started in $HOME (or an ancestor) without --add-dir would otherwise expose
// ~/.ssh, ~/.aws or shell history to every file tool.
func (e *Executor) resolvePath(path string) (string, error) {
	var (
		real string
		err  error
	)
	switch {
	case e.MultiWS != nil:
		real, err = e.MultiWS.Resolve(path)
	case e.WS != nil:
		real, err = e.WS.Resolve(path)
	default:
		return "", errs.New(errs.ReasonPathOutsideWorkspace, "workspace is not initialized", map[string]string{"path": path})
	}
	if err != nil {
		return "", err
	}
	if e.readDenied(real) {
		return "", errs.New(errs.ReasonPathOutsideWorkspace,
			"path targets a protected credential location (SBX-3)",
			map[string]string{"path": path, "resolved": real})
	}
	return real, nil
}

// readDenied reports whether a symlink-resolved absolute path is an SBX-3
// credential location under the executor's configured home (or its symlink
// canonicalization, e.g. /var -> /private/var on macOS), the process user's
// real home, or the static system-wide entries.
func (e *Executor) readDenied(real string) bool {
	checkHome := func(h string) bool {
		if h == "" {
			return false
		}
		if sandbox.ReadDenied(real, h) {
			return true
		}
		if rh, err := filepath.EvalSymlinks(h); err == nil && rh != "" && rh != h {
			if sandbox.ReadDenied(real, rh) {
				return true
			}
		}
		return false
	}
	if checkHome(e.Home) {
		return true
	}
	if uh, err := os.UserHomeDir(); err == nil && uh != e.Home {
		if checkHome(uh) {
			return true
		}
	}
	return sandbox.ReadDenied(real, "")
}

func (e *Executor) viewPath(path string) (workspace.FileView, error) {
	// Resolve first so the SBX-3 read-deny applies before any byte is read.
	if _, err := e.resolvePath(path); err != nil {
		return workspace.FileView{}, err
	}
	if e.MultiWS != nil {
		return e.MultiWS.View(path)
	}
	return e.WS.View(path)
}

// maxReadBytes is the whole-file read ceiling every in-process reader honours
// (WS-3), so a multi-GB artifact cannot drive an unbounded allocation.
func (e *Executor) maxReadBytes() int64 {
	if e.MultiWS != nil && e.MultiWS.MaxFileBytes > 0 {
		return e.MultiWS.MaxFileBytes
	}
	if e.WS != nil {
		return e.WS.Max()
	}
	return workspace.DefaultMaxFileBytes
}

// readRegularBounded reads a resolved path only when it is a regular file no
// larger than the read ceiling: a FIFO or device would block the tool goroutine
// and an over-ceiling file would exhaust memory (WS-3).
func (e *Executor) readRegularBounded(real string) ([]byte, error) {
	return readRegularBoundedLimit(real, e.maxReadBytes())
}

func readRegularBoundedLimit(real string, limit int64) ([]byte, error) {
	f, fi, err := openRegularFile(real)
	if err != nil {
		return nil, err
	}
	if f == nil {
		return nil, errs.New(errs.ReasonFileTooLarge, "not a regular file", map[string]string{"path": real})
	}
	defer f.Close()
	if fi.Size() > limit {
		return nil, errs.New(errs.ReasonFileTooLarge,
			fmt.Sprintf("file is %d bytes, over the %d-byte read ceiling", fi.Size(), limit),
			map[string]string{"path": real})
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit { // the file grew past the ceiling while being read
		return nil, errs.New(errs.ReasonFileTooLarge,
			fmt.Sprintf("file grew past the %d-byte read ceiling", limit),
			map[string]string{"path": real})
	}
	return data, nil
}

func (e *Executor) extraDirs() []string {
	if e.MultiWS == nil || len(e.MultiWS.ExtraRoots) == 0 {
		return nil
	}
	return e.MultiWS.ExtraRoots
}

// SetSandbox records the sandbox decision (SBX-5): the boundary commands run
// under, and the refusal that stops them when there is none.
func (e *Executor) SetSandbox(state sandbox.State, refusal *errs.Error) {
	e.Sandbox = state
	e.CommandRefusal = nil
	if refusal != nil { // a nil *errs.Error must not become a non-nil error
		e.CommandRefusal = refusal
	}
}

// Execute runs a tool call, then applies the two rules every output obeys: the
// one redaction path (WS-6, SEC-2) and the output cap (TOOL-4).
func (e *Executor) Execute(ctx context.Context, call model.FunctionCall) ToolResult {
	// agy tool-name translation happens in the loop before gating (AUTH-2), so by
	// here the call already carries gravity's canonical name and argument keys.
	res := e.execute(ctx, call)
	if e.Rescan != nil {
		switch call.Name {
		case "edit", "write_to_file", "run_command", "command_status", codemode.ToolName:
			e.Rescan()
		}
	}
	if e.Redactor != nil {
		res.Output = e.Redactor.Redact(res.Output)
	}
	return e.capResult(call.Name, res)
}

// capResult caps an output at 32 KB (TOOL-4): over the cap the full output goes
// to an artifact file and the model receives the head, the tail, the total size
// and the path.
func (e *Executor) capResult(tool string, res ToolResult) ToolResult {
	c := tools.CapOutput(res.Output, tools.DefaultOutputCap)
	if !c.Overflowed {
		return res
	}
	dir := e.ArtifactDir
	if dir == "" {
		dir = filepath.Join(os.TempDir(), "gravity-artifacts")
	}
	if err := os.MkdirAll(dir, 0o700); err == nil {
		// a unique file per call: concurrent reads (LOOP-2) may overflow together
		if f, err := os.CreateTemp(dir, tool+"-*.txt"); err == nil {
			_, werr := f.WriteString(res.Output)
			cerr := f.Close()
			if werr == nil && cerr == nil {
				res.Output = c.Shown + fmt.Sprintf("\n(full output, %d bytes: %s)", c.TotalBytes, f.Name())
				res.Artifact = f.Name()
				return res
			}
		}
	}
	res.Output = c.Shown
	return res
}

// diagnose runs the configured LSP for path's language over the file's current
// contents and returns the rendered, capped diagnostics (EDIT-8, EDIT-11), or
// "" when no server serves the language, none is configured, or the server
// reports nothing.
func (e *Executor) diagnose(ctx context.Context, path string) string {
	if (e.LSPPool == nil && len(e.LSP) == 0) || e.CommandRefusal != nil {
		return ""
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil { // the turn was cancelled: do not start a language server
		return ""
	}
	abs, err := e.resolvePath(path)
	if err != nil {
		return ""
	}
	data, err := e.readRegularBounded(abs)
	if err != nil {
		return ""
	}
	var ds []edit.LSPDiagnostic
	if e.LSPPool != nil {
		ds, err = e.LSPPool.DiagnoseFile(ctx, abs, string(data), 10*time.Second)
		if err != nil || len(ds) == 0 {
			return ""
		}
	} else {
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
		run := *srv
		run.Dir = e.WS.Root
		if e.Sandbox == sandbox.StateBwrap || e.Sandbox == sandbox.StatePartial {
			state, root, home := e.Sandbox, e.WS.Root, e.Home
			run.Wrap = func(argv []string) ([]string, error) {
				wrapped, inProc, werr := sandbox.WrapCommand(state, root, home, sandbox.NetworkPolicy{}, argv)
				if werr != nil {
					return nil, werr
				}
				if inProc {
					return nil, fmt.Errorf("in-process Landlock sandbox (StatePartial) is not implemented on this build; refusing to run unwrapped (SBX-5)")
				}
				return wrapped, nil
			}
		}
		ds, err = run.Diagnose(ctx, "file://"+abs, string(data), 10*time.Second)
		if err != nil || len(ds) == 0 {
			return ""
		}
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

// execute dispatches a tool call to its implementation (§9). An unknown tool is
// an error result, not a panic, so a hallucinated tool name ends the call
// cleanly.
func (e *Executor) execute(ctx context.Context, call model.FunctionCall) ToolResult {
	if e.DisallowedTools != nil && e.DisallowedTools[call.Name] {
		return errResult("tool %q is disallowed for this run", call.Name)
	}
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
		return e.applyEdit(ctx, call.Args)
	case "write_to_file":
		return e.writeFile(ctx, call.Args)
	case "run_command":
		if e.CommandRefusal != nil {
			return errResult("%v", e.CommandRefusal)
		}
		return e.runCommand(ctx, call.Args)
	case "command_status":
		return e.commandStatus(ctx, call.Args)
	case "update_plan":
		return e.updatePlan(call.Args)
	case "update_topic":
		return e.updateTopic(call.Args)
	case "lsp_query":
		return e.lspQuery(ctx, call.Args)
	case "save_memory":
		return e.saveMemory(call.Args)
	case "recall_memory":
		return e.recallMemory(call.Args)
	case codemode.ToolName:
		return e.runCodeMode(ctx, call.Args)
	case "tool_search":
		return e.toolSearch(call.Args)
	case "mcp_invoke":
		return e.mcpInvoke(ctx, call.Args)
	case "gemini_research", "gemini_generate", "gemini_analyze", "gemini_image", "gemini_files",
		"gemini_tts", "gemini_music", "gemini_video", "gemini_transcribe":
		return e.runGemAPITool(ctx, call.Name, call.Args)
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

func (e *Executor) lspQuery(ctx context.Context, args map[string]any) ToolResult {
	if e.CommandRefusal != nil {
		return errResult("%v", e.CommandRefusal)
	}
	if e.LSPPool == nil {
		return errResult("%v", errs.New(errs.ReasonLSPUnavailable, "LSP is disabled or no language server pool is configured", nil))
	}
	req := edit.LSPQueryRequest{
		Action: edit.LSPAction(strings.TrimSpace(argString(args, "action"))),
		Path:   strings.TrimSpace(argString(args, "path")),
		Line:   argInt(args, "line"),
		Col:    argInt(args, "col"),
	}
	res, err := edit.Query(ctx, e.LSPPool, req)
	if err != nil {
		return errResult("%v", err)
	}
	return ToolResult{Output: res.Text}
}

func (e *Executor) saveMemory(args map[string]any) ToolResult {
	if e.Memory == nil {
		return errResult("persistent memory is disabled for this run")
	}
	out, err := e.Memory.ExecuteSaveTool(args)
	if err != nil {
		return errResult("%v", err)
	}
	return ToolResult{Output: out}
}

func (e *Executor) recallMemory(args map[string]any) ToolResult {
	if e.Memory == nil {
		return errResult("persistent memory is disabled for this run")
	}
	out, err := e.Memory.ExecuteRecallTool(args)
	if err != nil {
		return errResult("%v", err)
	}
	return ToolResult{Output: out}
}

func (e *Executor) runCodeMode(ctx context.Context, args map[string]any) ToolResult {
	if e.CommandRefusal != nil {
		return errResult("%v", e.CommandRefusal)
	}
	if e.CodeMode == nil {
		return errResult("%v", errs.New(errs.ReasonPolicyApprovalRequired,
			"code_mode_exec is disabled; set codemode.enabled=true in user config to opt in", nil))
	}
	raw, err := json.Marshal(args)
	if err != nil {
		return errResult("invalid code_mode_exec arguments: %v", err)
	}
	var req codemode.ExecRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return errResult("decode code_mode_exec arguments: %v", err)
	}
	res, runErr := e.CodeMode.Run(ctx, req)
	if runErr != nil {
		return errResult("%v", runErr)
	}
	out := res.Output
	if res.Mode == "pipeline" && len(res.Steps) > 0 {
		if b, merr := json.MarshalIndent(res, "", "  "); merr == nil {
			out = string(b)
		}
	}
	return ToolResult{
		Output:   out,
		IsError:  res.ExitCode != 0 || res.TimedOut,
		Artifact: res.Artifact,
	}
}

func (e *Executor) viewFile(args map[string]any) ToolResult {
	path := argString(args, "path")
	if path == "" {
		return errResult("view_file needs a path")
	}
	v, err := e.viewPath(path)
	if err != nil {
		return errResult("%v", err)
	}
	if v.Binary {
		// WS-4: UTF-16 text carries NUL bytes and looks binary; read it as text.
		if real, rerr := e.resolvePath(path); rerr == nil {
			if raw, derr := os.ReadFile(real); derr == nil {
				if enc := workspace.DetectEncoding(raw); enc == workspace.EncUTF16LE || enc == workspace.EncUTF16BE {
					text, _, _ := workspace.Normalize(raw)
					if e.Edit != nil {
						e.Edit.NoteRead(path, raw)
					}
					if secret, _, label := e.secretMeta(path); secret {
						text = workspace.RedactSecretFile(label, text)
					}
					return ToolResult{Output: text}
				}
			}
		}
		return ToolResult{Output: fmt.Sprintf("%s is a binary file (%d bytes)", v.Path, v.Size)}
	}
	secret, _, secretLabel := e.secretMeta(path)
	if v.Truncated {
		head, tail := v.Head, v.Tail
		if secret {
			head, tail = workspace.RedactSecretFile(secretLabel, head), workspace.RedactSecretFile(secretLabel, tail)
		}
		return ToolResult{Output: fmt.Sprintf("%s (%d lines, %s)\n--- head ---\n%s\n--- tail ---\n%s",
			v.Path, v.Lines, v.Note, head, tail)}
	}
	// Record the read in the edit engine's tracker so a later edit of this file is
	// allowed (EDIT-1) and a change on disk since is caught (EDIT-2). Only a whole
	// text file is recorded; a truncated or binary one cannot be edited anyway.
	if e.Edit != nil {
		if real, rerr := e.resolvePath(path); rerr == nil {
			if data, derr := os.ReadFile(real); derr == nil {
				e.Edit.NoteRead(path, data)
			}
		}
	}
	// WS-4: show the decoded text with LF line endings; an edit restores the
	// file's own encoding and line ending.
	text, _, _ := workspace.Normalize([]byte(v.Content))
	if secret { // WS-6: keys and structure, never the values
		text = workspace.RedactSecretFile(secretLabel, text)
	}
	return ToolResult{Output: text}
}

func (e *Executor) outline(args map[string]any) ToolResult {
	path := argString(args, "path")
	if path == "" {
		return errResult("view_file_outline needs a path")
	}
	real, err := e.resolvePath(path)
	if err != nil {
		return errResult("%v", err)
	}
	secret, isRawKey, label := e.secretMeta(path)
	if isRawKey { // WS-6: raw key material has no outline worth leaking
		return errResult("%s is raw key material and cannot be outlined (WS-6)", path)
	}
	data, err := e.readRegularBounded(real)
	if err != nil {
		return errResult("%v", err)
	}
	if workspace.IsBinary(data) {
		return ToolResult{Output: fmt.Sprintf("%s is a binary file (%d bytes); no outline", path, len(data))}
	}
	if secret {
		// WS-6: outline the redacted text so a declaration line in a secret file
		// (`export API_SECRET=...`, `const SECRET = ...`) never carries its value.
		text, _, _ := workspace.Normalize(data)
		data = []byte(workspace.RedactSecretFile(label, text))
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
	root, err := e.resolvePath(argStringOr(args, "path", "."))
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
		// Resolve symlinks on every candidate file so a benignly named symlink
		// cannot pull external or credential files (SBX-3, WS-5) into grep output.
		real, rerr := e.resolvePath(p)
		if rerr != nil || sandbox.ReadDenied(real, e.Home) {
			return nil
		}
		// Regular files under the read ceiling only (WS-3): a FIFO would block and
		// a multi-GB artifact would exhaust memory.
		data, err := e.readRegularBounded(real)
		if err != nil || workspace.IsBinary(data) {
			return nil
		}
		secret := workspace.IsSecretFile(d.Name()) || workspace.IsSecretFile(filepath.Base(real))
		for ln, line := range strings.Split(string(data), "\n") {
			if secret {
				line = workspace.RedactSecretFileContent(line) // WS-6: grep sees no values either
			}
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
	if _, err := filepath.Match(pattern, ""); err != nil {
		return errResult("invalid pattern %q: %v", pattern, err)
	}
	// Search every authorized root (WS-7): the primary workspace, then each
	// --add-dir companion. Primary hits are workspace-relative; companion hits are
	// absolute so the model can address them with the other file tools.
	roots := []string{}
	if e.MultiWS != nil {
		roots = e.MultiWS.Roots()
	} else if e.WS != nil {
		roots = []string{e.WS.Root}
	}
	var found []string
	for i, r := range roots {
		root, err := e.resolvePath(r)
		if err != nil {
			continue
		}
		primary := i == 0
		_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			rel, _ := filepath.Rel(root, p)
			if e.Ignore != nil && rel != "." && primary && e.Ignore.Match(rel, d.IsDir()) {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if d.IsDir() {
				return nil
			}
			if _, rerr := e.resolvePath(p); rerr != nil { // WS-5 + SBX-3 on every candidate
				return nil
			}
			if ok, _ := filepath.Match(pattern, filepath.Base(p)); ok {
				if primary {
					found = append(found, rel)
				} else {
					found = append(found, p)
				}
			}
			return nil
		})
	}
	sort.Strings(found)
	if len(found) == 0 {
		return ToolResult{Output: "no files matching " + pattern}
	}
	return ToolResult{Output: strings.Join(found, "\n")}
}

func (e *Executor) listDir(args map[string]any) ToolResult {
	real, err := e.resolvePath(argStringOr(args, "path", "."))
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

// secretMeta inspects both the requested path and its symlink-resolved target
// so a benign-looking symlink pointing at .env or id_rsa receives the same
// WS-6 redaction and raw-key refusal as the target itself.
func (e *Executor) secretMeta(path string) (isSecret, isRawKey bool, label string) {
	reqBase := filepath.Base(path)
	label = reqBase
	isRawKey = workspace.RawKeyFile(reqBase)
	isSecret = workspace.IsSecretFile(reqBase)
	if e.MultiWS != nil || e.WS != nil {
		if abs, err := e.resolvePath(path); err == nil {
			realBase := filepath.Base(abs)
			if workspace.RawKeyFile(realBase) {
				isRawKey = true
				isSecret = true
				label = realBase
			} else if workspace.IsSecretFile(realBase) {
				isSecret = true
				if !workspace.IsSecretFile(reqBase) {
					label = realBase
				}
			}
		}
	}
	return isSecret, isRawKey, label
}

// writeGuard refuses a write the sandbox would refuse (SBX-2): git config and
// hooks, and Gravity's own policy, settings and MCP files stay read-only to the
// agent even inside the workspace. The edit tools write in-process, outside the
// OS sandbox, so they check the same list.
func (e *Executor) writeGuard(path string) (ToolResult, bool) {
	abs, err := e.resolvePath(path)
	if err != nil {
		return errResult("%v", err), false
	}
	if sandbox.WriteDenied(path) || sandbox.WriteDenied(abs) {
		return errResult("writing %s is always denied: git config and hooks, and Gravity's own policy and settings, are read-only to the agent (SBX-2)", path), false
	}
	return ToolResult{}, true
}

// secretPatch makes an edit to a secret file value-preserving (WS-6): the edits
// apply to the redacted text the agent saw, and placeholders are rehydrated from
// the file on disk, so a placeholder is never written over a real value.
func (e *Executor) secretPatch(path string, change func(redacted string) (string, error)) ToolResult {
	_, isRawKey, label := e.secretMeta(path)
	if isRawKey {
		return errResult("%s is raw key material and cannot be edited (WS-6)", path)
	}
	abs, err := e.resolvePath(path)
	if err != nil {
		return errResult("%v", err)
	}
	raw, err := os.ReadFile(abs)
	if err != nil && !os.IsNotExist(err) {
		return errResult("%v", err)
	}
	real, _, _ := workspace.Normalize(raw)
	next, err := change(workspace.RedactSecretFile(label, real))
	if err != nil {
		return errResult("%v", err)
	}
	if err := e.Edit.Write(path, []byte(workspace.Rehydrate(next, real))); err != nil {
		return errResult("%v", err)
	}
	return ToolResult{Output: fmt.Sprintf("edited %s (a secret file: values were patched by key; none were shown)", path)}
}

func (e *Executor) applyEdit(ctx context.Context, args map[string]any) ToolResult {
	path := argString(args, "path")
	rawEdits, _ := args["edits"].([]any)
	if path == "" || len(rawEdits) == 0 {
		return errResult("edit needs a path and a non-empty edits list")
	}
	if res, ok := e.writeGuard(path); !ok {
		return res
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
	if secret, _, _ := e.secretMeta(path); secret {
		return e.secretPatch(path, func(redacted string) (string, error) {
			next, _, err := edit.ApplyEditsRepair(redacted, edits)
			return next, err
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
		if d := e.diagnose(ctx, path); d != "" {
			msg += "\n--- diagnostics ---\n" + d
		}
	}
	return ToolResult{Output: msg, IsError: res.Reverted}
}

func (e *Executor) writeFile(ctx context.Context, args map[string]any) ToolResult {
	path := argString(args, "path")
	if path == "" {
		return errResult("write_to_file needs a path")
	}
	if res, ok := e.writeGuard(path); !ok {
		return res
	}
	content := argString(args, "content")
	if secret, _, _ := e.secretMeta(path); secret {
		return e.secretPatch(path, func(string) (string, error) { return content, nil })
	}
	if err := e.Edit.Write(path, []byte(content)); err != nil {
		return errResult("%v", err)
	}
	msg := fmt.Sprintf("wrote %s (%d bytes)", path, len(content))
	if d := e.diagnose(ctx, path); d != "" {
		msg += "\n--- diagnostics ---\n" + d
	}
	return ToolResult{Output: msg}
}

func (e *Executor) runCommand(ctx context.Context, args map[string]any) ToolResult {
	command := argString(args, "command")
	if command == "" {
		return errResult("run_command needs a command")
	}
	// cwd must stay inside an authorized workspace root (§9.3, WS-7): resolve it
	// like any path, and default to the primary workspace root.
	dir := e.WS.Root
	if c := argString(args, "cwd"); c != "" {
		resolved, err := e.resolvePath(c)
		if err != nil {
			return errResult("cwd %q is outside the workspace: %v", c, err)
		}
		dir = resolved
	}
	opts := shell.Options{Dir: dir}
	if e.Sandbox == sandbox.StateBwrap || e.Sandbox == sandbox.StatePartial {
		state, root, extras, home, network := e.Sandbox, e.WS.Root, append([]string(nil), e.extraDirs()...), e.Home, e.Network
		opts.Env = append(opts.Env, network.ProxyEnv()...) // SBX-4: clients go through the allowlist proxy
		// Keep build/tool caches inside the writable temp boundary so language
		// toolchains (e.g. `go test`) succeed on turn 1 under read-only $HOME.
		cacheBase := filepath.Join(os.TempDir(), "gravity-sandbox-cache")
		if goruntime.GOOS == "linux" {
			cacheBase = "/tmp/gravity-sandbox-cache"
		}
		opts.Env = append(opts.Env,
			"GOCACHE="+filepath.Join(cacheBase, "go-build"),
			"XDG_CACHE_HOME="+cacheBase,
		)
		opts.Wrap = func(argv []string) ([]string, error) {
			var (
				wrapped []string
				inProc  bool
				err     error
			)
			if len(extras) > 0 {
				wrapped, inProc, err = sandbox.WrapCommandWithExtraDirs(state, root, extras, home, network, argv)
			} else {
				wrapped, inProc, err = sandbox.WrapCommand(state, root, home, network, argv)
			}
			if err != nil {
				return nil, err
			}
			if inProc {
				return nil, fmt.Errorf("in-process Landlock sandbox (StatePartial) is not implemented on this build; refusing to run unwrapped (SBX-5)")
			}
			return wrapped, nil // never run unwrapped when the sandbox cannot be applied (SBX-5)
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
	// CTX-12: collapse verbose passing test output on exit 0 while saving full
	// redacted log to an artifact and preserving warnings/stderr verbatim.
	if e.CollapsePassingTests && res.ExitCode == 0 && !res.TimedOut {
		if _, ok := gctx.CollapsePassingTestOutput(command, res.ExitCode, res.Output, "", ""); ok {
			artPath := e.saveCommandArtifact(res.Output)
			if collapsed, ok2 := gctx.CollapsePassingTestOutput(command, res.ExitCode, res.Output, "", artPath); ok2 {
				return ToolResult{
					Output:   fmt.Sprintf("exit 0\n--- output ---\n%s", collapsed),
					Artifact: artPath,
				}
			}
		}
	}
	out := shell.ShapeOutput(res.Output, 200)
	status := fmt.Sprintf("exit %d", res.ExitCode)
	if res.TimedOut {
		status = "timed out"
	}
	return ToolResult{Output: fmt.Sprintf("%s\n--- output ---\n%s", status, out), IsError: res.ExitCode != 0 || res.TimedOut}
}

func (e *Executor) saveCommandArtifact(raw string) string {
	// The command may have created or rotated a workspace secret: refresh the
	// redactor's literals before redacting what is persisted to disk (WS-6).
	if e.Rescan != nil {
		e.Rescan()
	}
	text := raw
	if e.Redactor != nil {
		text = e.Redactor.Redact(text)
	}
	dir := e.ArtifactDir
	if dir == "" {
		dir = filepath.Join(os.TempDir(), "gravity-artifacts")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return ""
	}
	f, err := os.CreateTemp(dir, "run_command-*.txt")
	if err != nil {
		return ""
	}
	_, werr := f.WriteString(text)
	cerr := f.Close()
	if werr != nil || cerr != nil {
		_ = os.Remove(f.Name())
		return ""
	}
	return f.Name()
}

func (e *Executor) commandStatus(ctx context.Context, args map[string]any) ToolResult {
	id := argString(args, "job_id")
	if id == "" {
		return errResult("command_status needs a job_id")
	}
	if e.Jobs == nil {
		return errResult("background jobs are not initialized")
	}
	st, err := e.Jobs.Status(ctx, id, argFloat(args, "wait_seconds"))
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
	for i, ri := range rawItems {
		m, _ := ri.(map[string]any)
		id := argString(m, "id")
		if id == "" || argString(m, "text") == "" {
			// A malformed item is the model's to fix; dropping it would report a plan
			// it did not get.
			return errResult("update_plan item %d needs an id and a text", i+1)
		}
		if err := np.Add(id, argString(m, "text")); err != nil {
			return errResult("%v", err)
		}
		if s := argString(m, "status"); s != "" && plan.ValidStatus(plan.Status(s)) {
			_ = np.SetStatus(id, plan.Status(s))
		}
	}
	if err := e.Plan.Replace(np.Snapshot()); err != nil {
		return errResult("update_plan: %v", err)
	}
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
	// CLI-9: the allow/deny filters name the target tool, not the mcp_invoke
	// wrapper, so a --disallowed-tools entry cannot be bypassed via deferred
	// dispatch, and an allowlisted run reaches only targets it names explicitly.
	if e.DisallowedTools != nil && e.DisallowedTools[name] {
		return errResult("tool %q is disallowed for this run", name)
	}
	if e.AllowedTools != nil && !e.AllowedTools[name] {
		return errResult("tool %q is not in this run's allowed tools; add it to --allowed-tools to call it via mcp_invoke", name)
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
