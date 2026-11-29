package codemode

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/fledgeling-co/gravity/internal/errs"
	"github.com/fledgeling-co/gravity/internal/policy"
	"github.com/fledgeling-co/gravity/internal/redact"
	"github.com/fledgeling-co/gravity/internal/sandbox"
	"github.com/fledgeling-co/gravity/internal/tools"
	"github.com/fledgeling-co/gravity/internal/workspace"
)

const (
	defaultMaxRPCCalls     = 32
	hardMaxRPCCalls        = 64
	maxRPCRequestLineBytes = 256 * 1024
	// maxConcurrentRPCConns caps simultaneously served client connections; a
	// script opening more waits in the listen backlog until a slot frees.
	maxConcurrentRPCConns = 8
	rpcConnIOGrace        = 30 * time.Second
)

// ToolResponse is the normalized result returned by a ToolDispatcher.
type ToolResponse struct {
	Output   string
	IsError  bool
	Artifact string
}

// ToolDispatcher executes one policy-approved tool call inside Gravity's
// runtime (e.g. wrapping runtime.Executor.Execute).
type ToolDispatcher func(ctx context.Context, tool string, args map[string]any) ToolResponse

// RPCRequest is one JSON-lines tool invocation sent over the per-run 0600 Unix
// domain socket.
type RPCRequest struct {
	Token string         `json:"token"`
	Tool  string         `json:"tool"`
	Args  map[string]any `json:"args,omitempty"`
}

// RPCResponse is one JSON-lines tool result returned over the RPC socket.
type RPCResponse struct {
	OK         bool   `json:"ok"`
	Output     string `json:"output,omitempty"`
	Error      string `json:"error,omitempty"`
	Reason     string `json:"reason,omitempty"`
	IsError    bool   `json:"is_error,omitempty"`
	Overflowed bool   `json:"overflowed,omitempty"`
	Artifact   string `json:"artifact,omitempty"`
}

// allowedNestedTools is the strict allowlist of tools callable over the Code
// Mode RPC bridge. `code_mode_exec` itself is intentionally excluded to prevent
// recursive nesting.
var allowedNestedTools = map[string]policy.Kind{
	"view_file":         policy.KindRead,
	"view_file_outline": policy.KindRead,
	"grep_search":       policy.KindRead,
	"find_by_name":      policy.KindRead,
	"list_dir":          policy.KindRead,
	"edit":              policy.KindEdit,
	"write_to_file":     policy.KindEdit,
	"run_command":       policy.KindCommand,
}

// RPCServerConfig configures the per-run 0600 Unix domain socket RPC bridge.
type RPCServerConfig struct {
	Workspace   string
	Home        string
	Mode        policy.Mode
	Policy      policy.Policy
	Redactor    *redact.Redactor
	ArtifactDir string
	MaxCalls    int
	Dispatch    ToolDispatcher
	// Reviewer, when set, is the POL-3 auto-mode reviewer consulted for every
	// nested run_command after the policy gate allows it. When nil,
	// StartRPCServer uses CommandReviewerFrom(parent).
	Reviewer CommandReviewer
}

// RPCServer serves policy-gated, workspace-contained, redacted, 32 KB-capped
// tool calls over a short-lived per-run 0600 Unix domain socket.
type RPCServer struct {
	cfg       RPCServerConfig
	ws        *workspace.MultiWorkspace
	home      string
	redactor  *redact.Redactor
	maxCalls  int
	sockDir   string
	sockPath  string
	token     string
	ln        net.Listener
	ctx       context.Context
	cancel    context.CancelFunc
	wg        sync.WaitGroup
	calls     atomic.Int64
	closeOnce sync.Once
	reviewer  CommandReviewer

	connSem chan struct{} // bounds concurrently served connections
	connMu  sync.Mutex
	conns   map[net.Conn]struct{} // active connections, closed by Close
	closing bool                  // set by Close under connMu; no new conns tracked
}

