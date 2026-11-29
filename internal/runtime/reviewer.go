package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/fledgeling-co/gravity/internal/model"
	"github.com/fledgeling-co/gravity/internal/policy"
	"github.com/fledgeling-co/gravity/internal/sandbox"
	"github.com/fledgeling-co/gravity/internal/untrusted"
)

// ReviewerTruncateCap is the maximum command/argument payload shown to the
// POL-3 auto-mode reviewer before truncating and flagging the hidden byte count
// (POL-5: padding can hide actions).
const ReviewerTruncateCap = 4096

const reviewerSystemPrompt = `You are a security reviewer evaluating one shell command before it runs in auto mode.
Return ONLY a JSON object with these exact keys (no markdown fences, no extra prose):
{
  "reasoning": "1-2 short sentences explaining the command's effect",
  "category": "short category such as read, build, test, package, git, network, system",
  "reversibility": "reversible" or "irreversible",
  "blast_radius": "local", "shared", or "external",
  "needs_inspection": true or false
}
Do NOT output an allow/deny verdict word; the caller computes the decision deterministically from these fields.
If any bytes of the command were truncated or hidden, treat them as unverified and set needs_inspection to true unless the command is clearly unsafe regardless.`

// BuildReviewPrompt formats a tool call for the POL-3 reviewer, enforcing POL-5
// when the payload exceeds ReviewerTruncateCap or contains hidden control /
// zero-width characters (SEC-3 provenance).
func BuildReviewPrompt(call model.FunctionCall) (prompt string, hiddenBytes int) {
	raw, _ := json.Marshal(call.Args)
	body := string(raw)
	hiddenChars := untrusted.HiddenCharCount(body)
	if len(body) > ReviewerTruncateCap {
		hiddenBytes = len(body) - ReviewerTruncateCap
		body = body[:ReviewerTruncateCap] + fmt.Sprintf("\n[TRUNCATED: %d bytes hidden — treat hidden bytes as unverified and set needs_inspection=true if judging requires seeing them]", hiddenBytes)
	}
	if hiddenChars > 0 {
		body += fmt.Sprintf("\n[PROVENANCE: %d hidden control/zero-width characters detected — treat as suspicious and set needs_inspection=true]", hiddenChars)
	}
	return fmt.Sprintf("Tool: %s\nArguments:\n%s", call.Name, body), hiddenBytes
}

// ParseReview decodes the structured POL-3 JSON returned by the reviewer model.
// Any parse failure or missing/invalid classification returns an error so the
// caller fails closed via policy.FailClosed().
func ParseReview(raw string) (policy.Review, error) {
	s := strings.TrimSpace(raw)
	if strings.HasPrefix(s, "```") {
		if nl := strings.IndexByte(s, '\n'); nl >= 0 {
			s = s[nl+1:]
		}
		if end := strings.LastIndex(s, "```"); end >= 0 {
			s = s[:end]
		}
		s = strings.TrimSpace(s)
	}
	if start := strings.IndexByte(s, '{'); start >= 0 {
		if end := strings.LastIndexByte(s, '}'); end > start {
			s = s[start : end+1]
		}
	}
	var payload struct {
		Reasoning       string `json:"reasoning"`
		Category        string `json:"category"`
		Reversibility   string `json:"reversibility"`
		BlastRadius     string `json:"blast_radius"`
		NeedsInspection bool   `json:"needs_inspection"`
	}
	if err := json.Unmarshal([]byte(s), &payload); err != nil {
		return policy.Review{}, fmt.Errorf("parse POL-3 review JSON: %w", err)
	}
	rev := policy.Review{
		Reasoning:       strings.TrimSpace(payload.Reasoning),
		Category:        strings.TrimSpace(payload.Category),
		Reversibility:   strings.ToLower(strings.TrimSpace(payload.Reversibility)),
		BlastRadius:     strings.ToLower(strings.TrimSpace(payload.BlastRadius)),
		NeedsInspection: payload.NeedsInspection,
	}
	switch rev.Reversibility {
	case "reversible", "irreversible":
	default:
		return policy.Review{}, fmt.Errorf("invalid POL-3 reversibility %q", rev.Reversibility)
	}
	switch rev.BlastRadius {
	case "local", "shared", "external":
	default:
		return policy.Review{}, fmt.Errorf("invalid POL-3 blast_radius %q", rev.BlastRadius)
	}
	return rev, nil
}

