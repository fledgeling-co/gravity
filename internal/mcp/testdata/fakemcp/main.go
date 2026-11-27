// Command fakemcp is a minimal MCP server for the mcp package's tests: it speaks
// newline-delimited JSON-RPC and answers initialize, tools/list and tools/call.
package main

import (
	"bufio"
	"encoding/json"
	"os"
)

func main() {
	r := bufio.NewReader(os.Stdin)
	w := bufio.NewWriter(os.Stdout)
	defer w.Flush()
	for {
		line, err := r.ReadBytes('\n')
		if err != nil {
			return
		}
		var req struct {
			ID     *int   `json:"id"`
			Method string `json:"method"`
			Params struct {
				Name      string                 `json:"name"`
				Arguments map[string]interface{} `json:"arguments"`
			} `json:"params"`
		}
		json.Unmarshal(line, &req)
		if req.ID == nil {
			continue // a notification
		}
		var result interface{}
		switch req.Method {
		case "initialize":
			result = map[string]interface{}{"protocolVersion": "2025-06-18", "serverInfo": map[string]string{"name": "fakemcp"}}
		case "tools/list":
			if os.Getenv("FAKEMCP_NOTIFY") == "1" {
				w.WriteString("{\"jsonrpc\":\"2.0\",\"method\":\"notifications/tools/list_changed\"}\n")
				w.Flush()
			}
			result = map[string]interface{}{"tools": []map[string]interface{}{
				{"name": "echo", "description": "echo back the text", "inputSchema": map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"text": map[string]string{"type": "string", "description": "text to echo back"},
					},
					"required": []string{"text"},
				}},
			}}
		case "tools/call":
			if os.Getenv("FAKEMCP_NOTIFY") == "1" {
				w.WriteString("{\"jsonrpc\":\"2.0\",\"method\":\"notifications/message\",\"params\":{\"data\":\"hi\"}}\n")
				w.Flush()
			}
			txt, _ := req.Params.Arguments["text"].(string)
			result = map[string]interface{}{"content": []map[string]string{{"type": "text", "text": "echo: " + txt}}, "isError": false}
		}
		resp := map[string]interface{}{"jsonrpc": "2.0", "id": *req.ID, "result": result}
		b, _ := json.Marshal(resp)
		w.Write(b)
		w.WriteByte('\n')
		w.Flush()
	}
}
