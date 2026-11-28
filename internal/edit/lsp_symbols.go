package edit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/fledgeling-co/gravity/internal/errs"
	"github.com/fledgeling-co/gravity/internal/redact"
	"github.com/fledgeling-co/gravity/internal/sandbox"
	"github.com/fledgeling-co/gravity/internal/tools"
	"github.com/fledgeling-co/gravity/internal/workspace"
)

// Read-only `lsp_query` symbol intelligence tool (EDIT-12).
//
// Backed by the lazy sandboxed LSPPool, `Query` supports definition,
// references, hover, diagnostics, and document symbols over LSP JSON-RPC 2.0.
// Every target path is verified against workspace containment (`WS-5`,
// `PATH_OUTSIDE_WORKSPACE`) and credential read-denies (`SBX-3`), every output
// string is redacted through `internal/redact` (`SEC-2`), and missing language
// servers fail cleanly with AIP-193 `LSP_UNAVAILABLE`.

// LSPQueryToolName is the canonical function-declaration name for EDIT-12.
const LSPQueryToolName = "lsp_query"

// DefaultLSPQueryTimeout bounds a single lsp_query call when unspecified.
const DefaultLSPQueryTimeout = 10 * time.Second

const (
	maxLSPLocations    = 100
	maxLSPSymbols      = 200
	maxLSPQueryTextLen = 16 << 10
)

// LSPAction names one read-only lsp_query operation (EDIT-12).
type LSPAction string

const (
	LSPActionDefinition  LSPAction = "definition"
	LSPActionReferences  LSPAction = "references"
	LSPActionHover       LSPAction = "hover"
	LSPActionDiagnostics LSPAction = "diagnostics"
	LSPActionSymbols     LSPAction = "symbols"
)

// LSPQueryRequest is one read-only symbol query request (1-based line/col).
type LSPQueryRequest struct {
	Action  LSPAction
	Path    string
	Line    int // 1-based; required for definition, references, hover
	Col     int // 1-based; required for definition, references, hover
	Timeout time.Duration
}

// LSPLocation is one resolved symbol location (1-based line/col).
type LSPLocation struct {
	Path    string
	Line    int
	Col     int
	EndLine int
	EndCol  int
	Preview string
}

// LSPSymbol is one document symbol returned by `symbols` (1-based line/col).
type LSPSymbol struct {
	Name      string
	Kind      string
	Container string
	Line      int
	Col       int
}

// LSPQueryResult is the structured and rendered output of an lsp_query call.
type LSPQueryResult struct {
	Action      LSPAction
	Path        string
	Locations   []LSPLocation
	Hover       string
	Diagnostics []LSPDiagnostic
	Symbols     []LSPSymbol
	Text        string
}

// LSPQueryDeclaration returns the Gemini function declaration for the
// read-only `lsp_query` tool (EDIT-12).
func LSPQueryDeclaration() tools.FunctionDeclaration {
	return tools.FunctionDeclaration{
		Name:        LSPQueryToolName,
		Description: "Query a sandboxed language server for compiler-accurate code navigation (definition, references, hover, diagnostics, or document symbols). Read-only; line and col are 1-based.",
		Parameters: tools.Schema{
			Type: "object",
			Properties: map[string]tools.Schema{
				"action": {
					Type:        "string",
					Description: "query action: definition, references, hover, diagnostics, or symbols",
				},
				"path": {
					Type:        "string",
					Description: "workspace-relative path to the source file",
				},
				"line": {
					Type:        "number",
					Description: "1-based line number (required for definition, references, and hover)",
				},
				"col": {
					Type:        "number",
					Description: "1-based column number (required for definition, references, and hover)",
				},
			},
			Required: []string{"action", "path"},
		},
	}
}

// Query executes a read-only LSP query through pool (EDIT-12).
func Query(ctx context.Context, pool *LSPPool, req LSPQueryRequest) (LSPQueryResult, error) {
	if pool == nil {
		return LSPQueryResult{}, errs.New(errs.ReasonLSPUnavailable, "LSP pool is not configured", nil)
	}
	return pool.Query(ctx, req)
}

