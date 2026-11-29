// LSP diagnostics & lazy sandboxed multi-language LSP pool (EDIT-8, EDIT-11).
//
// Gravity speaks JSON-RPC 2.0 (Content-Length framed) over stdio to language
// servers. Single-shot `LSPServer.Diagnose` preserves EDIT-8 post-edit
// diagnostics, while `LSPPool` manages long-lived lazy language server children
// that:
//   - Spawn only on first use (0 idle processes at startup, PERF-1..3),
//   - Always run inside the active OS sandbox (SBX-6), failing closed with
//     `SANDBOX_UNAVAILABLE` if sandboxing is unavailable or `StatePartial`
//     (in-process Landlock), and stripping ambient API keys from child env,
//   - Reap idle children after a configurable timeout (default 10m),
//   - Shut down cleanly via LSP `shutdown`/`exit` with process-group SIGKILL
//     fallback so zero orphan processes survive.
package edit

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/fledgeling-co/gravity/internal/errs"
	"github.com/fledgeling-co/gravity/internal/redact"
	"github.com/fledgeling-co/gravity/internal/sandbox"
)

// LSPServer is a configured language server: the extensions it serves, the
// command to run, and the LSP languageId to announce.
type LSPServer struct {
	Langs      []string // file extensions with dot, e.g. ".go"
	Command    string
	Args       []string
	LanguageID string // the LSP languageId, e.g. "go"
	// Dir is the working directory the server runs in (the workspace root); "" uses
	// the process's cwd.
	Dir string
	// Wrap, when set, rewrites the argv before the server runs — the sandbox
	// wrapper, so a language server is confined like any other subprocess (SBX-1).
	Wrap func(argv []string) ([]string, error)
}

// LSPDiagnostic is one diagnostic, flattened from the protocol.
type LSPDiagnostic struct {
	Line     int // 1-based
	Col      int // 1-based
	Severity int // 1 error, 2 warning, 3 info, 4 hint
	Message  string
	Source   string
}

// DefaultDiagnosticsCap bounds how many diagnostics reach the model (TOOL-4
// applies to the rendered text; this bounds the count behind it).
const DefaultDiagnosticsCap = 50

// DefaultLSPIdleTimeout is the default inactivity window after which LSPPool
// reaps an idle language server child (EDIT-11, PERF-3).
const DefaultLSPIdleTimeout = 10 * time.Minute

// maxLSPMessageBytes caps a single JSON-RPC Content-Length payload so a
// misbehaving server cannot drive unbounded allocations.
const maxLSPMessageBytes = 16 << 20

// Diagnose starts the server, opens uri with the given text, waits up to timeout
// for its diagnostics, and returns them capped and redacted. It fails closed
// with SANDBOX_UNAVAILABLE when Wrap is nil (SBX-6) and always tears down the
// server's process group.
func (s LSPServer) Diagnose(ctx context.Context, uri, text string, timeout time.Duration) ([]LSPDiagnostic, error) {
	if s.Wrap == nil {
		return nil, errs.New(errs.ReasonSandboxUnavailable,
			fmt.Sprintf("language server %q refused: no sandbox wrapper configured (SBX-6)", s.Command),
			map[string]string{"server": filepath.Base(s.Command)})
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	argv := append([]string{s.Command}, s.Args...)
	wrapped, err := s.Wrap(argv)
	if err != nil {
		return nil, errs.New(errs.ReasonSandboxUnavailable,
			fmt.Sprintf("language server %q not started: it could not be sandboxed (SBX-6)", s.Command),
			map[string]string{"server": filepath.Base(s.Command)}).Wrap(err)
	}
	if len(wrapped) == 0 {
		return nil, errs.New(errs.ReasonSandboxUnavailable,
			fmt.Sprintf("language server %q not started: sandbox wrapper returned empty argv", s.Command),
			map[string]string{"server": filepath.Base(s.Command)})
	}
	argv = wrapped

	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = s.Dir
	cmd.Env = filteredLSPEnv(os.Environ())
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("language server %q did not start: %w", s.Command, err)
	}

	c := &lspConn{w: stdin, r: bufio.NewReader(stdout), diags: map[string][]LSPDiagnostic{}, gotDiags: make(chan struct{})}
	done := make(chan struct{})
	go func() { c.readLoop(uri); close(done) }()

	_ = c.request(1, "initialize", map[string]any{
		"processId":    nil,
		"rootUri":      nil,
		"capabilities": map[string]any{},
	})
	_ = c.notify("initialized", map[string]any{})
	_ = c.notify("textDocument/didOpen", map[string]any{
		"textDocument": map[string]any{
			"uri": uri, "languageId": s.LanguageID, "version": 1, "text": text,
		},
	})

	select {
	case <-c.gotDiags:
	case <-cctx.Done():
	case <-done:
	}

	_ = c.request(2, "shutdown", nil)
	_ = c.notify("exit", nil)
	_ = stdin.Close()

	waitDone := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(waitDone)
	}()
	select {
	case <-waitDone:
	case <-time.After(400 * time.Millisecond):
		if cmd.Process != nil {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			_ = cmd.Process.Kill()
		}
		<-waitDone
	}
	<-done

	out := c.diagnosticsFor(uri)
	if len(out) > DefaultDiagnosticsCap {
		out = out[:DefaultDiagnosticsCap]
	}
	red := redact.New()
	for i := range out {
		out[i].Message = red.Redact(out[i].Message)
		out[i].Source = red.Redact(out[i].Source)
	}
	return out, nil
}

