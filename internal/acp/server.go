package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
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
//
// A session runs at most one prompt turn at a time: a session/prompt for a
// sessionId whose previous turn is still running is rejected with
// CodeInvalidRequest (clients must await the response or session/cancel first),
// so turns never race on per-session history or interleave their updates.
// Requests without an id are JSON-RPC notifications and never get a response.
// If writing to the client fails, the server cancels every running turn and
// Serve returns the write error.
type Server struct {
	Version    string
	DefaultCWD string
	RunTurn    TurnFunc

	wmu      sync.Mutex
	w        io.Writer
	writeErr error                   // first write failure; guarded by wmu
	abort    context.CancelCauseFunc // cancels serveCtx; set by Serve
	mu       sync.Mutex
	sessions map[string]string             // sessionId -> cwd
	active   map[string]context.CancelFunc // sessionId -> cancel of its running turn
	wg       sync.WaitGroup
	seq      atomic.Int64
}

// errClientWrite wraps a failure writing to the ACP client.
var errClientWrite = errors.New("acp: write to client failed")

// Serve reads JSON-RPC lines from r and writes responses and notifications to w
// until EOF or ctx cancellation. On exit it cancels all in-flight turns and
// waits for them to finish so no goroutine writes after Serve returns.
func (s *Server) Serve(ctx context.Context, r io.Reader, w io.Writer) error {
	serveCtx, serveCancel := context.WithCancelCause(ctx)
	defer func() {
		serveCancel(nil)
		s.wg.Wait()
	}()
	s.wmu.Lock()
	s.w = w
	s.writeErr = nil
	s.wmu.Unlock()
	s.mu.Lock()
	s.abort = serveCancel
	if s.sessions == nil {
		s.sessions = map[string]string{}
	}
	if s.active == nil {
		s.active = map[string]context.CancelFunc{}
	}
	s.mu.Unlock()
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	for sc.Scan() {
		if serveCtx.Err() != nil {
			break
		}
		line := sc.Bytes()
		if len(line) == 0 {
			continue
		}
		req, err := Decode(line)
		if err != nil {
			// JSON-RPC 2.0 §5: a parse error is answered (with a null id) since
			// the id could not be read.
			s.writeResp(NewError(nil, CodeParseError, "parse error: "+err.Error()))
			if serveCtx.Err() != nil {
				break
			}
			continue
		}
		s.handle(serveCtx, req)
		if serveCtx.Err() != nil {
			break
		}
	}
	if werr := s.firstWriteErr(); werr != nil {
		return werr
	}
	if err := serveCtx.Err(); err != nil {
		return err
	}
	return sc.Err()
}

// respond answers req unless it is a notification (no id), which JSON-RPC
// forbids answering.
func (s *Server) respond(req Request, resp Response) {
	if req.ID == nil {
		return
	}
	s.writeResp(resp)
}

// validateCWD requires an absolute path to an existing directory.
func validateCWD(cwd string) error {
	if cwd == "" {
		return errors.New("session/new requires cwd")
	}
	if !filepath.IsAbs(cwd) {
		return fmt.Errorf("cwd %q must be an absolute path", cwd)
	}
	fi, err := os.Stat(cwd)
	if err != nil {
		return fmt.Errorf("cwd %q: %w", cwd, err)
	}
	if !fi.IsDir() {
		return fmt.Errorf("cwd %q is not a directory", cwd)
	}
	return nil
}