// StartRPCServer binds a new per-run 0600 Unix domain socket inside a 0700
// temporary directory and begins serving policy-gated tool RPC requests.
func StartRPCServer(parent context.Context, cfg RPCServerConfig) (*RPCServer, error) {
	if cfg.Dispatch == nil {
		return nil, fmt.Errorf("code mode RPC server requires a tool dispatcher")
	}
	var (
		ws  *workspace.MultiWorkspace
		err error
	)
	if strings.TrimSpace(cfg.Home) != "" {
		ws, err = workspace.NewMultiWithHome(cfg.Workspace, cfg.Home)
	} else {
		ws, err = workspace.NewMulti(cfg.Workspace)
	}
	if err != nil {
		return nil, fmt.Errorf("code mode workspace: %w", err)
	}
	home := ws.RealHome
	if home == "" {
		home = ws.Home
	}
	red := cfg.Redactor
	if red == nil {
		red = redact.New()
	}
	maxCalls := cfg.MaxCalls
	if maxCalls <= 0 {
		maxCalls = defaultMaxRPCCalls
	}
	if maxCalls > hardMaxRPCCalls {
		maxCalls = hardMaxRPCCalls
	}
	mode := cfg.Mode
	if !mode.Valid() {
		mode = policy.ModeAsk
	}
	cfg.Mode = mode

	tokBytes := make([]byte, 32)
	if _, err := rand.Read(tokBytes); err != nil {
		return nil, fmt.Errorf("generate code mode RPC token: %w", err)
	}
	token := hex.EncodeToString(tokBytes)

	// Keep socket path short (< 104 bytes on macOS sun_path) inside a 0700 dir.
	rawDir, err := os.MkdirTemp("", "gcm-")
	if err != nil {
		return nil, fmt.Errorf("create code mode socket dir: %w", err)
	}
	if err := os.Chmod(rawDir, 0o700); err != nil {
		_ = os.RemoveAll(rawDir)
		return nil, fmt.Errorf("chmod code mode socket dir: %w", err)
	}
	sockDir := rawDir
	if realDir, rerr := filepath.EvalSymlinks(rawDir); rerr == nil {
		sockDir = realDir
	}
	sockPath := filepath.Join(sockDir, "r.sock")

	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		_ = os.RemoveAll(sockDir)
		return nil, fmt.Errorf("listen on code mode RPC socket: %w", err)
	}
	if err := os.Chmod(sockPath, 0o600); err != nil {
		_ = ln.Close()
		_ = os.RemoveAll(sockDir)
		return nil, fmt.Errorf("chmod code mode RPC socket 0600: %w", err)
	}

	reviewer := cfg.Reviewer
	if reviewer == nil {
		reviewer = CommandReviewerFrom(parent)
	}

	ctx, cancel := context.WithCancel(parent)
	s := &RPCServer{
		cfg:      cfg,
		ws:       ws,
		home:     home,
		redactor: red,
		maxCalls: maxCalls,
		sockDir:  sockDir,
		sockPath: sockPath,
		token:    token,
		ln:       ln,
		ctx:      ctx,
		cancel:   cancel,
		reviewer: reviewer,
		connSem:  make(chan struct{}, maxConcurrentRPCConns),
		conns:    map[net.Conn]struct{}{},
	}

	s.wg.Add(1)
	go s.acceptLoop()
	return s, nil
}

// SocketDir returns the canonical 0700 temporary directory holding the socket.
func (s *RPCServer) SocketDir() string { return s.sockDir }

// SocketPath returns the canonical 0600 Unix domain socket path.
func (s *RPCServer) SocketPath() string { return s.sockPath }

// Token returns the per-run authentication token required on every RPC request.
func (s *RPCServer) Token() string { return s.token }

// CallCount returns the total number of authenticated RPC tool calls processed.
func (s *RPCServer) CallCount() int { return int(s.calls.Load()) }

// Close stops accepting connections, cancels in-flight calls, closes every
// active client connection (so an idle client cannot stall shutdown in a read),
// waits for all server goroutines to exit, and removes the temporary socket
// directory.
func (s *RPCServer) Close() error {
	var closeErr error
	s.closeOnce.Do(func() {
		s.cancel()
		closeErr = s.ln.Close()
		s.connMu.Lock()
		s.closing = true
		for c := range s.conns {
			_ = c.Close()
		}
		s.connMu.Unlock()
		s.wg.Wait()
		_ = os.RemoveAll(s.sockDir)
	})
	return closeErr
}

// trackConn registers an accepted connection so Close can close it; it
// reports false once Close has begun.
func (s *RPCServer) trackConn(c net.Conn) bool {
	s.connMu.Lock()
	defer s.connMu.Unlock()
	if s.closing {
		return false
	}
	s.conns[c] = struct{}{}
	return true
}

func (s *RPCServer) untrackConn(c net.Conn) {
	s.connMu.Lock()
	delete(s.conns, c)
	s.connMu.Unlock()
}