// RenderDiagnostics formats diagnostics for a tool result, one per line.
func RenderDiagnostics(path string, ds []LSPDiagnostic) string {
	if len(ds) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("LSP diagnostics for " + path + ":\n")
	for _, d := range ds {
		b.WriteString("  " + strconv.Itoa(d.Line) + ":" + strconv.Itoa(d.Col) + " " +
			severityWord(d.Severity) + " " + d.Message + "\n")
	}
	return b.String()
}

func severityWord(s int) string {
	switch s {
	case 1:
		return "error"
	case 2:
		return "warning"
	case 3:
		return "info"
	default:
		return "hint"
	}
}

// --- Sandbox & environment filtering (SBX-6, SEC-2) ---

// LSPSandboxOptions configures OS sandboxing for LSP child processes spawned by
// LSPPool (SBX-6). When Enforce is true, an unavailable sandbox or in-process
// Landlock (`sandbox.StatePartial`) fails closed with ReasonSandboxUnavailable.
type LSPSandboxOptions struct {
	Enforce   bool
	Outcome   sandbox.Outcome
	Workspace string
	Home      string
	Network   sandbox.NetworkPolicy
}

// wrapLSPCommand wraps argv in the active OS sandbox, resolving symlinks on
// workspace and home so Seatbelt/bwrap deny rules match real paths (SBX-6).
func wrapLSPCommand(opts LSPSandboxOptions, serverName string, argv []string) ([]string, error) {
	if !opts.Enforce {
		return argv, nil
	}
	if !opts.Outcome.CommandsAllowed {
		return nil, errs.New(errs.ReasonSandboxUnavailable,
			fmt.Sprintf("language server %q refused: no sandbox available (SBX-6)", serverName),
			map[string]string{"server": serverName})
	}
	ws := canonicalPath(opts.Workspace)
	home := canonicalPath(opts.Home)
	wrapped, inProcessLandlock, err := sandbox.WrapCommand(opts.Outcome.State, ws, home, opts.Network, argv)
	if err != nil {
		return nil, errs.New(errs.ReasonSandboxUnavailable,
			fmt.Sprintf("sandbox language server %q failed (SBX-6)", serverName),
			map[string]string{"server": serverName}).Wrap(err)
	}
	if inProcessLandlock {
		return nil, errs.New(errs.ReasonSandboxUnavailable,
			fmt.Sprintf("language server %q refused: in-process Landlock sandbox (StatePartial) is not implemented; refusing to spawn unwrapped (SBX-6)", serverName),
			map[string]string{"server": serverName})
	}
	return wrapped, nil
}

func canonicalPath(p string) string {
	if strings.TrimSpace(p) == "" {
		return ""
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return filepath.Clean(p)
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		return real
	}
	return filepath.Clean(abs)
}

// filteredLSPEnv removes Gravity's own API keys and ambient secret credentials
// from the environment passed to a spawned language server child (SBX-6, SEC-1).
func filteredLSPEnv(baseEnv []string) []string {
	env := make([]string, 0, len(baseEnv))
	for _, kv := range baseEnv {
		k, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		u := strings.ToUpper(k)
		if strings.Contains(u, "API_KEY") ||
			strings.Contains(u, "SECRET") ||
			strings.Contains(u, "TOKEN") ||
			strings.Contains(u, "PASSWORD") {
			continue
		}
		env = append(env, kv)
	}
	return env
}

// --- Lazy Sandboxed LSP Pool (EDIT-11, PERF-3) ---

// LSPPoolConfig configures a lazy sandboxed LSPPool.
type LSPPoolConfig struct {
	WorkspaceRoot string
	Servers       []LSPServer
	Sandbox       LSPSandboxOptions
	IdleTimeout   time.Duration
	SweepInterval time.Duration
	BaseEnv       []string
	Redactor      *redact.Redactor
	Now           func() time.Time
}