func (s *Server) handle(ctx context.Context, req Request) {
	switch req.Method {
	case "initialize":
		ver := s.Version
		if ver == "" {
			ver = Version
		}
		s.respond(req, NewResponse(req.ID, map[string]any{
			"protocolVersion": 1,
			"agentInfo":       map[string]any{"name": "gravity", "version": ver},
			"agentCapabilities": map[string]any{
				"loadSession":        false,
				"promptCapabilities": map[string]any{"image": false, "audio": false, "embeddedContext": true},
			},
		}))
	case "authenticate":
		s.respond(req, NewResponse(req.ID, map[string]any{"authenticated": true}))
	case "session/new":
		var p struct {
			CWD string `json:"cwd"`
		}
		if len(req.Params) > 0 {
			if err := json.Unmarshal(req.Params, &p); err != nil {
				s.respond(req, NewError(req.ID, CodeInvalidParams, "session/new: invalid params: "+err.Error()))
				return
			}
		}
		cwd := p.CWD
		if cwd == "" {
			cwd = s.DefaultCWD
		}
		if err := validateCWD(cwd); err != nil {
			s.respond(req, NewError(req.ID, CodeInvalidParams, "session/new: "+err.Error()))
			return
		}
		sid := fmt.Sprintf("gty-acp-%d", s.seq.Add(1))
		s.mu.Lock()
		s.sessions[sid] = filepath.Clean(cwd)
		s.mu.Unlock()
		s.respond(req, NewResponse(req.ID, map[string]any{"sessionId": sid}))
	case "session/load":
		var p struct {
			SessionID string `json:"sessionId"`
			CWD       string `json:"cwd"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil || p.SessionID == "" {
			s.respond(req, NewError(req.ID, CodeInvalidParams, "session/load requires sessionId"))
			return
		}
		s.mu.Lock()
		_, exists := s.sessions[p.SessionID]
		s.mu.Unlock()
		if !exists {
			s.respond(req, NewError(req.ID, CodeInvalidParams, "unknown sessionId "+p.SessionID))
			return
		}
		s.respond(req, NewResponse(req.ID, map[string]any{"sessionId": p.SessionID}))
	case "session/cancel":
		var p struct {
			SessionID string `json:"sessionId"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil || p.SessionID == "" {
			s.respond(req, NewError(req.ID, CodeInvalidParams, "session/cancel requires sessionId"))
			return
		}
		s.mu.Lock()
		cancel := s.active[p.SessionID]
		s.mu.Unlock()
		if cancel != nil {
			cancel()
		}
		s.respond(req, NewResponse(req.ID, map[string]any{"cancelled": true}))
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
			s.respond(req, NewError(req.ID, CodeInvalidParams, "session/prompt requires sessionId"))
			return
		}
		s.mu.Lock()
		cwd, ok := s.sessions[p.SessionID]
		s.mu.Unlock()
		if !ok {
			s.respond(req, NewError(req.ID, CodeInvalidParams, "unknown sessionId "+p.SessionID))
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
			s.respond(req, NewError(req.ID, CodeInternalError, "acp server has no turn handler wired"))
			return
		}
		turnCtx, cancel := context.WithCancel(ctx)
		s.mu.Lock()
		if _, busy := s.active[p.SessionID]; busy {
			s.mu.Unlock()
			cancel()
			s.respond(req, NewError(req.ID, CodeInvalidRequest,
				"session "+p.SessionID+" already has a prompt turn running; await its response or send session/cancel first"))
			return
		}
		s.active[p.SessionID] = cancel
		s.wg.Add(1)
		s.mu.Unlock()
		go func() {
			freed := false
			freeSession := func() {
				if freed {
					return
				}
				freed = true
				cancel()
				s.mu.Lock()
				delete(s.active, p.SessionID)
				s.mu.Unlock()
			}
			defer func() {
				freeSession()
				s.wg.Done()
			}()
			emit := func(kind, chunk string) {
				if kind == "" {
					kind = "agent_message_chunk"
				}
				s.writeNotification("session/update", map[string]any{
					"sessionId": p.SessionID,
					"update": map[string]any{
						"sessionUpdate": kind,
						"content":       map[string]any{"type": "text", "text": chunk},
					},
				})
			}
			stop, err := s.RunTurn(turnCtx, p.SessionID, cwd, text, emit)
			var resp Response
			switch {
			case err != nil && turnCtx.Err() != nil:
				resp = NewResponse(req.ID, map[string]any{"stopReason": "cancelled"})
			case err != nil:
				resp = NewError(req.ID, CodeInternalError, err.Error())
			default:
				if stop == "" {
					stop = "end_turn"
				}
				resp = NewResponse(req.ID, map[string]any{"stopReason": stop})
			}
			// Free the session before answering, so a client that sends its next
			// prompt as soon as it reads this response is never refused as busy.
			freeSession()
			s.respond(req, resp)
		}()
	default:
		s.respond(req, NewError(req.ID, CodeMethodNotFound, "method not found: "+req.Method))
	}
}

// writeResp sends one response line. Failures are handled by writeLine; an
// unencodable response is answered with an internal error instead.
func (s *Server) writeResp(resp Response) {
	b, err := resp.Encode()
	if err != nil {
		b, err = NewError(resp.ID, CodeInternalError, "encode response: "+err.Error()).Encode()
		if err != nil {
			s.fail(fmt.Errorf("%w: encode error response: %v", errClientWrite, err))
			return
		}
	}
	s.writeLine(b)
}

func (s *Server) writeNotification(method string, params any) {
	b, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"method":  method,
		"params":  params,
	})
	if err != nil {
		s.fail(fmt.Errorf("%w: encode %s notification: %v", errClientWrite, method, err))
		return
	}
	s.writeLine(b)
}

// writeLine writes b and a newline to the client. After the first failure no
// further writes are attempted and every running turn is cancelled: there is
// no one left to deliver their output to.
func (s *Server) writeLine(b []byte) {
	s.wmu.Lock()
	if s.writeErr != nil {
		s.wmu.Unlock()
		return
	}
	_, err := s.w.Write(append(b, '\n'))
	s.wmu.Unlock()
	if err != nil {
		s.fail(fmt.Errorf("%w: %w", errClientWrite, err))
	}
}

// fail records the first client-write failure and cancels the serve context,
// stopping every in-flight turn.
func (s *Server) fail(err error) {
	s.wmu.Lock()
	if s.writeErr == nil {
		s.writeErr = err
	}
	s.wmu.Unlock()
	s.mu.Lock()
	abort := s.abort
	s.mu.Unlock()
	if abort != nil {
		abort(err)
	}
}

func (s *Server) firstWriteErr() error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	return s.writeErr
}