// Query runs one read-only symbol intelligence request (`definition`,
// `references`, `hover`, `diagnostics`, `symbols`) over the lazy sandboxed
// LSPPool (EDIT-12).
func (p *LSPPool) Query(ctx context.Context, req LSPQueryRequest) (LSPQueryResult, error) {
	if err := validateLSPQueryRequest(req); err != nil {
		return LSPQueryResult{}, err
	}
	if p.workspaceRoot == "" {
		return LSPQueryResult{}, errs.New(errs.ReasonPathOutsideWorkspace,
			"LSP pool has no workspace root configured", nil)
	}
	ws, err := workspace.New(p.workspaceRoot)
	if err != nil {
		return LSPQueryResult{}, err
	}
	realPath, fi, err := ws.StatRegular(req.Path)
	if err != nil {
		return LSPQueryResult{}, err
	}
	home := canonicalPath(p.sandbox.Home)
	if home != "" && sandbox.ReadDenied(realPath, home) {
		return LSPQueryResult{}, errs.New(errs.ReasonPathOutsideWorkspace,
			"path targets a credential path denied by sandbox policy",
			map[string]string{"path": req.Path})
	}
	if fi.Size() > ws.Max() {
		return LSPQueryResult{}, errs.New(errs.ReasonFileTooLarge,
			fmt.Sprintf("file %s exceeds maximum size (%d bytes)", req.Path, ws.Max()),
			map[string]string{"path": req.Path})
	}
	data, err := os.ReadFile(realPath)
	if err != nil {
		return LSPQueryResult{}, err
	}
	if workspace.IsBinary(data) {
		return LSPQueryResult{}, errs.New(errs.ReasonInvalidConfigValue,
			fmt.Sprintf("file %s is binary and cannot be queried by LSP", req.Path),
			map[string]string{"path": req.Path})
	}

	timeout := req.Timeout
	if timeout <= 0 {
		timeout = DefaultLSPQueryTimeout
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	entry, srv, release, err := p.acquireForFile(cctx, realPath)
	if err != nil {
		return LSPQueryResult{}, err
	}
	defer release()

	uri := fileURI(realPath)
	langID := LanguageIDForFile(realPath, srv.LanguageID)
	relPath := workspaceRelPath(ws.Root, realPath)
	red := p.redactor
	if red == nil {
		red = redact.New()
	}

	res := LSPQueryResult{
		Action: req.Action,
		Path:   relPath,
	}

	switch req.Action {
	case LSPActionDiagnostics:
		ds, err := entry.client.diagnostics(cctx, uri, langID, string(data))
		if err != nil {
			return LSPQueryResult{}, wrapLSPCallError(srv.Command, err)
		}
		if len(ds) > DefaultDiagnosticsCap {
			ds = ds[:DefaultDiagnosticsCap]
		}
		for i := range ds {
			ds[i].Message = red.Redact(ds[i].Message)
			ds[i].Source = red.Redact(ds[i].Source)
		}
		res.Diagnostics = ds
		if len(ds) == 0 {
			res.Text = fmt.Sprintf("No diagnostics for %s.", relPath)
		} else {
			res.Text = red.Redact(RenderDiagnostics(relPath, ds))
		}

	case LSPActionDefinition:
		if _, _, err := entry.client.syncDocument(uri, langID, string(data), false); err != nil {
			return LSPQueryResult{}, wrapLSPCallError(srv.Command, err)
		}
		raw, err := entry.client.call(cctx, "textDocument/definition", textDocPositionParams(uri, req.Line, req.Col))
		if err != nil {
			return LSPQueryResult{}, wrapLSPCallError(srv.Command, err)
		}
		locs := parseLSPLocations(raw, ws.Root, home, red)
		res.Locations = locs
		res.Text = renderLSPLocations("definition", relPath, req.Line, req.Col, locs, red)

	case LSPActionReferences:
		if _, _, err := entry.client.syncDocument(uri, langID, string(data), false); err != nil {
			return LSPQueryResult{}, wrapLSPCallError(srv.Command, err)
		}
		params := textDocPositionParams(uri, req.Line, req.Col)
		params["context"] = map[string]any{"includeDeclaration": true}
		raw, err := entry.client.call(cctx, "textDocument/references", params)
		if err != nil {
			return LSPQueryResult{}, wrapLSPCallError(srv.Command, err)
		}
		locs := parseLSPLocations(raw, ws.Root, home, red)
		res.Locations = locs
		res.Text = renderLSPLocations("references", relPath, req.Line, req.Col, locs, red)

	case LSPActionHover:
		if _, _, err := entry.client.syncDocument(uri, langID, string(data), false); err != nil {
			return LSPQueryResult{}, wrapLSPCallError(srv.Command, err)
		}
		raw, err := entry.client.call(cctx, "textDocument/hover", textDocPositionParams(uri, req.Line, req.Col))
		if err != nil {
			return LSPQueryResult{}, wrapLSPCallError(srv.Command, err)
		}
		hover := red.Redact(parseLSPHover(raw))
		res.Hover = hover
		if strings.TrimSpace(hover) == "" {
			res.Text = fmt.Sprintf("No hover information at %s:%d:%d.", relPath, req.Line, req.Col)
		} else {
			res.Text = fmt.Sprintf("Hover at %s:%d:%d:\n%s", relPath, req.Line, req.Col, hover)
		}

	case LSPActionSymbols:
		if _, _, err := entry.client.syncDocument(uri, langID, string(data), false); err != nil {
			return LSPQueryResult{}, wrapLSPCallError(srv.Command, err)
		}
		raw, err := entry.client.call(cctx, "textDocument/documentSymbol", map[string]any{
			"textDocument": map[string]any{"uri": uri},
		})
		if err != nil {
			return LSPQueryResult{}, wrapLSPCallError(srv.Command, err)
		}
		syms := parseLSPSymbols(raw, red)
		res.Symbols = syms
		res.Text = renderLSPSymbols(relPath, syms, red)
	}

	res.Text = capAndRedact(res.Text, maxLSPQueryTextLen, red)
	return res, nil
}

func validateLSPQueryRequest(req LSPQueryRequest) error {
	if strings.TrimSpace(req.Path) == "" {
		return errs.New(errs.ReasonInvalidConfigValue, "lsp_query requires a non-empty path", nil)
	}
	switch req.Action {
	case LSPActionDefinition, LSPActionReferences, LSPActionHover:
		if req.Line < 1 || req.Col < 1 {
			return errs.New(errs.ReasonInvalidConfigValue,
				fmt.Sprintf("lsp_query action %q requires 1-based line >= 1 and col >= 1", req.Action),
				map[string]string{"action": string(req.Action)})
		}
	case LSPActionDiagnostics, LSPActionSymbols:
	default:
		return errs.New(errs.ReasonInvalidConfigValue,
			fmt.Sprintf("unknown lsp_query action %q (use definition, references, hover, diagnostics, or symbols)", req.Action),
			map[string]string{"action": string(req.Action)})
	}
	return nil
}

func textDocPositionParams(uri string, line, col int) map[string]any {
	return map[string]any{
		"textDocument": map[string]any{"uri": uri},
		"position": map[string]any{
			"line":      line - 1,
			"character": col - 1,
		},
	}
}

func wrapLSPCallError(cmd string, err error) error {
	var ge *errs.Error
	if errors.As(err, &ge) {
		return err
	}
	return errs.New(errs.ReasonLSPUnavailable,
		fmt.Sprintf("language server %q query failed", filepath.Base(cmd)),
		map[string]string{"server": filepath.Base(cmd)}).Wrap(err)
}

// --- LSP 3.17 JSON parsers ---

type lspRange struct {
	Start struct{ Line, Character int } `json:"start"`
	End   struct{ Line, Character int } `json:"end"`
}

type wireLocation struct {
	URI   string   `json:"uri"`
	Range lspRange `json:"range"`
}

type wireLocationLink struct {
	TargetURI            string   `json:"targetUri"`
	TargetRange          lspRange `json:"targetRange"`
	TargetSelectionRange lspRange `json:"targetSelectionRange"`
}

func parseLSPLocations(raw json.RawMessage, wsRoot, home string, red *redact.Redactor) []LSPLocation {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil
	}
	var pairs []wireLocation
	if strings.HasPrefix(trimmed, "[") {
		var items []json.RawMessage
		if json.Unmarshal(raw, &items) != nil {
			return nil
		}
		for _, item := range items {
			if loc, ok := decodeOneLocation(item); ok {
				pairs = append(pairs, loc)
			}
			if len(pairs) >= maxLSPLocations {
				break
			}
		}
	} else {
		if loc, ok := decodeOneLocation(raw); ok {
			pairs = append(pairs, loc)
		}
	}

	out := make([]LSPLocation, 0, len(pairs))
	for _, wl := range pairs {
		p := uriToDisplayPath(wl.URI, wsRoot)
		preview := readWorkspacePreviewLine(wl.URI, wsRoot, home, wl.Range.Start.Line+1)
		if preview != "" {
			preview = red.Redact(preview)
		}
		out = append(out, LSPLocation{
			Path:    red.Redact(p),
			Line:    wl.Range.Start.Line + 1,
			Col:     wl.Range.Start.Character + 1,
			EndLine: wl.Range.End.Line + 1,
			EndCol:  wl.Range.End.Character + 1,
			Preview: preview,
		})
	}
	return out
}

