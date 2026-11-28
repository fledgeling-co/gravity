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
		userPrompt, _ := BuildReviewPrompt(call)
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
		return ParseReview(sb.String())
	}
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
// boundaries that cross the local workspace sandbox (PRD §12.2).
func CrossesSandbox(cmd string) bool {
	lower := strings.ToLower(cmd)
	for _, sub := range sandboxCrossingSubstrings {
		if strings.Contains(lower, strings.ToLower(sub)) {
			return true
		}
	}
	fields := strings.FieldsFunc(lower, func(r rune) bool {
		switch r {
		case ' ', '\t', '\n', ';', '|', '&', '(', ')', '`':
			return true
		}
		return false
	})
	for i, f := range fields {
		base := f
		if idx := strings.LastIndexByte(f, '/'); idx >= 0 {
			base = f[idx+1:]
		}
		for _, tok := range sandboxCrossingTokens {
			if base == tok {
				return true
			}
		}
		// Catch git remote/network subcommands even when global flags such as
		// `-C <dir>` or `-c k=v` precede the subcommand (e.g. `git -C repo push`).
		if base == "git" && gitCrossesSandbox(fields[i+1:]) {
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
