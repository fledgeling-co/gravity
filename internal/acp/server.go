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
	sessions map[string]string                       // sessionId -> cwd
	cancels  map[string]map[int64]context.CancelFunc // active prompt cancels per session/turn
	wg       sync.WaitGroup
	seq      atomic.Int64
}

// Serve reads JSON-RPC lines from r and writes responses and notifications to w
// until EOF or ctx cancellation. On exit it cancels all in-flight turns and
// waits for them to finish so no goroutine writes after Serve returns.
func (s *Server) Serve(ctx context.Context, r io.Reader, w io.Writer) error {
	serveCtx, serveCancel := context.WithCancel(ctx)
	defer func() {
		serveCancel()
		s.wg.Wait()
	}()
	s.w = w
	if s.sessions == nil {
		s.sessions = map[string]string{}
	}
	if s.cancels == nil {
		s.cancels = map[string]map[int64]context.CancelFunc{}
	}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	for sc.Scan() {
		if serveCtx.Err() != nil {
			return serveCtx.Err()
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
		s.handle(serveCtx, req)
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
				"loadSession":        false,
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
		s.mu.Lock()
		_, exists := s.sessions[p.SessionID]
		s.mu.Unlock()
		if !exists {
			_ = s.writeResp(NewError(req.ID, CodeInvalidParams, "unknown sessionId "+p.SessionID))
			return
		}
		_ = s.writeResp(NewResponse(req.ID, map[string]any{"sessionId": p.SessionID}))
	case "session/cancel":
		var p struct {
			SessionID string `json:"sessionId"`
		}
		_ = json.Unmarshal(req.Params, &p)
		s.mu.Lock()
		var toCancel []context.CancelFunc
		for _, fn := range s.cancels[p.SessionID] {
			toCancel = append(toCancel, fn)
		}
		s.mu.Unlock()
		for _, fn := range toCancel {
			fn()
		}
		if req.ID != nil {
			_ = s.writeResp(NewResponse(req.ID, map[string]any{"cancelled": true}))
		}
	case "session/prompt":
		var p struct {
			SessionID string `json:"sessionId"`
			Prompt    []struct {
				Type     string `json:"type"`
				Text     string `json:"text"`
				Resource *struct {
					URI  string `json:"uri"`
					Text string `json:"text"`
				} `json:"resource,omitempty"`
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
			part := item.Text
			if part == "" && item.Resource != nil && item.Resource.Text != "" {
				if item.Resource.URI != "" {
					part = fmt.Sprintf("[%s]\n%s", item.Resource.URI, item.Resource.Text)
				} else {
					part = item.Resource.Text
				}
			}
			if part != "" {
				if text != "" {
					text += "\n"
				}
				text += part
			}
		}
		if s.RunTurn == nil {
			_ = s.writeResp(NewError(req.ID, CodeInternalError, "acp server has no turn handler wired"))
			return
		}
		turnID := s.seq.Add(1)
		turnCtx, cancel := context.WithCancel(ctx)
		s.mu.Lock()
		if s.cancels[p.SessionID] == nil {
			s.cancels[p.SessionID] = map[int64]context.CancelFunc{}
		}
		s.cancels[p.SessionID][turnID] = cancel
		s.mu.Unlock()
		s.wg.Add(1)
		go func() {
			defer func() {
				cancel()
				s.mu.Lock()
				if m := s.cancels[p.SessionID]; m != nil {
					delete(m, turnID)
					if len(m) == 0 {
						delete(s.cancels, p.SessionID)
					}
				}
				s.mu.Unlock()
				s.wg.Done()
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
				if turnCtx.Err() != nil {
					_ = s.writeResp(NewResponse(req.ID, map[string]any{"stopReason": "cancelled"}))
					return
				}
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
