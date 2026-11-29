package runtime

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"sync"
	"time"

	"github.com/fledgeling-co/gravity/internal/gemapi"
	"github.com/fledgeling-co/gravity/internal/model"
	"github.com/fledgeling-co/gravity/internal/sandbox"
	"github.com/fledgeling-co/gravity/internal/workspace"
)

// Media tools (gemini_tts / music / video / transcribe, GAPI-1a) shell out to the
// external gemini-api CLI with model-supplied arguments. They are model commands
// in every sense the sandbox rules care about, so they obey the same boundary as
// run_command: refused when no sandbox is available and none was waived (SBX-5),
// run from the workspace root under the OS sandbox (SBX-1..3), bound to the
// turn's context, and every path-looking argument is checked against WS-5
// containment, the SBX-3 credential read-deny, the SBX-2 write-deny and the WS-6
// secret-file rule before the CLI ever sees it.
//
// The CLI must reach the Gemini API, and the sandbox has no OS network (SBX-4).
// Instead of opening the sandbox, each media call starts its own loopback
// allowlist proxy that forwards to exactly the Gemini API host (the user's deny
// rules still win), and the Seatbelt profile opens only that proxy's port.

// mediaOutputCap bounds how much CLI output is held in memory; the model-facing
// result is capped again at 32 KB by capResult (TOOL-4).
const mediaOutputCap = 4 << 20

// mediaProxyHost is the only host a sandboxed media CLI may reach.
func mediaProxyHost() (string, error) {
	u, err := url.Parse(model.GeminiAPIHost)
	if err != nil || u.Hostname() == "" {
		return "", fmt.Errorf("invalid Gemini API host %q", model.GeminiAPIHost)
	}
	return u.Hostname(), nil
}

func (e *Executor) runGemAPIMedia(ctx context.Context, name string, args map[string]any) ToolResult {
	if e.CommandRefusal != nil {
		return errResult("%v", e.CommandRefusal)
	}
	tool := strings.TrimPrefix(name, "gemini_")
	cliArgs, err := mediaArgs(args)
	if err != nil {
		return errResult("%s: %v", name, err)
	}
	cmd, cleanup, err := e.mediaCommand(ctx, tool, cliArgs)
	if err != nil {
		return errResult("%s: %v", name, err)
	}
	defer cleanup()
	out := &cappedBuffer{max: mediaOutputCap}
	cmd.Stdout = out
	cmd.Stderr = out
	runErr := cmd.Run()
	text := out.String()
	if ctx.Err() != nil {
		return errResult("%s cancelled: %v\n%s", name, ctx.Err(), text)
	}
	if runErr != nil {
		return errResult("%s failed: %v\n%s", name, runErr, text)
	}
	return ToolResult{Output: text}
}

// mediaArgs extracts the CLI argument list; a non-string element is a malformed
// call, not something to drop silently.
func mediaArgs(args map[string]any) ([]string, error) {
	raw, ok := args["args"]
	if !ok || raw == nil {
		return nil, nil
	}
	list, ok := raw.([]any)
	if !ok {
		return nil, fmt.Errorf("args must be an array of strings")
	}
	out := make([]string, 0, len(list))
	for i, a := range list {
		s, ok := a.(string)
		if !ok {
			return nil, fmt.Errorf("args[%d] must be a string", i)
		}
		out = append(out, s)
	}
	return out, nil
}

// mediaCommand builds the sandboxed, context-bound media CLI command. The
// returned cleanup stops the per-call allowlist proxy and must always be called.
func (e *Executor) mediaCommand(ctx context.Context, tool string, cliArgs []string) (*exec.Cmd, func(), error) {
	noop := func() {}
	if e.WS == nil {
		return nil, noop, errors.New("workspace is not initialized")
	}
	if err := e.checkMediaArgs(cliArgs); err != nil {
		return nil, noop, err
	}
	bin, _ := gemapi.CLIAvailable(e.GemAPIBin)
	// SpawnMediaContext validates the tool allowlist, the CLI and the API key and
	// builds the scrubbed credential environment (GAPI-1a).
	base, err := gemapi.SpawnMediaContext(ctx, bin, tool, e.GemAPIKey, cliArgs)
	if err != nil {
		return nil, noop, err
	}
	argv := append([]string(nil), base.Args...)
	env := append([]string(nil), base.Env...)
	cleanup := noop

	switch e.Sandbox {
	case sandbox.StateBwrap:
		if goruntime.GOOS != "darwin" {
			// bubblewrap always unshares the network namespace, so the loopback
			// allowlist proxy is unreachable and the CLI could never reach the API.
			return nil, noop, errors.New("media tools need the Gemini API, which the Linux bubblewrap sandbox cannot reach (it has no network namespace access); run with an explicit --no-sandbox or use the native gemini_* tools")
		}
		host, herr := mediaProxyHost()
		if herr != nil {
			return nil, noop, herr
		}
		np := sandbox.NetworkPolicy{
			AllowHosts: []string{host},
			DenyHosts:  append([]string(nil), e.Network.DenyHosts...), // deny wins (POL-1)
		}
		proxy, perr := sandbox.StartProxy(np)
		if perr != nil {
			return nil, noop, fmt.Errorf("start the Gemini API allowlist proxy: %w", perr)
		}
		cleanup = func() { _ = proxy.Close() }
		np.ProxyAddr = proxy.Addr
		var (
			wrapped []string
			inProc  bool
		)
		if extras := e.extraDirs(); len(extras) > 0 {
			wrapped, inProc, err = sandbox.WrapCommandWithExtraDirs(e.Sandbox, e.WS.Root, append([]string(nil), extras...), e.Home, np, argv)
		} else {
			wrapped, inProc, err = sandbox.WrapCommand(e.Sandbox, e.WS.Root, e.Home, np, argv)
		}
		if err != nil {
			cleanup()
			return nil, noop, err
		}
		if inProc {
			cleanup()
			return nil, noop, errors.New("in-process Landlock sandbox (StatePartial) is not implemented on this build; refusing to run unwrapped (SBX-5)")
		}
		argv = wrapped
		cacheBase := filepath.Join(os.TempDir(), "gravity-sandbox-cache")
		env = append(env, np.ProxyEnv()...)
		env = append(env, "XDG_CACHE_HOME="+cacheBase)
	case sandbox.StatePartial:
		return nil, noop, errors.New("in-process Landlock sandbox (StatePartial) is not implemented on this build; refusing to run unwrapped (SBX-5)")
	case sandbox.StateHostDeclared, sandbox.StateNone:
		// The host declared its own boundary, or the user explicitly waived the
		// sandbox (an unwaived absence is CommandRefusal, checked by the caller).
	default:
		return nil, noop, fmt.Errorf("cannot run a media tool under sandbox state %q", e.Sandbox)
	}

	// Rebuild from the wrapped argv so cmd.Path names the wrapper (sandbox-exec),
	// not the CLI binary that SpawnMediaContext resolved.
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Env = env
	cmd.Dir = e.WS.Root
	cmd.WaitDelay = 5 * time.Second // a child holding the output pipes cannot outlive cancellation
	setMediaProcGroup(cmd)
	return cmd, cleanup, nil
}