func (s *RPCServer) acceptLoop() {
	defer s.wg.Done()
	for {
		// Take a connection slot before accepting, so at most
		// maxConcurrentRPCConns connections are served at once.
		select {
		case s.connSem <- struct{}{}:
		case <-s.ctx.Done():
			return
		}
		conn, err := s.ln.Accept()
		if err != nil {
			<-s.connSem
			if errors.Is(err, net.ErrClosed) || s.ctx.Err() != nil {
				return
			}
			// Transient accept failure (e.g. EMFILE): back off instead of spinning.
			select {
			case <-time.After(10 * time.Millisecond):
			case <-s.ctx.Done():
				return
			}
			continue
		}
		if !s.trackConn(conn) {
			_ = conn.Close()
			<-s.connSem
			return
		}
		s.wg.Add(1)
		go func(c net.Conn) {
			defer s.wg.Done()
			defer func() {
				s.untrackConn(c)
				_ = c.Close()
				<-s.connSem
			}()
			s.serveConn(c)
		}(conn)
	}
}

func (s *RPCServer) serveConn(conn net.Conn) {
	reader := bufio.NewReaderSize(conn, 8192)
	enc := json.NewEncoder(conn)
	for {
		if s.ctx.Err() != nil {
			return
		}
		_ = conn.SetReadDeadline(time.Now().Add(rpcConnIOGrace))
		line, err := readLine(reader, maxRPCRequestLineBytes)
		if err != nil {
			if errors.Is(err, io.EOF) || s.ctx.Err() != nil {
				return
			}
			_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
			_ = enc.Encode(RPCResponse{OK: false, IsError: true, Error: err.Error()})
			return
		}
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}

		var req RPCRequest
		if jerr := json.Unmarshal([]byte(line), &req); jerr != nil {
			_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
			_ = enc.Encode(RPCResponse{OK: false, IsError: true, Error: "malformed RPC JSON request"})
			continue
		}

		resp := s.handleRequest(req)
		_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
		if werr := enc.Encode(resp); werr != nil {
			return
		}
	}
}

