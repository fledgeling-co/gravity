package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
)

// TurnFunc carries out one ACP session/prompt turn rooted at cwd. emit streams
// session/update notifications (kind: "agent_message_chunk", "tool_call", etc.)
// back to the ACP client while the turn runs.
type TurnFunc func(ctx context.Context, sessionID, cwd, prompt string, emit func(kind, text string)) (stopReason string, err error)

// Server is Gravity's Agent Client Protocol stdio server (EXT-6, `gty acp`).
// Editors and benchmark harnesses (such as Harbor's `acp:gty`) drive Gravity
// over newline-delimited JSON-RPC 2.0 requests: initialize, authenticate,
// session/new, session/load, session/prompt, and session/cancel.
type Server struct {
	Version    string
	DefaultCWD string
	RunTurn    TurnFunc

	wmu      sync.Mutex
	w        io.Writer
	mu       sync.Mutex
	sessions map[string]string             // sessionId -> cwd
	cancels  map[string]context.CancelFunc // active prompt cancel per session
	seq      atomic.Int64
}

// Serve reads JSON-RPC lines from r and writes responses and notifications to w
// until EOF or ctx cancellation.
func (s *Server) Serve(ctx context.Context, r io.Reader, w io.Writer) error {
	s.w = w
	if s.sessions == nil {
		s.sessions = map[string]string{}
	}
	if s.cancels == nil {
		s.cancels = map[string]context.CancelFunc{}
	}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	for sc.Scan() {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		line := sc.Bytes()
		if len(line) == 0 {
			continue
		}
		req, err := Decode(line)
		if err != nil {
			_ = s.writeResp(NewError(nil, CodeParseError, "parse error: "+err.Error()))
			continue
		}
		s.handle(ctx, req)
	}
	return sc.Err()
}

func (s *Server) handle(ctx context.Context, req Request) {
	switch req.Method {
	case "initialize":
		ver := s.Version
		if ver == "" {
			ver = Version
		}
		_ = s.writeResp(NewResponse(req.ID, map[string]any{
			"protocolVersion": 1,
			"agentInfo":       map[string]any{"name": "gravity", "version": ver},
			"agentCapabilities": map[string]any{
				"loadSession":        true,
				"promptCapabilities": map[string]any{"image": false, "audio": false, "embeddedContext": true},
			},
		}))
	case "authenticate":
		_ = s.writeResp(NewResponse(req.ID, map[string]any{"authenticated": true}))
	case "session/new":
		var p struct {
			CWD string `json:"cwd"`
		}
		_ = json.Unmarshal(req.Params, &p)
		cwd := p.CWD
		if cwd == "" {
			cwd = s.DefaultCWD
		}
		sid := fmt.Sprintf("gty-acp-%d", s.seq.Add(1))
		s.mu.Lock()
		s.sessions[sid] = cwd
		s.mu.Unlock()
		_ = s.writeResp(NewResponse(req.ID, map[string]any{"sessionId": sid}))
	case "session/load":
		var p struct {
			SessionID string `json:"sessionId"`
			CWD       string `json:"cwd"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil || p.SessionID == "" {
			_ = s.writeResp(NewError(req.ID, CodeInvalidParams, "session/load requires sessionId"))
			return
		}
		cwd := p.CWD
		if cwd == "" {
			cwd = s.DefaultCWD
		}
		s.mu.Lock()
		if _, ok := s.sessions[p.SessionID]; !ok {
			s.sessions[p.SessionID] = cwd
		}
		s.mu.Unlock()
		_ = s.writeResp(NewResponse(req.ID, map[string]any{"sessionId": p.SessionID}))
	case "session/cancel":
		var p struct {
			SessionID string `json:"sessionId"`
		}
		_ = json.Unmarshal(req.Params, &p)
		s.mu.Lock()
		cancel := s.cancels[p.SessionID]
		s.mu.Unlock()
		if cancel != nil {
			cancel()
		}
		if req.ID != nil {
			_ = s.writeResp(NewResponse(req.ID, map[string]any{"cancelled": true}))
		}
	case "session/prompt":
		var p struct {
			SessionID string `json:"sessionId"`
			Prompt    []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"prompt"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil || p.SessionID == "" {
			_ = s.writeResp(NewError(req.ID, CodeInvalidParams, "session/prompt requires sessionId"))
			return
		}
		s.mu.Lock()
		cwd, ok := s.sessions[p.SessionID]
		s.mu.Unlock()
		if !ok {
			_ = s.writeResp(NewError(req.ID, CodeInvalidParams, "unknown sessionId "+p.SessionID))
			return
		}
		var text string
		for _, item := range p.Prompt {
			if item.Text != "" {
				if text != "" {
					text += "\n"
				}
				text += item.Text
			}
		}
		if s.RunTurn == nil {
			_ = s.writeResp(NewError(req.ID, CodeInternalError, "acp server has no turn handler wired"))
			return
		}
		turnCtx, cancel := context.WithCancel(ctx)
		s.mu.Lock()
		s.cancels[p.SessionID] = cancel
		s.mu.Unlock()
		go func() {
			defer func() {
				cancel()
				s.mu.Lock()
				delete(s.cancels, p.SessionID)
				s.mu.Unlock()
			}()
			emit := func(kind, chunk string) {
				if kind == "" {
					kind = "agent_message_chunk"
				}
				_ = s.writeNotification("session/update", map[string]any{
					"sessionId": p.SessionID,
					"update": map[string]any{
						"sessionUpdate": kind,
						"content":       map[string]any{"type": "text", "text": chunk},
					},
				})
			}
			stop, err := s.RunTurn(turnCtx, p.SessionID, cwd, text, emit)
			if err != nil {
				_ = s.writeResp(NewError(req.ID, CodeInternalError, err.Error()))
				return
			}
			if stop == "" {
				stop = "end_turn"
			}
			_ = s.writeResp(NewResponse(req.ID, map[string]any{"stopReason": stop}))
		}()
	default:
		_ = s.writeResp(NewError(req.ID, CodeMethodNotFound, "method not found: "+req.Method))
	}
}

func (s *Server) writeResp(resp Response) error {
	b, err := resp.Encode()
	if err != nil {
		return err
	}
	s.wmu.Lock()
	defer s.wmu.Unlock()
	_, err = s.w.Write(append(b, '\n'))
	return err
}

func (s *Server) writeNotification(method string, params any) error {
	b, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"method":  method,
		"params":  params,
	})
	if err != nil {
		return err
	}
	s.wmu.Lock()
	defer s.wmu.Unlock()
	_, err = s.w.Write(append(b, '\n'))
	return err
}