func decodeOneLocation(raw json.RawMessage) (wireLocation, bool) {
	var wl wireLocation
	if json.Unmarshal(raw, &wl) == nil && wl.URI != "" {
		return wl, true
	}
	var link wireLocationLink
	if json.Unmarshal(raw, &link) == nil && link.TargetURI != "" {
		r := link.TargetSelectionRange
		if r.Start.Line == 0 && r.Start.Character == 0 && r.End.Line == 0 && r.End.Character == 0 {
			r = link.TargetRange
		}
		return wireLocation{URI: link.TargetURI, Range: r}, true
	}
	return wireLocation{}, false
}

func parseLSPHover(raw json.RawMessage) string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return ""
	}
	var h struct {
		Contents json.RawMessage `json:"contents"`
	}
	if json.Unmarshal(raw, &h) != nil || len(h.Contents) == 0 {
		return ""
	}
	return extractHoverContents(h.Contents)
}

func extractHoverContents(raw json.RawMessage) string {
	s := strings.TrimSpace(string(raw))
	if s == "" || s == "null" {
		return ""
	}
	// Bare string.
	var plain string
	if json.Unmarshal(raw, &plain) == nil {
		return strings.TrimSpace(plain)
	}
	// MarkupContent or MarkedString object.
	var obj struct {
		Kind     string `json:"kind"`
		Language string `json:"language"`
		Value    string `json:"value"`
	}
	if json.Unmarshal(raw, &obj) == nil && obj.Value != "" {
		if obj.Language != "" {
			return fmt.Sprintf("```%s\n%s\n```", obj.Language, strings.TrimSpace(obj.Value))
		}
		return strings.TrimSpace(obj.Value)
	}
	// Array of MarkedString / string.
	var arr []json.RawMessage
	if json.Unmarshal(raw, &arr) == nil {
		var parts []string
		for _, item := range arr {
			if txt := extractHoverContents(item); txt != "" {
				parts = append(parts, txt)
			}
		}
		return strings.Join(parts, "\n\n")
	}
	return ""
}