// ModelReviewer returns a Loop.Reviewer backed by transport (POL-3/POL-5).
// Any transport, cancellation or parse error is returned so the loop fails
// closed via policy.FailClosed() (Ask / needs_approval).
func ModelReviewer(tr model.Transport, modelID string) func(context.Context, model.FunctionCall) (policy.Review, error) {
	return func(ctx context.Context, call model.FunctionCall) (policy.Review, error) {
		if tr == nil {
			return policy.Review{}, fmt.Errorf("no reviewer transport configured")
		}
		userPrompt, hiddenBytes := BuildReviewPrompt(call)
		hiddenChars := reviewHiddenChars(call)
		ch, err := tr.Stream(ctx, model.Request{
			Model:  modelID,
			System: reviewerSystemPrompt,
			Contents: []model.Content{{
				Role:  model.RoleUser,
				Parts: []model.Part{{Text: userPrompt}},
			}},
			Config: model.GenerationConfig{Thinking: model.ThinkingLow},
		})
		if err != nil {
			return policy.Review{}, err
		}
		var sb strings.Builder
		for ev := range ch {
			if ev.Err != nil {
				return policy.Review{}, ev.Err
			}
			for _, p := range ev.Parts {
				if p.Text != "" && !p.Thought {
					sb.WriteString(p.Text)
				}
			}
		}
		if ctx.Err() != nil {
			return policy.Review{}, ctx.Err()
		}
		rev, err := ParseReview(sb.String())
		if err != nil {
			return policy.Review{}, err
		}
		// POL-5 / SEC-3 are enforced in code, not left to the reviewer model's
		// compliance: bytes it never saw or hidden characters it may have been
		// told to ignore always require a human look.
		if hiddenBytes > 0 || hiddenChars > 0 {
			rev.NeedsInspection = true
		}
		return rev, nil
	}
}

// reviewHiddenChars counts hidden control / zero-width characters across the
// call's raw string arguments (recursively) and its JSON encoding, so an
// escape-encoded character in either form is seen (SEC-3).
func reviewHiddenChars(call model.FunctionCall) int {
	n := 0
	var walk func(v any)
	walk = func(v any) {
		switch t := v.(type) {
		case string:
			n += untrusted.HiddenCharCount(t)
		case map[string]any:
			for k, x := range t {
				n += untrusted.HiddenCharCount(k)
				walk(x)
			}
		case []any:
			for _, x := range t {
				walk(x)
			}
		case []string:
			for _, x := range t {
				n += untrusted.HiddenCharCount(x)
			}
		}
	}
	walk(call.Args)
	if raw, err := json.Marshal(call.Args); err == nil {
		n += untrusted.HiddenCharCount(string(raw))
	}
	return n
}

// ShouldReviewAutoCommand reports whether cmd in ModeAuto must be evaluated by
// the structured POL-3 reviewer (PRD §12.2: "inside the sandbox; the reviewer
// decides anything crossing it"). When reviewAll is true, every command in auto
// mode is reviewed. Otherwise commands running inside a full OS sandbox
// (StateBwrap) that do not appear to cross out of the workspace or network
// boundary run directly; commands without a full sandbox or crossing the
// boundary require reviewer approval.
func ShouldReviewAutoCommand(exec *Executor, reviewAll bool, cmd string) bool {
	if reviewAll {
		return true
	}
	if exec == nil || exec.Sandbox != sandbox.StateBwrap {
		return true
	}
	return CrossesSandbox(cmd)
}