// checkMediaArgs validates every argument that names (or could name) a file.
// The CLI's flags are its own, so a value is treated as a path when it contains a
// separator, starts with "." or "~", is a file:// URL, or names an existing
// entry relative to the workspace root; anything else (prompt text, numbers,
// flag names) passes through untouched.
func (e *Executor) checkMediaArgs(args []string) error {
	for _, a := range args {
		if strings.ContainsRune(a, 0) {
			return fmt.Errorf("argument %q contains a NUL byte", a)
		}
		v := a
		if strings.HasPrefix(a, "-") {
			if i := strings.IndexByte(a, '='); i >= 0 {
				v = a[i+1:]
			} else if !strings.HasPrefix(a, "--") && len(a) > 2 {
				// Short flag with an attached value (e.g. `-o/etc/passwd`, `-i.env`).
				v = a[2:]
			} else if strings.ContainsAny(a, `/\~`) {
				// Unusual flag token containing path syntax: inspect it as a path too.
				v = a
			} else {
				continue // a bare flag
			}
		}
		if v == "" {
			continue
		}
		if scheme, rest, ok := strings.Cut(v, "://"); ok && !strings.ContainsAny(scheme, `/\`) {
			switch strings.ToLower(scheme) {
			case "http", "https":
				continue // network reach is bounded by the allowlist proxy
			case "file":
				v = rest
			default:
				return fmt.Errorf("argument %q uses an unsupported URL scheme %q", a, scheme)
			}
		}
		if !e.looksLikeMediaPath(v) {
			continue
		}
		if strings.HasPrefix(v, "~") {
			return fmt.Errorf("argument %q: home-relative paths are not allowed; pass a workspace path (WS-5)", a)
		}
		real, err := e.resolvePath(v)
		if err != nil {
			return fmt.Errorf("argument %q: %w", a, err)
		}
		if secret, _, _ := e.secretMeta(v); secret {
			return fmt.Errorf("argument %q names a secret-bearing file, which is never sent off-box (WS-6)", a)
		}
		if sandbox.WriteDenied(v) || sandbox.WriteDenied(real) {
			return fmt.Errorf("argument %q names a path that is always protected (SBX-2)", a)
		}
	}
	return nil
}

func (e *Executor) looksLikeMediaPath(v string) bool {
	if strings.ContainsAny(v, `/\`) || strings.HasPrefix(v, ".") || strings.HasPrefix(v, "~") {
		return true
	}
	if sandbox.WriteDenied(v) || workspace.IsSecretFile(filepath.Base(v)) {
		return true
	}
	if e.WS == nil {
		return false
	}
	_, err := os.Lstat(filepath.Join(e.WS.Root, v))
	return err == nil
}

// cappedBuffer is a concurrency-safe output sink that keeps at most max bytes
// and records how much it dropped, so a runaway child cannot exhaust memory.
type cappedBuffer struct {
	mu      sync.Mutex
	max     int
	buf     []byte
	dropped int64
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	room := b.max - len(b.buf)
	if room > 0 {
		n := len(p)
		if n > room {
			n = room
		}
		b.buf = append(b.buf, p[:n]...)
		b.dropped += int64(len(p) - n)
	} else {
		b.dropped += int64(len(p))
	}
	return len(p), nil
}

func (b *cappedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.dropped == 0 {
		return string(b.buf)
	}
	return string(b.buf) + fmt.Sprintf("\n…(%d bytes of output dropped past the %d-byte capture cap)", b.dropped, b.max)
}
