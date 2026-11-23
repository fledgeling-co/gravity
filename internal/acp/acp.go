// Package acp implements the Agent Client Protocol surface (PRD EXT-6): gty acp
// speaks ACP over stdio so editors can drive Gravity, and Gravity drives agy over
// ACP as the same-model baseline (MODEL-9). ACP is JSON-RPC 2.0 framed one object
// per line. This package is the message layer; the server loop wires it to the
// agent loop.
package acp

import "encoding/json"

// Version is the ACP version Gravity speaks.
const Version = "0.1"

// Methods is the method set Gravity handles as an ACP server (EXT-6).
var Methods = []string{
	"initialize",
	"authenticate",
	"session/new",
	"session/load",
	"session/prompt",
	"session/cancel",
}

// Request is a JSON-RPC request or notification.
type Request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      any             `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

// RPCError is a JSON-RPC error object.
type RPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// Response is a JSON-RPC response.
type Response struct {
	JSONRPC string    `json:"jsonrpc"`
	ID      any       `json:"id,omitempty"`
	Result  any       `json:"result,omitempty"`
	Error   *RPCError `json:"error,omitempty"`
}

// JSON-RPC error codes.
const (
	CodeParseError     = -32700
	CodeInvalidRequest = -32600
	CodeMethodNotFound = -32601
	CodeInvalidParams  = -32602
	CodeInternalError  = -32603
)

// Decode parses one JSON-RPC line into a Request.
func Decode(line []byte) (Request, error) {
	var r Request
	err := json.Unmarshal(line, &r)
	return r, err
}

// Supported reports whether a method is in the handled set (EXT-6).
func Supported(method string) bool {
	for _, m := range Methods {
		if m == method {
			return true
		}
	}
	return false
}

// NewResponse builds a success response.
func NewResponse(id any, result any) Response {
	return Response{JSONRPC: "2.0", ID: id, Result: result}
}

// NewError builds an error response. A method Gravity does not handle gets
// CodeMethodNotFound rather than a silent drop.
func NewError(id any, code int, msg string) Response {
	return Response{JSONRPC: "2.0", ID: id, Error: &RPCError{Code: code, Message: msg}}
}

// Encode renders a response as one JSON line.
func (r Response) Encode() ([]byte, error) { return json.Marshal(r) }