type wireDocSymbol struct {
	Name           string          `json:"name"`
	Kind           int             `json:"kind"`
	Range          lspRange        `json:"range"`
	SelectionRange lspRange        `json:"selectionRange"`
	Children       []wireDocSymbol `json:"children"`
	// SymbolInformation fields:
	ContainerName string        `json:"containerName"`
	Location      *wireLocation `json:"location"`
}

func parseLSPSymbols(raw json.RawMessage, red *redact.Redactor) []LSPSymbol {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil
	}
	var list []wireDocSymbol
	if json.Unmarshal(raw, &list) != nil {
		return nil
	}
	var out []LSPSymbol
	var walk func(items []wireDocSymbol, container string)
	walk = func(items []wireDocSymbol, container string) {
		for _, it := range items {
			if len(out) >= maxLSPSymbols {
				return
			}
			line, col := it.SelectionRange.Start.Line+1, it.SelectionRange.Start.Character+1
			if it.Location != nil {
				line = it.Location.Range.Start.Line + 1
				col = it.Location.Range.Start.Character + 1
			} else if it.SelectionRange.Start.Line == 0 && it.SelectionRange.Start.Character == 0 &&
				it.SelectionRange.End.Line == 0 && it.SelectionRange.End.Character == 0 {
				line = it.Range.Start.Line + 1
				col = it.Range.Start.Character + 1
			}
			cont := container
			if cont == "" {
				cont = it.ContainerName
			}
			out = append(out, LSPSymbol{
				Name:      red.Redact(it.Name),
				Kind:      lspSymbolKindName(it.Kind),
				Container: red.Redact(cont),
				Line:      line,
				Col:       col,
			})
			if len(it.Children) > 0 {
				walk(it.Children, it.Name)
			}
		}
	}
	walk(list, "")
	return out
}