func readLine(r *bufio.Reader, maxBytes int) (string, error) {
	var buf []byte
	for {
		frag, err := r.ReadSlice('\n')
		if len(frag) > 0 {
			if len(buf)+len(frag) > maxBytes+1 {
				return "", fmt.Errorf("RPC message exceeds %d-byte limit", maxBytes)
			}
			buf = append(buf, frag...)
		}
		if err == nil {
			if len(buf) > 0 && buf[len(buf)-1] == '\n' {
				buf = buf[:len(buf)-1]
			}
			if len(buf) > maxBytes {
				return "", fmt.Errorf("RPC message exceeds %d-byte limit", maxBytes)
			}
			return string(buf), nil
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if errors.Is(err, io.EOF) && len(buf) > 0 {
			if len(buf) > maxBytes {
				return "", fmt.Errorf("RPC message exceeds %d-byte limit", maxBytes)
			}
			return string(buf), nil
		}
		return "", err
	}
}

func (s *RPCServer) handleRequest(req RPCRequest) RPCResponse {
	// 1. Constant-time auth token verification.
	if len(req.Token) != len(s.token) || subtle.ConstantTimeCompare([]byte(req.Token), []byte(s.token)) != 1 {
		return RPCResponse{OK: false, IsError: true, Error: "unauthorized RPC token"}
	}

	// 2. Enforce per-run call ceiling without letting CallCount drift above maxCalls.
	if int(s.calls.Add(1)) > s.maxCalls {
		s.calls.Add(-1)
		return RPCResponse{
			OK:      false,
			IsError: true,
			Reason:  string(errs.ReasonBudgetExhausted),
			Error:   fmt.Sprintf("code mode call limit exceeded (max %d calls)", s.maxCalls),
		}
	}

	// 3. Tool allowlist (rejects unknown tools and recursive code_mode_exec).
	kind, ok := allowedNestedTools[req.Tool]
	if !ok {
		return RPCResponse{
			OK:      false,
			IsError: true,
			Reason:  string(errs.ReasonPolicyApprovalRequired),
			Error:   fmt.Sprintf("tool %q is not permitted in code mode", req.Tool),
		}
	}

	args := req.Args
	if args == nil {
		args = map[string]any{}
	}

	// 3b. Background commands would outlive Code Mode's timeout and process-group
	// kill with no way to inspect or stop them (EXT-14a): refuse them outright.
	if req.Tool == "run_command" {
		if bg, _ := args["background"].(bool); bg {
			return RPCResponse{
				OK:      false,
				IsError: true,
				Reason:  string(errs.ReasonPolicyApprovalRequired),
				Error:   "background commands are not permitted in code mode",
			}
		}
	}

	// 4. Workspace, broken-symlink, and SBX-2/SBX-3 boundary validation before policy/dispatch.
	var policyPaths []string
	rawPath, _ := args["path"].(string)
	if rawPath != "" {
		resolved, rerr := s.ws.Resolve(rawPath)
		if rerr != nil {
			return RPCResponse{
				OK:      false,
				IsError: true,
				Reason:  string(errs.ReasonPathOutsideWorkspace),
				Error:   rerr.Error(),
			}
		}
		if s.isCredentialPath(resolved) {
			return RPCResponse{
				OK:      false,
				IsError: true,
				Reason:  string(errs.ReasonPathOutsideWorkspace),
				Error:   fmt.Sprintf("access to credential path %q is denied (SBX-3)", rawPath),
			}
		}
		policyPaths = s.candidatePaths(rawPath, resolved)
		if kind == policy.KindEdit && s.isWriteGuardrailPath(policyPaths) {
			return RPCResponse{
				OK:      false,
				IsError: true,
				Reason:  string(errs.ReasonPathOutsideWorkspace),
				Error:   fmt.Sprintf("write to guardrail path %q is denied (SBX-2)", rawPath),
			}
		}
	}
	if req.Tool == "run_command" {
		if rawCwd, _ := args["cwd"].(string); strings.TrimSpace(rawCwd) != "" {
			resolvedCwd, cerr := s.ws.Resolve(rawCwd)
			if cerr != nil {
				return RPCResponse{
					OK:      false,
					IsError: true,
					Reason:  string(errs.ReasonPathOutsideWorkspace),
					Error:   cerr.Error(),
				}
			}
			if s.isCredentialPath(resolvedCwd) {
				return RPCResponse{
					OK:      false,
					IsError: true,
					Reason:  string(errs.ReasonPathOutsideWorkspace),
					Error:   fmt.Sprintf("command cwd %q targets credential path (SBX-3)", rawCwd),
				}
			}
			cwdPaths := s.candidatePaths(rawCwd, resolvedCwd)
			if s.isWriteGuardrailPath(cwdPaths) {
				return RPCResponse{
					OK:      false,
					IsError: true,
					Reason:  string(errs.ReasonPathOutsideWorkspace),
					Error:   fmt.Sprintf("command cwd %q targets guardrail path (SBX-2)", rawCwd),
				}
			}
			policyPaths = append(policyPaths, cwdPaths...)
		}
	}

	// 5. Full policy gate (POL-1..7), matching runtime.GateCall semantics across
	// raw, canonicalized, and workspace-relative paths.
	if dec, reason, errMsg := evaluateNestedPolicy(s.cfg.Mode, s.cfg.Policy, req.Tool, kind, args, policyPaths); dec != policy.Allow {
		return RPCResponse{
			OK:      false,
			IsError: true,
			Reason:  reason,
			Error:   errMsg,
		}
	}

	// 5b. POL-3 auto-mode reviewer for nested commands: the policy gate allowed
	// the call, but the reviewer the host attached still gets the final say.
	if req.Tool == "run_command" && s.reviewer != nil {
		cmd, _ := args["command"].(string)
		if rerr := s.reviewer(s.ctx, cmd); rerr != nil {
			return RPCResponse{
				OK:      false,
				IsError: true,
				Reason:  string(errs.ReasonPolicyApprovalRequired),
				Error:   "auto-mode reviewer refused: " + rerr.Error(),
			}
		}
	}

	// 6. Dispatch to Gravity's tool executor.
	res := s.cfg.Dispatch(s.ctx, req.Tool, args)

	// 7. Single-path secret redaction (SEC-2 / WS-6) + 32 KB output cap (TOOL-4).
	scrubbed := s.redactor.Redact(res.Output)
	capped, artifact := capAndSpill(scrubbed, res.Artifact, s.cfg.ArtifactDir, s.redactor)

	return RPCResponse{
		OK:         !res.IsError,
		Output:     capped.Shown,
		IsError:    res.IsError,
		Overflowed: capped.Overflowed,
		Artifact:   artifact,
	}
}

func (s *RPCServer) isCredentialPath(resolved string) bool {
	if s.home != "" && sandbox.ReadDenied(resolved, s.home) {
		return true
	}
	if s.ws != nil && s.ws.Home != "" && s.ws.Home != s.home && sandbox.ReadDenied(resolved, s.ws.Home) {
		return true
	}
	return sandbox.ReadDenied(resolved, "")
}

func (s *RPCServer) candidatePaths(raw, resolved string) []string {
	seen := make(map[string]bool, 3)
	out := make([]string, 0, 3)
	add := func(p string) {
		p = strings.TrimSpace(p)
		if p == "" || seen[p] {
			return
		}
		seen[p] = true
		out = append(out, p)
	}
	add(raw)
	add(resolved)
	if s.ws != nil && s.ws.Primary != nil && s.ws.Primary.Root != "" && resolved != "" {
		if rel, err := filepath.Rel(s.ws.Primary.Root, resolved); err == nil &&
			rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			add(filepath.ToSlash(rel))
		}
	}
	return out
}

