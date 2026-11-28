# Gravity Security & Sandboxing Model

Gravity treats every model-generated command, file edit, web fetch, hook output, and MCP response as **untrusted** until verified by deterministic Go code and kernel-level OS boundaries.

---

## 1. End-to-end tool execution flow

```mermaid
sequenceDiagram
    participant M as Model (Gemini)
    participant L as Agent Loop
    participant P as Policy + POL-3 Reviewer
    participant H as Sandboxed pre_tool Hook
    participant S as OS Sandbox (Seatbelt / bwrap)
    participant X as Loopback Allowlist Proxy
    participant R as Unified Redactor & Provenance

    M->>L: functionCall (run_command / edit / mcp)
    L->>P: Evaluate deny-wins rules + POL-4 destructive check
    alt Destructive or Outside Sandbox in Auto Mode
        P->>P: Unwrap sh -c / eval / git -C flags + POL-3 JSON Review
    end
    alt Denied or Needs Approval (Headless)
        P-->>L: Refusal or needs_approval (Exit 5)
    else Allowed
        L->>H: Run pre_tool hook (10s timeout, sandboxed)
        H-->>L: Exit 0 (allow) or non-zero (block with reason)
        L->>S: Execute command / MCP child inside kernel sandbox
        Note over S: Write: workspace + temp only<br/>Deny write: .git/hooks, .git/config, .gravity/, .mcp.json<br/>Deny read: ~/.ssh, ~/.aws, ~/.config/gcloud, keychains<br/>OS network: disabled except loopback proxy port
        S->>X: Outbound HTTP / HTTPS CONNECT (if allowed host)
        X-->>S: Forwarded or 403 Forbidden (logged)
        S-->>R: Raw stdout/stderr
        R->>R: Rescan workspace .env secrets + redact + cap 32 KB
        R->>R: Neutralize framing tags + ANSI-safe HiddenCharCount
        R-->>M: <untrusted_context> + [PROVENANCE] (if hidden chars)
    end
```

---

## 2. Kernel sandboxing (`SBX-1..6`)

Every model-issued shell command, stdio MCP server (`SBX-6`), plugin hook, and LSP diagnostics subprocess runs inside an OS sandbox by default:

| Boundary | macOS (`sandbox-exec` Seatbelt) | Linux (`bubblewrap`) |
|---|---|---|
| **Writable filesystem** | Workspace root + per-run temp dir (incl. temp `GOCACHE`/`XDG_CACHE_HOME` so toolchains work under read-only `$HOME`) | Bind-mounted workspace + `/tmp` |
| **Write-denied inside workspace** | `.git/hooks`, `.git/config`, `.gravity/`, `.mcp.json` (raw SBPL regex literals + explicit literal denies, verified by live escape tests) | Read-only overlays / in-process `writeGuard` |
| **Read-denied credentials** | `~/.ssh`, `~/.aws`, `~/.config/gcloud`, OS keychains, shell history | Excluded from mount namespace |
| **Network** | All outbound network denied except the single loopback port of Gravity's allowlist proxy | Network namespace unshared (`--unshare-net`) |
| **Environment** | Allowlisted env; ambient `GEMINI_API_KEY` and Gravity credentials stripped from stdio MCP children | Same allowlist & stripping |

### Fail-closed guarantee (`SBX-5`)
If the OS sandbox cannot be applied — including on platforms where in-process partial Landlock (`StatePartial`) is unavailable — Gravity **refuses to execute commands unwrapped** (`SANDBOX_UNAVAILABLE`) while keeping read-only inspection (`view_file`, `grep_search`, `plan` mode) working. Running unsandboxed requires an explicit, logged `--no-sandbox` or `--host-is-sandboxed` flag.

### Loopback HTTP/`CONNECT` allowlist proxy (`SBX-4`)
- Uses a shared pooled `http.Transport` cleaned up on `Proxy.Close()`.
- Enforces deny-wins host/port normalization (case-insensitive, trailing dots, IPv6 brackets, port-specific denies).
- Coordinates `CONNECT` tunnels with half-closed `CloseWrite()` + `sync.WaitGroup` draining so buffered TLS/HTTP responses are never truncated.

---

## 3. Unified secret redaction & value-preserving `.env` edits (`WS-6`, `SEC-1..2`)

Rather than refusing `.env` files outright (which breaks legitimate config work) or letting secrets leak into prompts:

1. **One redaction path everywhere:** `view_file`, `grep_search`, `run_command` (including a post-command workspace secret rescan so secrets written by a command are scrubbed from that same command's output), session JSONL logs, diagnostic logs, and `gty doctor --bundle` share one redactor.
2. **Fail-closed secret classification:** In `.env` and secret-bearing files, every value except plainly benign primitives (`true`/`false`, small ports, `localhost` URLs) becomes `<redacted:secret>`. Raw key files (`.pem`, `.key`, `id_ed25519`) cannot be edited.
3. **Value-preserving edits:** Edits to `.env` apply against the redacted view and rehydrate untouched real values from disk before atomic write, ensuring a `<redacted:secret>` placeholder never overwrites a real credential.
4. **No secrets in config (`CFG-5`):** `gty config set` rejects secret-shaped values (`SECRET_IN_CONFIG`) and directs users to OS keychain storage via `gty auth login`.

---

## 4. Untrusted repository & policy boundaries (`POL-1..6`)

- **No auto-loaded repo MCP servers:** `.gravity/mcp.json` inside a checked-out repository is automatically ignored; MCP servers load exclusively from trusted user config (`~/.config/gravity/mcp.json`).
- **Deny-wins, repo-narrows-user:** Repository `.gravity/policy.json` rules can only restrict user policy, never broaden it. Repository settings cannot disable or raise user spend ceilings (`budget.dollars: -1` rejected).
- **Recursive destructive-command analysis (`POL-4`):** Before auto-mode execution or approval, Gravity recursively unwraps `sh -c`, `bash -c`, `eval`, and git global flags (`-C`, `-c`, `--git-dir`) so destructive commands (`rm -rf`, `git push --force`, `git reset --hard`, `git rebase`) cannot hide behind wrappers.
- **Symlink boundary enforcement (`WS-5`):** `view_file`, `edit`, `write_to_file`, `grep_search`, `find_by_name`, and `list_dir` resolve symlinks through `Workspace.Resolve` and refuse any target escaping the workspace or touching denied credential paths (`PATH_OUTSIDE_WORKSPACE`).

---

## 5. Prompt-injection framing & ANSI-safe provenance (`SEC-3`, `POL-5`)

- **Untrusted wrapping:** Tool outputs, web results, MCP results, and hook stdout arrive inside `<untrusted_context>` blocks with forged closing/system tags neutralized; pasted TUI text arrives inside randomized `<pasted_content id="...">` blocks.
- **Hidden-character provenance:** `untrusted.HiddenCharCount` strips normal ANSI CSI/OSC terminal color sequences (preventing false positives on colored test output) before counting suspicious zero-width, bidi-override, and control characters — surfacing `[PROVENANCE: N hidden ...]` warnings to both the model and the `POL-3` auto-mode reviewer.
- **CI-gated corpus:** An automated prompt-injection test set runs in CI and asserts a **100%** catch rate (`docs/security-injection.md`).