// LSPPool lazily spawns sandboxed language server children on first use,
// multiplexes LSP JSON-RPC 2.0 requests, reaps idle children after IdleTimeout,
// and shuts every child down cleanly on Close (EDIT-11, SBX-6, PERF-3).
type LSPPool struct {
	workspaceRoot string
	servers       []LSPServer
	sandbox       LSPSandboxOptions
	idleTimeout   time.Duration
	sweepInterval time.Duration
	baseEnv       []string
	redactor      *redact.Redactor
	now           func() time.Time

	mu            sync.Mutex
	clients       map[string]*pooledLSPClient
	closed        bool
	reaperStarted bool
	stopReaper    chan struct{}
	reaperWG      sync.WaitGroup
}

type pooledLSPClient struct {
	key      string
	server   LSPServer
	client   *lspClient
	lastUsed time.Time
	inFlight int
}

// NewLSPPool creates an idle LSPPool without spawning any child processes or
// background goroutines until the first LSP request arrives (PERF-1..3).
func NewLSPPool(cfg LSPPoolConfig) *LSPPool {
	idle := cfg.IdleTimeout
	if idle <= 0 {
		idle = DefaultLSPIdleTimeout
	}
	sweep := cfg.SweepInterval
	if sweep <= 0 {
		sweep = time.Minute
		if idle < sweep {
			sweep = idle / 2
			if sweep < 10*time.Millisecond {
				sweep = 10 * time.Millisecond
			}
		}
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	red := cfg.Redactor
	if red == nil {
		red = redact.New()
	}
	wsRoot := canonicalPath(cfg.WorkspaceRoot)
	sbx := cfg.Sandbox
	if sbx.Workspace == "" {
		sbx.Workspace = wsRoot
	}
	if sbx.Home == "" {
		if h, err := os.UserHomeDir(); err == nil {
			sbx.Home = h
		}
	}
	servers := make([]LSPServer, len(cfg.Servers))
	for i, s := range cfg.Servers {
		servers[i] = cloneLSPServer(s)
	}
	return &LSPPool{
		workspaceRoot: wsRoot,
		servers:       servers,
		sandbox:       sbx,
		idleTimeout:   idle,
		sweepInterval: sweep,
		baseEnv:       cfg.BaseEnv,
		redactor:      red,
		now:           nowFn,
		clients:       map[string]*pooledLSPClient{},
	}
}

// ActiveServers returns the sorted keys of currently running LSP children.
// Before first use or after idle reaping / Close, this returns empty (PERF-3).
func (p *LSPPool) ActiveServers() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]string, 0, len(p.clients))
	for k, entry := range p.clients {
		if entry.client != nil && !entry.client.isClosed() {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

// ReapIdle stops and removes any language server child that has been idle at
// least IdleTimeout and has no in-flight requests. Returns the count reaped.
func (p *LSPPool) ReapIdle() int {
	now := p.now()
	var toClose []*lspClient

	p.mu.Lock()
	for k, entry := range p.clients {
		if entry.client == nil || entry.client.isClosed() {
			delete(p.clients, k)
			continue
		}
		if entry.inFlight == 0 && now.Sub(entry.lastUsed) >= p.idleTimeout {
			toClose = append(toClose, entry.client)
			delete(p.clients, k)
		}
	}
	p.mu.Unlock()

	for _, c := range toClose {
		_ = c.Close()
	}
	return len(toClose)
}

// Close stops the background idle reaper and cleanly shuts down every running
// LSP child process. Safe to call multiple times.
func (p *LSPPool) Close() error {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	p.closed = true
	stop := p.stopReaper
	p.stopReaper = nil
	var toClose []*lspClient
	for k, entry := range p.clients {
		if entry.client != nil {
			toClose = append(toClose, entry.client)
		}
		delete(p.clients, k)
	}
	p.mu.Unlock()

	if stop != nil {
		close(stop)
		p.reaperWG.Wait()
	}
	for _, c := range toClose {
		_ = c.Close()
	}
	return nil
}

// DiagnoseFile opens or updates absPath on its pooled sandboxed language server
// and returns capped diagnostics (EDIT-8, EDIT-11).
func (p *LSPPool) DiagnoseFile(ctx context.Context, absPath, text string, timeout time.Duration) ([]LSPDiagnostic, error) {
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	entry, srv, release, err := p.acquireForFile(cctx, absPath)
	if err != nil {
		return nil, err
	}
	defer release()

	uri := fileURI(absPath)
	langID := LanguageIDForFile(absPath, srv.LanguageID)
	ds, err := entry.client.diagnostics(cctx, uri, langID, text)
	if err != nil {
		return nil, wrapLSPCallError(srv.Command, err)
	}
	if len(ds) > DefaultDiagnosticsCap {
		ds = ds[:DefaultDiagnosticsCap]
	}
	for i := range ds {
		ds[i].Message = p.redactor.Redact(ds[i].Message)
		ds[i].Source = p.redactor.Redact(ds[i].Source)
	}
	return ds, nil
}

func (p *LSPPool) acquireForFile(ctx context.Context, absPath string) (*pooledLSPClient, *LSPServer, func(), error) {
	srv, ok := MatchLSPServer(p.servers, absPath)
	if !ok {
		ext := strings.ToLower(filepath.Ext(absPath))
		return nil, nil, nil, errs.New(errs.ReasonLSPUnavailable,
			fmt.Sprintf("no language server is installed or configured for %q", ext),
			map[string]string{"extension": ext})
	}
	key := lspServerKey(*srv)

	var stale []*lspClient
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil, nil, nil, errs.New(errs.ReasonLSPUnavailable, "LSP pool is closed", nil)
	}
	if entry, exists := p.clients[key]; exists {
		if entry.client != nil && !entry.client.isClosed() {
			entry.inFlight++
			entry.lastUsed = p.now()
			p.mu.Unlock()
			return entry, srv, p.makeRelease(entry), nil
		}
		if entry.client != nil {
			stale = append(stale, entry.client)
		}
		delete(p.clients, key)
	}
	p.mu.Unlock()
	for _, c := range stale {
		_ = c.Close()
	}

	// Spawn lazily outside the pool lock so other languages are not blocked.
	cli, err := p.startClient(ctx, *srv)
	if err != nil {
		return nil, nil, nil, err
	}

	var replaced *lspClient
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		_ = cli.Close()
		return nil, nil, nil, errs.New(errs.ReasonLSPUnavailable, "LSP pool is closed", nil)
	}
	// If another goroutine won the race to start the same language server, use
	// theirs and close our duplicate cleanly.
	if existing, exists := p.clients[key]; exists {
		if existing.client != nil && !existing.client.isClosed() {
			existing.inFlight++
			existing.lastUsed = p.now()
			p.mu.Unlock()
			_ = cli.Close()
			return existing, srv, p.makeRelease(existing), nil
		}
		replaced = existing.client
	}
	entry := &pooledLSPClient{
		key:      key,
		server:   *srv,
		client:   cli,
		lastUsed: p.now(),
		inFlight: 1,
	}
	p.clients[key] = entry
	p.ensureReaperLocked()
	p.mu.Unlock()
	if replaced != nil {
		_ = replaced.Close()
	}
	return entry, srv, p.makeRelease(entry), nil
}

