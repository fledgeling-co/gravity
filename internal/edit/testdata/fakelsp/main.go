// Command fakelsp is a minimal LSP server used only by the edit package's tests.
// It reads Content-Length-framed JSON-RPC messages and, on textDocument/didOpen,
// publishes one error diagnostic for the opened document, then answers shutdown.
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
)

func readMsg(r *bufio.Reader) ([]byte, error) {
	n := -1
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return nil, err
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			break
		}
		if strings.HasPrefix(strings.ToLower(line), "content-length:") {
			n, _ = strconv.Atoi(strings.TrimSpace(line[len("content-length:"):]))
		}
	}
	if n < 0 {
		return nil, fmt.Errorf("no length")
	}
	b := make([]byte, n)
	_, err := io.ReadFull(r, b)
	return b, err
}

func send(w io.Writer, v map[string]any) {
	b, _ := json.Marshal(v)
	fmt.Fprintf(w, "Content-Length: %d\r\n\r\n%s", len(b), b)
}

func main() {
	r := bufio.NewReader(os.Stdin)
	out := os.Stdout
	for {
		msg, err := readMsg(r)
		if err != nil {
			return
		}
		var m struct {
			ID     *int   `json:"id"`
			Method string `json:"method"`
			Params struct {
				TextDocument struct {
					URI string `json:"uri"`
				} `json:"textDocument"`
			} `json:"params"`
		}
		json.Unmarshal(msg, &m)
		switch m.Method {
		case "initialize":
			send(out, map[string]any{"jsonrpc": "2.0", "id": *m.ID,
				"result": map[string]any{"capabilities": map[string]any{}}})
		case "textDocument/didOpen":
			send(out, map[string]any{"jsonrpc": "2.0",
				"method": "textDocument/publishDiagnostics",
				"params": map[string]any{
					"uri": m.Params.TextDocument.URI,
					"diagnostics": []map[string]any{{
						"range": map[string]any{
							"start": map[string]any{"line": 2, "character": 5},
							"end":   map[string]any{"line": 2, "character": 9},
						},
						"severity": 1,
						"message":  "undefined: Foo",
						"source":   "fakelsp",
					}},
				}})
		case "shutdown":
			send(out, map[string]any{"jsonrpc": "2.0", "id": *m.ID, "result": nil})
		case "exit":
			return
		}
	}
}
