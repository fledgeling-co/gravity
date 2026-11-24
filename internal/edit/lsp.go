// LSP diagnostics (EDIT-8). Gravity speaks just enough of the Language Server
// Protocol over stdio to open a file and collect the diagnostics a configured
// server publishes for it, then returns them capped (TOOL-4) in the edit's tool
// result. The client is deliberately minimal: initialize, didOpen, collect one
// round of publishDiagnostics, shut down. A language with no configured server
// yields no diagnostics rather than an error, so the gate is additive.
package edit

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

// LSPServer is a configured language server: the extensions it serves, the
// command to run, and the LSP languageId to announce.
type LSPServer struct {
	Langs      []string // file extensions with dot, e.g. ".go"
	Command    string
	Args       []string
	LanguageID string // the LSP languageId, e.g. "go"
	// Dir is the working directory the server runs in (the workspace root); "" uses
	// the process's cwd.
	Dir string
	// Wrap, when set, rewrites the argv before the server runs — the sandbox
	// wrapper, so a language server is confined like any other subprocess (SBX-1).
	Wrap func(argv []string) ([]string, error)
}

// LSPDiagnostic is one diagnostic, flattened from the protocol.
type LSPDiagnostic struct {
	Line     int // 1-based
	Col      int // 1-based
	Severity int // 1 error, 2 warning, 3 info, 4 hint
	Message  string
	Source   string
}

// DefaultDiagnosticsCap bounds how many diagnostics reach the model (TOOL-4
// applies to the rendered text; this bounds the count behind it).
const DefaultDiagnosticsCap = 50

// Diagnose starts the server, opens uri with the given text, waits up to timeout
// for its diagnostics, and returns them capped. It always shuts the server down.
func (s LSPServer) Diagnose(ctx context.Context, uri, text string, timeout time.Duration) ([]LSPDiagnostic, error) {
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	argv := append([]string{s.Command}, s.Args...)
	if s.Wrap != nil {
		wrapped, err := s.Wrap(argv)
		if err != nil {
			return nil, fmt.Errorf("language server not started: it could not be sandboxed: %w", err)
		}
		argv = wrapped
	}
	cmd := exec.CommandContext(cctx, argv[0], argv[1:]...)
	cmd.Dir = s.Dir
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("language server %q did not start: %w", s.Command, err)
	}

	c := &lspConn{w: stdin, r: bufio.NewReader(stdout), diags: map[string][]LSPDiagnostic{}, gotDiags: make(chan struct{})}
	done := make(chan struct{})
	go func() { c.readLoop(uri); close(done) }()

	_ = c.request(1, "initialize", map[string]any{
		"processId":    nil,
		"rootUri":      nil,
		"capabilities": map[string]any{},
	})
	_ = c.notify("initialized", map[string]any{})
	_ = c.notify("textDocument/didOpen", map[string]any{
		"textDocument": map[string]any{
			"uri": uri, "languageId": s.LanguageID, "version": 1, "text": text,
		},
	})

	select {
	case <-c.gotDiags:
	case <-cctx.Done():
	case <-done:
	}

	_ = c.request(2, "shutdown", nil)
	_ = c.notify("exit", nil)
	stdin.Close()
	_ = cmd.Wait()

	out := c.diagnosticsFor(uri)
	if len(out) > DefaultDiagnosticsCap {
		out = out[:DefaultDiagnosticsCap]
	}
	return out, nil
}

// RenderDiagnostics formats diagnostics for a tool result, one per line.
func RenderDiagnostics(path string, ds []LSPDiagnostic) string {
	if len(ds) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("LSP diagnostics for " + path + ":\n")
	for _, d := range ds {
		b.WriteString("  " + strconv.Itoa(d.Line) + ":" + strconv.Itoa(d.Col) + " " +
			severityWord(d.Severity) + " " + d.Message + "\n")
	}
	return b.String()
}

func severityWord(s int) string {
	switch s {
	case 1:
		return "error"
	case 2:
		return "warning"
	case 3:
		return "info"
	default:
		return "hint"
	}
}

// lspConn is a minimal JSON-RPC-over-stdio connection.
type lspConn struct {
	w        io.Writer
	r        *bufio.Reader
	mu       sync.Mutex
	diags    map[string][]LSPDiagnostic
	gotDiags chan struct{}
	once     sync.Once
}

func (c *lspConn) send(v map[string]any) error {
	body, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(c.w, "Content-Length: %d\r\n\r\n%s", len(body), body)
	return err
}

func (c *lspConn) request(id int, method string, params any) error {
	return c.send(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
}

func (c *lspConn) notify(method string, params any) error {
	return c.send(map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
}

// readLoop reads framed messages and records publishDiagnostics. It signals
// gotDiags once the first batch for uri arrives.
func (c *lspConn) readLoop(uri string) {
	for {
		msg, err := readMessage(c.r)
		if err != nil {
			return
		}
		var m struct {
			Method string `json:"method"`
			Params struct {
				URI         string `json:"uri"`
				Diagnostics []struct {
					Range struct {
						Start struct{ Line, Character int } `json:"start"`
					} `json:"range"`
					Severity int    `json:"severity"`
					Message  string `json:"message"`
					Source   string `json:"source"`
				} `json:"diagnostics"`
			} `json:"params"`
		}
		if json.Unmarshal(msg, &m) != nil {
			continue
		}
		if m.Method != "textDocument/publishDiagnostics" {
			continue
		}
		var ds []LSPDiagnostic
		for _, d := range m.Params.Diagnostics {
			ds = append(ds, LSPDiagnostic{
				Line: d.Range.Start.Line + 1, Col: d.Range.Start.Character + 1,
				Severity: d.Severity, Message: d.Message, Source: d.Source,
			})
		}
		c.mu.Lock()
		c.diags[m.Params.URI] = ds
		c.mu.Unlock()
		if m.Params.URI == uri {
			c.once.Do(func() { close(c.gotDiags) })
		}
	}
}

func (c *lspConn) diagnosticsFor(uri string) []LSPDiagnostic {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.diags[uri]
}

// readMessage reads one Content-Length-framed JSON-RPC message body.
func readMessage(r *bufio.Reader) ([]byte, error) {
	length := -1
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return nil, err
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			break // end of headers
		}
		if strings.HasPrefix(strings.ToLower(line), "content-length:") {
			n, err := strconv.Atoi(strings.TrimSpace(line[len("content-length:"):]))
			if err != nil {
				return nil, err
			}
			length = n
		}
	}
	if length < 0 {
		return nil, fmt.Errorf("message had no Content-Length")
	}
	body := make([]byte, length)
	if _, err := io.ReadFull(r, body); err != nil {
		return nil, err
	}
	return body, nil
}