func (p *LSPPool) makeRelease(entry *pooledLSPClient) func() {
	var once sync.Once
	return func() {
		once.Do(func() {
			p.mu.Lock()
			if entry.inFlight > 0 {
				entry.inFlight--
			}
			entry.lastUsed = p.now()
			p.mu.Unlock()
		})
	}
}

func (p *LSPPool) ensureReaperLocked() {
	if p.reaperStarted || p.closed {
		return
	}
	p.reaperStarted = true
	p.stopReaper = make(chan struct{})
	stop := p.stopReaper
	interval := p.sweepInterval
	p.reaperWG.Add(1)
	go func() {
		defer p.reaperWG.Done()
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				p.ReapIdle()
			}
		}
	}()
}

func (p *LSPPool) startClient(ctx context.Context, srv LSPServer) (*lspClient, error) {
	argv := append([]string{srv.Command}, srv.Args...)
	if srv.Wrap != nil {
		wrapped, err := srv.Wrap(argv)
		if err != nil {
			return nil, errs.New(errs.ReasonSandboxUnavailable,
				fmt.Sprintf("language server %q refused: %v", srv.Command, err),
				map[string]string{"server": filepath.Base(srv.Command)}).Wrap(err)
		}
		argv = wrapped
	} else {
		wrapped, err := wrapLSPCommand(p.sandbox, filepath.Base(srv.Command), argv)
		if err != nil {
			return nil, err
		}
		argv = wrapped
	}

	baseEnv := p.baseEnv
	if baseEnv == nil {
		baseEnv = os.Environ()
	}

	cmd := exec.Command(argv[0], argv[1:]...)
	if srv.Dir != "" {
		cmd.Dir = srv.Dir
	} else if p.workspaceRoot != "" {
		cmd.Dir = p.workspaceRoot
	}
	cmd.Env = filteredLSPEnv(baseEnv)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		return nil, errs.New(errs.ReasonLSPUnavailable,
			fmt.Sprintf("language server %q did not start", srv.Command),
			map[string]string{"server": filepath.Base(srv.Command)}).Wrap(err)
	}

	c := &lspClient{
		cmd:         cmd,
		in:          stdin,
		pending:     map[int]chan lspRPCOutcome{},
		docs:        map[string]*openedDoc{},
		diags:       map[string][]LSPDiagnostic{},
		diagVersion: map[string]int{},
		diagWaiters: map[string][]chan struct{}{},
		readDone:    make(chan struct{}),
		replyCh:     make(chan any, 64),
		replyStop:   make(chan struct{}),
		replyDone:   make(chan struct{}),
	}
	go c.replyLoop()
	go c.readLoop(bufio.NewReaderSize(stdout, 1<<20))

	initCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	rootURI := any(nil)
	var wsFolders any
	if p.workspaceRoot != "" {
		u := fileURI(p.workspaceRoot)
		rootURI = u
		wsFolders = []map[string]any{{"uri": u, "name": filepath.Base(p.workspaceRoot)}}
	}
	initParams := map[string]any{
		"processId":        os.Getpid(),
		"rootUri":          rootURI,
		"workspaceFolders": wsFolders,
		"capabilities": map[string]any{
			"textDocument": map[string]any{
				"synchronization": map[string]any{"didSave": false},
				"hover":           map[string]any{"contentFormat": []string{"markdown", "plaintext"}},
				"definition":      map[string]any{"linkSupport": true},
				"references":      map[string]any{},
				"documentSymbol":  map[string]any{"hierarchicalDocumentSymbolSupport": true},
				"publishDiagnostics": map[string]any{
					"relatedInformation": false,
				},
			},
		},
	}
	if raw, err := c.call(initCtx, "initialize", initParams); err != nil {
		_ = c.Close()
		return nil, errs.New(errs.ReasonLSPUnavailable,
			fmt.Sprintf("language server %q failed to initialize", srv.Command),
			map[string]string{"server": filepath.Base(srv.Command)}).Wrap(err)
	} else {
		var initRes struct {
			Capabilities struct {
				DiagnosticProvider any `json:"diagnosticProvider"`
			} `json:"capabilities"`
		}
		if json.Unmarshal(raw, &initRes) == nil && initRes.Capabilities.DiagnosticProvider != nil {
			c.supportsPullDiag = true
		}
	}
	if err := c.notify("initialized", map[string]any{}); err != nil {
		_ = c.Close()
		return nil, err
	}
	return c, nil
}

