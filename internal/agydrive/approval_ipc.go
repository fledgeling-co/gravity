package agydrive

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/fledgeling-co/gravity/internal/model"
)

// IPC bounds and timeouts for ApprovalServer / ApprovalClient. Vars (not consts)
// so tests can tighten them cleanly.
var (
	maxApprovalRequestBytes   int64 = 1 << 20 // 1 MiB
	maxApprovalResponseBytes  int64 = 4 << 10 // 4 KiB
	maxApprovalConns                = 16
	approvalReadTimeout             = 10 * time.Second
	approvalWriteTimeout            = 10 * time.Second
	approvalClientReadTimeout       = 10 * time.Minute
)

// ApprovalServer bridges interactive TUI approvals to the `gty __acp-tools`
// subprocess spawned by a driven agy (MODEL-9 + TUI-10). The socket lives in an
// owner-only (0700) temp directory with 0600 permissions so only this user's
// process can connect, and every failure fails closed (declined).
type ApprovalServer struct {
	dir          string
	ln           net.Listener
	maxReqBytes  int64
	readTimeout  time.Duration
	writeTimeout time.Duration

	mu        sync.Mutex
	closed    bool
	conns     map[net.Conn]struct{}
	approveMu sync.Mutex
	sem       chan struct{}
	closeOnce sync.Once
	closeErr  error
}

type approvalReq struct {
	Name string         `json:"name"`
	Args map[string]any `json:"args,omitempty"`
}

type approvalResp struct {
	Approved bool `json:"approved"`
}

// StartApprovalServer listens on a per-session Unix socket and delegates each
// approval request to approve. Call Close when the driven session ends.
func StartApprovalServer(approve func(model.FunctionCall) bool) (*ApprovalServer, error) {
	dir, err := os.MkdirTemp("", "gty-approve-*")
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		_ = os.RemoveAll(dir)
		return nil, err
	}
	sock := filepath.Join(dir, "approval.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		_ = os.RemoveAll(dir)
		return nil, err
	}
	if err := os.Chmod(sock, 0o600); err != nil {
		_ = ln.Close()
		_ = os.RemoveAll(dir)
		return nil, err
	}
	s := &ApprovalServer{
		dir:          dir,
		ln:           ln,
		maxReqBytes:  maxApprovalRequestBytes,
		readTimeout:  approvalReadTimeout,
		writeTimeout: approvalWriteTimeout,
		conns:        map[net.Conn]struct{}{},
		sem:          make(chan struct{}, maxApprovalConns),
	}
	go s.serve(approve)
	return s, nil
}

// SocketPath returns the Unix socket path passed to `gty __acp-tools --approval-sock`.
func (s *ApprovalServer) SocketPath() string {
	if s == nil {
		return ""
	}
	return filepath.Join(s.dir, "approval.sock")
}

// Close stops accepting approval requests, closes all active IPC connections,
// and removes the socket directory. It is idempotent.
func (s *ApprovalServer) Close() error {
	if s == nil {
		return nil
	}
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		active := make([]net.Conn, 0, len(s.conns))
		for c := range s.conns {
			active = append(active, c)
		}
		s.conns = map[net.Conn]struct{}{}
		s.mu.Unlock()

		s.closeErr = s.ln.Close()
		for _, c := range active {
			_ = c.Close()
		}
		_ = os.RemoveAll(s.dir)
	})
	return s.closeErr
}

func (s *ApprovalServer) isClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

func (s *ApprovalServer) trackConn(c net.Conn) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}
	s.conns[c] = struct{}{}
	return true
}

func (s *ApprovalServer) untrackConn(c net.Conn) {
	s.mu.Lock()
	delete(s.conns, c)
	s.mu.Unlock()
}

func (s *ApprovalServer) serve(approve func(model.FunctionCall) bool) {
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return
		}
		select {
		case s.sem <- struct{}{}:
		default:
			_ = conn.Close()
			continue
		}
		if !s.trackConn(conn) {
			<-s.sem
			_ = conn.Close()
			return
		}
		go func(c net.Conn) {
			defer func() {
				s.untrackConn(c)
				_ = c.Close()
				<-s.sem
			}()
			_ = c.SetReadDeadline(time.Now().Add(s.readTimeout))
			var req approvalReq
			ok := false
			dec := json.NewDecoder(io.LimitReader(c, s.maxReqBytes))
			if dec.Decode(&req) == nil && approve != nil {
				s.approveMu.Lock()
				if !s.isClosed() {
					ok = approve(model.FunctionCall{Name: req.Name, Args: req.Args})
				}
				s.approveMu.Unlock()
			}
			_ = c.SetWriteDeadline(time.Now().Add(s.writeTimeout))
			_ = json.NewEncoder(c).Encode(approvalResp{Approved: ok})
		}(conn)
	}
}

func earliestDeadline(ctx context.Context, dur time.Duration) time.Time {
	dl := time.Now().Add(dur)
	if ctxDL, ok := ctx.Deadline(); ok && ctxDL.Before(dl) {
		return ctxDL
	}
	return dl
}

// ApprovalClient returns a GatedHost.Approve callback that asks the parent TUI
// over sockPath. Any dial, I/O, decode or context error fails closed (false).
func ApprovalClient(sockPath string) func(context.Context, model.FunctionCall) bool {
	return func(ctx context.Context, call model.FunctionCall) bool {
		if sockPath == "" {
			return false
		}
		var d net.Dialer
		d.Timeout = 5 * time.Second
		conn, err := d.DialContext(ctx, "unix", sockPath)
		if err != nil {
			return false
		}
		defer conn.Close()
		done := make(chan struct{})
		defer close(done)
		go func() {
			select {
			case <-ctx.Done():
				_ = conn.Close()
			case <-done:
			}
		}()
		_ = conn.SetWriteDeadline(earliestDeadline(ctx, approvalWriteTimeout))
		if err := json.NewEncoder(conn).Encode(approvalReq{Name: call.Name, Args: call.Args}); err != nil {
			return false
		}
		_ = conn.SetReadDeadline(earliestDeadline(ctx, approvalClientReadTimeout))
		var resp approvalResp
		if err := json.NewDecoder(io.LimitReader(conn, maxApprovalResponseBytes)).Decode(&resp); err != nil {
			return false
		}
		return resp.Approved
	}
}

// FormatApprovalError returns a clear message when an approval socket cannot start.
func FormatApprovalError(err error) string {
	return fmt.Sprintf("could not start approval bridge: %v", err)
}