func (s *RPCServer) isWriteGuardrailPath(candidates []string) bool {
	for _, p := range candidates {
		if sandbox.WriteDenied(p) {
			return true
		}
	}
	return false
}

func evaluateNestedPolicy(mode policy.Mode, pol policy.Policy, tool string, kind policy.Kind, args map[string]any, candidatePaths []string) (policy.Decision, string, string) {
	if !mode.Valid() {
		mode = policy.ModeAsk
	}
	cmd, _ := args["command"].(string)
	paths := candidatePaths
	if len(paths) == 0 {
		if raw, _ := args["path"].(string); raw != "" {
			paths = []string{raw}
		} else {
			paths = []string{""}
		}
	}

	if tool == "run_command" {
		if strings.TrimSpace(cmd) == "" {
			return policy.Deny, string(errs.ReasonPolicyApprovalRequired), "run_command requires a non-empty command"
		}
		anyAllow := false
		for _, p := range paths {
			dec := mode.PermitCommand(pol, policy.Action{Tool: tool, Command: cmd, Path: p})
			if dec == policy.Deny {
				return policy.Deny, string(errs.ReasonPolicyApprovalRequired), fmt.Sprintf("policy denied command in %s mode", mode)
			}
			if dec == policy.Allow {
				anyAllow = true
			}
		}
		if anyAllow {
			return policy.Allow, "", ""
		}
		return policy.Ask, string(errs.ReasonPolicyApprovalRequired), fmt.Sprintf("command requires explicit approval in %s mode (POL-1/POL-4/POL-7)", mode)
	}

	base := mode.Permit(kind, false)
	matchedAllow := false
	for _, p := range paths {
		if dec, matched := pol.Evaluate(policy.Action{Tool: tool, Command: cmd, Path: p}); matched {
			switch dec {
			case policy.Deny:
				return policy.Deny, string(errs.ReasonPolicyApprovalRequired), fmt.Sprintf("policy denied %s", tool)
			case policy.Allow:
				matchedAllow = true
			}
		}
	}
	if matchedAllow && base == policy.Ask {
		base = policy.Allow
	}
	if base != policy.Allow {
		return base, string(errs.ReasonPolicyApprovalRequired), fmt.Sprintf("tool %s requires approval or is denied in %s mode", tool, mode)
	}
	return policy.Allow, "", ""
}

func capAndSpill(redactedOutput, existingArtifact, artifactDir string, red *redact.Redactor) (tools.Capped, string) {
	capped := tools.CapOutput(redactedOutput, tools.DefaultOutputCap)
	artifact := existingArtifact
	if capped.Overflowed && artifact == "" && artifactDir != "" {
		if err := os.MkdirAll(artifactDir, 0o700); err == nil {
			if f, err := os.CreateTemp(artifactDir, "codemode-*.log"); err == nil {
				_ = f.Chmod(0o600)
				_, _ = f.WriteString(red.Redact(redactedOutput))
				_ = f.Close()
				artifact = f.Name()
			}
		}
	}
	return capped, artifact
}

// CallRPC sends one authenticated tool RPC request to sockPath and returns the
// decoded RPCResponse.
func CallRPC(ctx context.Context, sockPath, token, tool string, args map[string]any) (RPCResponse, error) {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", sockPath)
	if err != nil {
		return RPCResponse{}, fmt.Errorf("dial code mode RPC socket: %w", err)
	}
	defer conn.Close()

	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	} else {
		_ = conn.SetDeadline(time.Now().Add(rpcConnIOGrace))
	}
	stopCancel := context.AfterFunc(ctx, func() {
		_ = conn.SetDeadline(time.Now())
	})
	defer stopCancel()

	req := RPCRequest{Token: token, Tool: tool, Args: args}
	payload, err := json.Marshal(req)
	if err != nil {
		return RPCResponse{}, err
	}
	payload = append(payload, '\n')
	if _, err := conn.Write(payload); err != nil {
		return RPCResponse{}, fmt.Errorf("write RPC request: %w", err)
	}

	reader := bufio.NewReaderSize(conn, 8192)
	line, err := readLine(reader, maxRPCRequestLineBytes)
	if err != nil {
		return RPCResponse{}, fmt.Errorf("read RPC response: %w", err)
	}
	var resp RPCResponse
	if err := json.Unmarshal([]byte(line), &resp); err != nil {
		return RPCResponse{}, fmt.Errorf("decode RPC response: %w", err)
	}
	return resp, nil
}