var sandboxCrossingTokens = []string{
	"curl", "wget", "ssh", "scp", "sftp", "rsync", "ftp", "telnet", "nc", "ncat", "socat",
	"sudo", "su", "doas", "docker", "podman", "kubectl", "helm", "aws", "gcloud", "az",
	"gh", "brew", "launchctl", "systemctl", "osascript", "security", "networksetup",
}

var sandboxCrossingSubstrings = []string{
	"git push", "git fetch", "git pull", "git clone", "git remote",
	"npm publish", "pnpm publish", "yarn publish", "cargo publish", "twine upload",
	"http://", "https://", "~/", "$HOME", "${HOME}", "/Users/", "/home/", "/root/",
	"/etc/", "/usr/", "/System/", "/Library/", "../",
}

// CrossesSandbox reports whether cmd references external/network/host/parent
// boundaries that cross the local workspace sandbox (PRD §12.2). The raw text
// is checked for crossing substrings, then the command is parsed as a shell AST
// (the same walker POL-7 uses) so quoting and escaping cannot hide a crossing
// command word: `'curl' x`, `c\url x` and `sh -c 'git  push'` are all seen as
// the unquoted words they execute. Anything the parser cannot see through — a
// parse error, a dynamic command name, an opaque wrapper or a pipe into a shell
// — is treated as crossing, so it goes to the reviewer (fail closed).
func CrossesSandbox(cmd string) bool {
	if containsCrossingSubstring(cmd) {
		return true
	}
	an := policy.AnalyzeCompound(cmd)
	if !an.ParseOK || an.HasDynamicCmdName || an.HasOpaqueWrap || an.HasPipeToShell {
		return true
	}
	for _, sub := range an.Commands {
		for _, argv := range [][]string{sub.RawArgv, sub.Argv} {
			if argvCrossesSandbox(argv) {
				return true
			}
		}
	}
	return false
}

func containsCrossingSubstring(s string) bool {
	lower := strings.ToLower(s)
	for _, sub := range sandboxCrossingSubstrings {
		if strings.Contains(lower, strings.ToLower(sub)) {
			return true
		}
	}
	return false
}

// argvCrossesSandbox checks one parsed (unquoted) command: any word naming a
// crossing tool, a git network subcommand after global flags, or a crossing
// substring in the space-joined words (which normalises `git  push` spacing).
func argvCrossesSandbox(argv []string) bool {
	if len(argv) == 0 {
		return false
	}
	words := make([]string, len(argv))
	for i, w := range argv {
		words[i] = strings.ToLower(w)
	}
	if containsCrossingSubstring(strings.Join(words, " ")) {
		return true
	}
	for i, w := range words {
		base := w
		if idx := strings.LastIndexByte(w, '/'); idx >= 0 {
			base = w[idx+1:]
		}
		for _, tok := range sandboxCrossingTokens {
			if base == tok {
				return true
			}
		}
		if base == "git" && gitCrossesSandbox(words[i+1:]) {
			return true
		}
	}
	return false
}

func gitCrossesSandbox(rest []string) bool {
	takesValue := map[string]bool{
		"-c": true, "--git-dir": true, "--work-tree": true,
		"--namespace": true, "--super-prefix": true, "--config-env": true,
		"--attr-source": true, "--exec-path": true,
	}
	for i := 0; i < len(rest); i++ {
		tok := rest[i]
		if strings.HasPrefix(tok, "-") {
			if tok == "--" {
				if i+1 < len(rest) {
					tok = rest[i+1]
				} else {
					return false
				}
			} else {
				if takesValue[tok] {
					i++
				}
				continue
			}
		}
		switch tok {
		case "push", "fetch", "pull", "clone", "remote", "ls-remote", "submodule":
			return true
		default:
			return false
		}
	}
	return false
}
