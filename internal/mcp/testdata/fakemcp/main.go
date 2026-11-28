// Command fakemcp is a minimal MCP server for the mcp package's tests: it speaks
// newline-delimited JSON-RPC and answers initialize, tools/list and tools/call.
package main

import (
	"bufio"
	"encoding/json"
	"os"
	"time"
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
			if os.Getenv("FAKEMCP_SERVER_PING") == "1" {
				// Emit a server-initiated JSON-RPC request sharing the exact same numeric ID.
				ping, _ := json.Marshal(map[string]interface{}{"jsonrpc": "2.0", "id": *req.ID, "method": "ping", "params": map[string]interface{}{}})
				w.Write(ping)
				w.WriteByte('\n')
				w.Flush()
			}
			if ms, ok := req.Params.Arguments["delay_ms"].(float64); ok && ms > 0 {
				time.Sleep(time.Duration(ms) * time.Millisecond)
			}
			if p, ok := req.Params.Arguments["read_path"].(string); ok && p != "" {
				b, err := os.ReadFile(p)
				if err != nil {
					result = map[string]interface{}{"content": []map[string]string{{"type": "text", "text": "err: " + err.Error()}}, "isError": true}
				} else {
					result = map[string]interface{}{"content": []map[string]string{{"type": "text", "text": string(b)}}, "isError": false}
				}
				break
			}
			if k, ok := req.Params.Arguments["env_key"].(string); ok && k != "" {
				result = map[string]interface{}{"content": []map[string]string{{"type": "text", "text": os.Getenv(k)}}, "isError": false}
				break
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