func lspSymbolKindName(k int) string {
	names := map[int]string{
		1: "file", 2: "module", 3: "namespace", 4: "package", 5: "class",
		6: "method", 7: "property", 8: "field", 9: "constructor", 10: "enum",
		11: "interface", 12: "function", 13: "variable", 14: "constant",
		15: "string", 16: "number", 17: "boolean", 18: "array", 19: "object",
		20: "key", 21: "null", 22: "enum_member", 23: "struct", 24: "event",
		25: "operator", 26: "type_parameter",
	}
	if n, ok := names[k]; ok {
		return n
	}
	return "symbol"
}

// --- Rendering & path helpers ---

func renderLSPLocations(kind, reqPath string, line, col int, locs []LSPLocation, red *redact.Redactor) string {
	if len(locs) == 0 {
		return fmt.Sprintf("No %s found for %s:%d:%d.", kind, reqPath, line, col)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "LSP %s for %s:%d:%d (%d result(s)):\n", kind, reqPath, line, col, len(locs))
	for _, l := range locs {
		fmt.Fprintf(&b, "  %s:%d:%d", l.Path, l.Line, l.Col)
		if l.Preview != "" {
			fmt.Fprintf(&b, "  %s", l.Preview)
		}
		b.WriteByte('\n')
	}
	return red.Redact(b.String())
}

func renderLSPSymbols(path string, syms []LSPSymbol, red *redact.Redactor) string {
	if len(syms) == 0 {
		return fmt.Sprintf("No symbols found in %s.", path)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "LSP symbols in %s (%d):\n", path, len(syms))
	for _, s := range syms {
		label := s.Name
		if s.Container != "" {
			label = s.Container + "." + s.Name
		}
		fmt.Fprintf(&b, "  %d:%d %s %s\n", s.Line, s.Col, s.Kind, label)
	}
	return red.Redact(b.String())
}

func uriToPath(uri string) string {
	u, err := url.Parse(uri)
	if err != nil || u.Scheme != "file" {
		return uri
	}
	if u.Host != "" && !strings.EqualFold(u.Host, "localhost") {
		return uri
	}
	return filepath.FromSlash(u.Path)
}

func uriToDisplayPath(uri, wsRoot string) string {
	p := uriToPath(uri)
	if !filepath.IsAbs(p) || wsRoot == "" {
		return p
	}
	canon := canonicalPath(p)
	return workspaceRelPath(wsRoot, canon)
}

func workspaceRelPath(wsRoot, absPath string) string {
	if wsRoot == "" {
		return absPath
	}
	rel, err := filepath.Rel(wsRoot, absPath)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return absPath
	}
	return filepath.ToSlash(rel)
}

// readWorkspacePreviewLine reads one source line for a returned Location ONLY
// when the location resolves strictly inside wsRoot and is not ReadDenied.
func readWorkspacePreviewLine(uri, wsRoot, home string, line int) string {
	if line < 1 || wsRoot == "" {
		return ""
	}
	p := uriToPath(uri)
	if !filepath.IsAbs(p) {
		return ""
	}
	ws, err := workspace.New(wsRoot)
	if err != nil {
		return ""
	}
	real, fi, err := ws.StatRegular(p)
	if err != nil || fi.Size() > ws.Max() {
		return ""
	}
	if home != "" && sandbox.ReadDenied(real, home) {
		return ""
	}
	data, err := os.ReadFile(real)
	if err != nil || workspace.IsBinary(data) {
		return ""
	}
	lines := strings.Split(string(data), "\n")
	if line > len(lines) {
		return ""
	}
	snip := strings.TrimSpace(lines[line-1])
	if len(snip) > 160 {
		snip = snip[:160] + "…"
	}
	return snip
}

func capAndRedact(s string, maxBytes int, red *redact.Redactor) string {
	s = red.Redact(s)
	if len(s) > maxBytes {
		s = s[:maxBytes] + "\n…(truncated)"
	}
	return s
}
