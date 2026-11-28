package agydrive

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"time"

	"github.com/fledgeling-co/gravity/internal/model"
)

// ApprovalServer bridges interactive TUI approvals to the `gty __acp-tools`
// subprocess spawned by a driven agy (MODEL-9 + TUI-10). The socket lives in an
// owner-only (0700) temp directory with 0600 permissions so only this user's
// process can connect, and every failure fails closed (declined).
type ApprovalServer struct {
	dir string
	ln  net.Listener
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
	_ = os.Chmod(sock, 0o600)
	s := &ApprovalServer{dir: dir, ln: ln}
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

// Close stops accepting approval requests and removes the socket directory.
func (s *ApprovalServer) Close() error {
	if s == nil {
		return nil
	}
	err := s.ln.Close()
	_ = os.RemoveAll(s.dir)
	return err
}

func (s *ApprovalServer) serve(approve func(model.FunctionCall) bool) {
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return
		}
		go func(c net.Conn) {
			defer c.Close()
			var req approvalReq
			ok := false
			if json.NewDecoder(c).Decode(&req) == nil && approve != nil {
				ok = approve(model.FunctionCall{Name: req.Name, Args: req.Args})
			}
			_ = json.NewEncoder(c).Encode(approvalResp{Approved: ok})
		}(conn)
	}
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
		if err := json.NewEncoder(conn).Encode(approvalReq{Name: call.Name, Args: call.Args}); err != nil {
			return false
		}
		var resp approvalResp
		if err := json.NewDecoder(conn).Decode(&resp); err != nil {
			return false
		}
		return resp.Approved
	}
}

// FormatApprovalError returns a clear message when an approval socket cannot start.
func FormatApprovalError(err error) string {
	return fmt.Sprintf("could not start approval bridge: %v", err)
}