func lspServerKey(s LSPServer) string {
	return s.LanguageID + "\x00" + s.Command + "\x00" + strings.Join(s.Args, "\x00")
}

func fileURI(absPath string) string {
	slashed := filepath.ToSlash(absPath)
	if !strings.HasPrefix(slashed, "/") {
		slashed = "/" + slashed
	}
	return (&url.URL{Scheme: "file", Path: slashed}).String()
}

// --- Full multiplexed LSP JSON-RPC 2.0 client ---

type lspRPCOutcome struct {
	result json.RawMessage
	err    error
}

type openedDoc struct {
	version int
	hash    string
}

type lspClient struct {
	cmd *exec.Cmd
	in  io.WriteCloser

	writeMu sync.Mutex
	syncMu  sync.Mutex

	mu               sync.Mutex
	nextID           int
	pending          map[int]chan lspRPCOutcome
	docs             map[string]*openedDoc
	diags            map[string][]LSPDiagnostic
	diagVersion      map[string]int
	diagWaiters      map[string][]chan struct{}
	closed           bool
	closedErr        error
	supportsPullDiag bool

	closeOnce     sync.Once
	stopReplyOnce sync.Once
	readDone      chan struct{}
	replyCh       chan any
	replyStop     chan struct{}
	replyDone     chan struct{}
}

func (c *lspClient) stopReplies() {
	c.stopReplyOnce.Do(func() {
		if c.replyStop != nil {
			close(c.replyStop)
		}
	})
}

func (c *lspClient) replyLoop() {
	defer close(c.replyDone)
	for {
		select {
		case <-c.replyStop:
			return
		case msg := <-c.replyCh:
			_ = c.writeMessage(msg)
		}
	}
}

func (c *lspClient) isClosed() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closed || c.closedErr != nil
}

func (c *lspClient) writeMessage(v any) error {
	body, err := json.Marshal(v)
	if err != nil {
		return err
	}
	frame := fmt.Sprintf("Content-Length: %d\r\n\r\n%s", len(body), body)
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_, err = io.WriteString(c.in, frame)
	return err
}

func (c *lspClient) notify(method string, params any) error {
	return c.writeMessage(map[string]any{
		"jsonrpc": "2.0",
		"method":  method,
		"params":  params,
	})
}

func (c *lspClient) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	ch := make(chan lspRPCOutcome, 1)
	c.mu.Lock()
	if c.closed || c.closedErr != nil {
		err := c.closedErr
		if err == nil {
			err = io.EOF
		}
		c.mu.Unlock()
		return nil, err
	}
	c.nextID++
	id := c.nextID
	c.pending[id] = ch
	c.mu.Unlock()

	if err := c.writeMessage(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  method,
		"params":  params,
	}); err != nil {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return nil, err
	}

	select {
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return nil, ctx.Err()
	case out := <-ch:
		if out.err != nil {
			return nil, fmt.Errorf("lsp %s: %w", method, out.err)
		}
		return out.result, nil
	}
}

func (c *lspClient) readLoop(r *bufio.Reader) {
	defer func() {
		c.stopReplies()
		close(c.readDone)
	}()
	for {
		raw, err := readMessage(r)
		if err != nil {
			c.failPending(err)
			return
		}
		var env struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Code    int    `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(raw, &env) != nil {
			continue
		}
		// Server-initiated request (has both id and method): enqueue a null
		// reply for the dedicated reply writer goroutine so readLoop never
		// blocks on stdin while draining stdout (prevents pipe deadlock).
		if len(env.ID) > 0 && string(env.ID) != "null" && env.Method != "" {
			var idVal any
			_ = json.Unmarshal(env.ID, &idVal)
			reply := map[string]any{
				"jsonrpc": "2.0",
				"id":      idVal,
				"result":  nil,
			}
			if c.replyCh != nil {
				select {
				case c.replyCh <- reply:
				case <-c.replyStop:
				default:
				}
			}
			continue
		}
		// Notification from server.
		if env.Method != "" {
			if env.Method == "textDocument/publishDiagnostics" {
				c.handlePublishDiagnostics(env.Params)
			}
			continue
		}
		// Response to one of our numeric client requests.
		var id int
		if len(env.ID) == 0 || json.Unmarshal(env.ID, &id) != nil {
			continue
		}
		c.mu.Lock()
		ch, ok := c.pending[id]
		if ok {
			delete(c.pending, id)
		}
		c.mu.Unlock()
		if !ok {
			continue
		}
		if env.Error != nil {
			ch <- lspRPCOutcome{err: fmt.Errorf("rpc error (%d): %s", env.Error.Code, env.Error.Message)}
		} else {
			ch <- lspRPCOutcome{result: env.Result}
		}
	}
}

func (c *lspClient) handlePublishDiagnostics(params json.RawMessage) {
	var p struct {
		URI         string `json:"uri"`
		Diagnostics []struct {
			Range struct {
				Start struct{ Line, Character int } `json:"start"`
			} `json:"range"`
			Severity int    `json:"severity"`
			Message  string `json:"message"`
			Source   string `json:"source"`
		} `json:"diagnostics"`
	}
	if json.Unmarshal(params, &p) != nil || p.URI == "" {
		return
	}
	ds := make([]LSPDiagnostic, 0, len(p.Diagnostics))
	for _, d := range p.Diagnostics {
		ds = append(ds, LSPDiagnostic{
			Line:     d.Range.Start.Line + 1,
			Col:      d.Range.Start.Character + 1,
			Severity: d.Severity,
			Message:  d.Message,
			Source:   d.Source,
		})
	}
	c.mu.Lock()
	c.diags[p.URI] = ds
	c.diagVersion[p.URI]++
	waiters := c.diagWaiters[p.URI]
	delete(c.diagWaiters, p.URI)
	c.mu.Unlock()
	for _, w := range waiters {
		close(w)
	}
}

func (c *lspClient) failPending(err error) {
	if err == nil {
		err = io.EOF
	}
	c.mu.Lock()
	if c.closedErr == nil {
		c.closedErr = err
	}
	for id, ch := range c.pending {
		ch <- lspRPCOutcome{err: c.closedErr}
		delete(c.pending, id)
	}
	for uri, waiters := range c.diagWaiters {
		for _, w := range waiters {
			close(w)
		}
		delete(c.diagWaiters, uri)
	}
	c.mu.Unlock()
}

// syncDocument ensures uri is opened on the LSP server with text's exact
// content. Holding syncMu across the state transition and pipe write guarantees
// that concurrent queries on the same URI never race ahead of didOpen/didChange.
func (c *lspClient) syncDocument(uri, langID, text string, wantDiagWaiter bool) (changed bool, waiter chan struct{}, err error) {
	c.syncMu.Lock()
	defer c.syncMu.Unlock()

	sum := sha256.Sum256([]byte(text))
	hash := hex.EncodeToString(sum[:])

	c.mu.Lock()
	if c.closedErr != nil {
		err = c.closedErr
		c.mu.Unlock()
		return false, nil, err
	}
	if c.closed {
		c.mu.Unlock()
		return false, nil, io.EOF
	}
	doc, opened := c.docs[uri]
	if opened && doc.hash == hash {
		c.mu.Unlock()
		return false, nil, nil
	}
	var w chan struct{}
	if wantDiagWaiter {
		w = make(chan struct{})
		c.diagWaiters[uri] = append(c.diagWaiters[uri], w)
	}
	version := 1
	if opened {
		version = doc.version + 1
	}
	c.mu.Unlock()

	if !opened {
		err = c.notify("textDocument/didOpen", map[string]any{
			"textDocument": map[string]any{
				"uri":        uri,
				"languageId": langID,
				"version":    version,
				"text":       text,
			},
		})
	} else {
		err = c.notify("textDocument/didChange", map[string]any{
			"textDocument":   map[string]any{"uri": uri, "version": version},
			"contentChanges": []map[string]any{{"text": text}},
		})
	}
	if err != nil {
		if w != nil {
			c.mu.Lock()
			c.removeDiagWaiterLocked(uri, w)
			c.mu.Unlock()
		}
		return true, nil, err
	}

	c.mu.Lock()
	if opened {
		c.docs[uri].version = version
		c.docs[uri].hash = hash
	} else {
		c.docs[uri] = &openedDoc{version: 1, hash: hash}
	}
	c.mu.Unlock()
	return true, w, nil
}

func (c *lspClient) removeDiagWaiterLocked(uri string, target chan struct{}) {
	waiters := c.diagWaiters[uri]
	for i, w := range waiters {
		if w == target {
			waiters = append(waiters[:i], waiters[i+1:]...)
			if len(waiters) == 0 {
				delete(c.diagWaiters, uri)
			} else {
				c.diagWaiters[uri] = waiters
			}
			return
		}
	}
}

func (c *lspClient) diagnostics(ctx context.Context, uri, langID, text string) ([]LSPDiagnostic, error) {
	c.mu.Lock()
	supportsPull := c.supportsPullDiag
	c.mu.Unlock()

	changed, waiter, err := c.syncDocument(uri, langID, text, !supportsPull)
	if err != nil {
		return nil, err
	}
	if supportsPull {
		if ds, ok := c.pullDiagnostics(ctx, uri); ok {
			return ds, nil
		}
	}
	if changed && waiter != nil {
		select {
		case <-waiter:
		case <-ctx.Done():
			c.mu.Lock()
			c.removeDiagWaiterLocked(uri, waiter)
			c.mu.Unlock()
		}
	} else if !supportsPull {
		// If a prior non-diagnostic query already opened this document and the
		// server's initial publishDiagnostics notification is still in flight,
		// register a waiter atomically when no push has arrived yet.
		c.mu.Lock()
		_, hasPush := c.diags[uri]
		var pending chan struct{}
		if !hasPush && !c.closed && c.closedErr == nil {
			pending = make(chan struct{})
			c.diagWaiters[uri] = append(c.diagWaiters[uri], pending)
		}
		c.mu.Unlock()
		if pending != nil {
			select {
			case <-pending:
			case <-ctx.Done():
				c.mu.Lock()
				c.removeDiagWaiterLocked(uri, pending)
				c.mu.Unlock()
			}
		}
	}
	c.mu.Lock()
	closedErr := c.closedErr
	closed := c.closed
	got, hasPush := c.diags[uri]
	c.mu.Unlock()
	if closedErr != nil {
		return nil, closedErr
	}
	if closed {
		return nil, io.EOF
	}
	if hasPush {
		return append([]LSPDiagnostic(nil), got...), nil
	}
	return nil, nil
}

func (c *lspClient) pullDiagnostics(ctx context.Context, uri string) ([]LSPDiagnostic, bool) {
	raw, err := c.call(ctx, "textDocument/diagnostic", map[string]any{
		"textDocument": map[string]any{"uri": uri},
	})
	if err != nil {
		return nil, false
	}
	var report struct {
		Items []struct {
			Range struct {
				Start struct{ Line, Character int } `json:"start"`
			} `json:"range"`
			Severity int    `json:"severity"`
			Message  string `json:"message"`
			Source   string `json:"source"`
		} `json:"items"`
	}
	if json.Unmarshal(raw, &report) != nil {
		return nil, false
	}
	ds := make([]LSPDiagnostic, 0, len(report.Items))
	for _, d := range report.Items {
		ds = append(ds, LSPDiagnostic{
			Line:     d.Range.Start.Line + 1,
			Col:      d.Range.Start.Character + 1,
			Severity: d.Severity,
			Message:  d.Message,
			Source:   d.Source,
		})
	}
	return ds, true
}

func (c *lspClient) Close() error {
	c.closeOnce.Do(func() {
		// Best-effort graceful LSP shutdown with a bounded wall-clock cap so a
		// wedged stdin pipe or busy writeMu can never stall Close().
		shutDone := make(chan struct{})
		go func() {
			defer close(shutDone)
			shutCtx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
			defer cancel()
			_, _ = c.call(shutCtx, "shutdown", nil)
			_ = c.notify("exit", nil)
		}()
		select {
		case <-shutDone:
		case <-time.After(450 * time.Millisecond):
		}

		c.mu.Lock()
		c.closed = true
		c.mu.Unlock()

		c.stopReplies()
		_ = c.in.Close()

		if c.cmd != nil {
			waitDone := make(chan struct{})
			go func() {
				_ = c.cmd.Wait()
				close(waitDone)
			}()
			select {
			case <-waitDone:
			case <-time.After(400 * time.Millisecond):
				if c.cmd.Process != nil {
					_ = syscall.Kill(-c.cmd.Process.Pid, syscall.SIGKILL)
					_ = c.cmd.Process.Kill()
				}
				<-waitDone
			}
		}
		<-c.readDone
		if c.replyDone != nil {
			<-c.replyDone
		}
		<-shutDone
	})
	return nil
}

// --- Legacy single-shot lspConn (used by LSPServer.Diagnose, EDIT-8) ---

type lspConn struct {
	w        io.Writer
	r        *bufio.Reader
	mu       sync.Mutex
	diags    map[string][]LSPDiagnostic
	gotDiags chan struct{}
	once     sync.Once
}

func (c *lspConn) send(v map[string]any) error {
	body, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(c.w, "Content-Length: %d\r\n\r\n%s", len(body), body)
	return err
}

func (c *lspConn) request(id int, method string, params any) error {
	return c.send(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
}

func (c *lspConn) notify(method string, params any) error {
	return c.send(map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
}

func (c *lspConn) readLoop(uri string) {
	for {
		msg, err := readMessage(c.r)
		if err != nil {
			return
		}
		var m struct {
			Method string `json:"method"`
			Params struct {
				URI         string `json:"uri"`
				Diagnostics []struct {
					Range struct {
						Start struct{ Line, Character int } `json:"start"`
					} `json:"range"`
					Severity int    `json:"severity"`
					Message  string `json:"message"`
					Source   string `json:"source"`
				} `json:"diagnostics"`
			} `json:"params"`
		}
		if json.Unmarshal(msg, &m) != nil {
			continue
		}
		if m.Method != "textDocument/publishDiagnostics" {
			continue
		}
		var ds []LSPDiagnostic
		for _, d := range m.Params.Diagnostics {
			ds = append(ds, LSPDiagnostic{
				Line: d.Range.Start.Line + 1, Col: d.Range.Start.Character + 1,
				Severity: d.Severity, Message: d.Message, Source: d.Source,
			})
		}
		c.mu.Lock()
		c.diags[m.Params.URI] = ds
		c.mu.Unlock()
		if m.Params.URI == uri {
			c.once.Do(func() { close(c.gotDiags) })
		}
	}
}

func (c *lspConn) diagnosticsFor(uri string) []LSPDiagnostic {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.diags[uri]
}

// readMessage reads one Content-Length-framed JSON-RPC message body.
func readMessage(r *bufio.Reader) ([]byte, error) {
	length := -1
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return nil, err
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			break // end of headers
		}
		if strings.HasPrefix(strings.ToLower(line), "content-length:") {
			n, err := strconv.Atoi(strings.TrimSpace(line[len("content-length:"):]))
			if err != nil {
				return nil, err
			}
			length = n
		}
	}
	if length < 0 {
		return nil, fmt.Errorf("message had no Content-Length")
	}
	if length > maxLSPMessageBytes {
		return nil, fmt.Errorf("message Content-Length %d exceeds limit %d", length, maxLSPMessageBytes)
	}
	body := make([]byte, length)
	if _, err := io.ReadFull(r, body); err != nil {
		return nil, err
	}
	return body, nil
}
