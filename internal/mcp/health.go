package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/fledgeling-co/gravity/internal/errs"
	"github.com/fledgeling-co/gravity/internal/redact"
)

// Live bounded MCP server probing & diagnostics (MCP-2, MCP-4).
//
// Probing respects every security and performance boundary:
//   - Disabled servers are never dialed (`StateDisabled`).
//   - Project-scoped servers without a matching content-hash approval in
//     mcp-trust.json are never dialed (`StatePending`, `MCP_PROJECT_UNAPPROVED`).
//   - Every live probe runs under a bounded timeout and closes its client before
//     returning so zero child processes are leaked (PERF-3).

// HealthState is the lifecycle status of one MCP server.
type HealthState string

const (
	StateConnected HealthState = "connected"
	StateIdle      HealthState = "idle"
	StatePending   HealthState = "pending"
	StateDisabled  HealthState = "disabled"
	StateError     HealthState = "error"
)

// DefaultProbeTimeout bounds one server health probe when ProbeOptions.Timeout
// is unset.
const DefaultProbeTimeout = 5 * time.Second

// ProbeOptions configures InspectServer, ProbeServer, ProbeAll, and Doctor.
type ProbeOptions struct {
	Timeout     time.Duration
	BaseEnv     []string
	Dial        DialOptions
	ManifestDir string
	TrustStore  *TrustStore
	RepoRoot    string
}

// ProbeResult is the point-in-time health, latency, and tool inventory of one
// MCP server.
type ProbeResult struct {
	Server          ServerConfig
	State           HealthState
	Latency         time.Duration
	Tools           []ToolDef
	ToolCount       int
	SchemaTokens    int
	PendingApproval bool
	NeedsAuth       bool
	Err             error
	ErrorText       string
}

// DoctorFinding is one diagnostic check item produced by Doctor.
type DoctorFinding struct {
	Name    string
	Status  string // "ok", "warn", or "fail"
	Summary string
	Fix     string
}

// EstimateSchemaTokens estimates the prompt token cost of declaring tools'
// names, descriptions, and JSON input schemas to the model (~4 bytes/token).
// InputSchema JSON is compacted before measuring so cached pretty-printed
// manifests yield the exact same estimate as live compact RPC responses.
func EstimateSchemaTokens(tools []ToolDef) int {
	if len(tools) == 0 {
		return 0
	}
	totalBytes := 0
	var buf bytes.Buffer
	for _, t := range tools {
		schemaLen := len(bytes.TrimSpace(t.InputSchema))
		if len(t.InputSchema) > 0 {
			buf.Reset()
			if json.Compact(&buf, t.InputSchema) == nil {
				schemaLen = buf.Len()
			}
		}
		totalBytes += len(t.Name) + len(t.Description) + schemaLen + 24
	}
	return (totalBytes + 3) / 4
}

// InspectServer returns a fast, non-probing snapshot of s without spawning
// child processes or making network calls (preserving PERF-1..3).
func InspectServer(s ServerConfig, opts ProbeOptions) ProbeResult {
	res := ProbeResult{Server: s}
	if s.Scope == ScopeProject {
		if err := CheckProjectApproval(opts.TrustStore, opts.RepoRoot, s); err != nil {
			res.State = StatePending
			res.PendingApproval = true
			res.Err = err
			res.ErrorText = err.Error()
			return res
		}
	}
	if s.Disabled {
		res.State = StateDisabled
		return res
	}
	if err := ValidateServerConfig(s); err != nil {
		res.State = StateError
		res.Err = err
		res.ErrorText = redact.Redact(err.Error())
		return res
	}
	if s.OAuth != nil && opts.Dial.Keyring != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if !HasValidOAuthToken(ctx, opts.Dial.Keyring, s) {
			res.NeedsAuth = true
		}
	}
	if opts.ManifestDir != "" {
		if tools, ok := LoadManifest(opts.ManifestDir, s); ok {
			res.Tools = tools
			res.ToolCount = len(tools)
			res.SchemaTokens = EstimateSchemaTokens(tools)
		}
	}
	res.State = StateIdle
	return res
}

// ProbeServer actively dials and lists tools from s under a bounded timeout,
// returning live status, latency, tool inventory, and estimated schema token
// cost (MCP-2). Disabled and unapproved project servers are never dialed.
func ProbeServer(ctx context.Context, s ServerConfig, opts ProbeOptions) ProbeResult {
	res := ProbeResult{Server: s}
	if s.Scope == ScopeProject {
		if err := CheckProjectApproval(opts.TrustStore, opts.RepoRoot, s); err != nil {
			res.State = StatePending
			res.PendingApproval = true
			res.Err = err
			res.ErrorText = err.Error()
			return res
		}
	}
	if s.Disabled {
		res.State = StateDisabled
		return res
	}
	if err := ValidateServerConfig(s); err != nil {
		res.State = StateError
		res.Err = err
		res.ErrorText = redact.Redact(err.Error())
		return res
	}

	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = DefaultProbeTimeout
	}
	pctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	start := time.Now()
	cli, err := DialServerWithOptions(pctx, s, opts.BaseEnv, opts.Dial)
	if err != nil {
		res.Latency = time.Since(start)
		return classifyProbeError(res, s, err)
	}
	defer cli.Close()

	tools, err := cli.ListTools(pctx)
	res.Latency = time.Since(start)
	if err != nil {
		return classifyProbeError(res, s, err)
	}

	if opts.ManifestDir != "" && s.Transport == Stdio {
		_ = SaveManifest(opts.ManifestDir, s, tools)
	}
	res.State = StateConnected
	res.Tools = tools
	res.ToolCount = len(tools)
	res.SchemaTokens = EstimateSchemaTokens(tools)
	return res
}

func classifyProbeError(res ProbeResult, s ServerConfig, err error) ProbeResult {
	res.State = StateError
	var ge *errs.Error
	if errors.As(err, &ge) {
		if ge.Reason == errs.ReasonMCPOAuthFailed {
			res.NeedsAuth = true
		}
		res.Err = err
		res.ErrorText = redact.Redact(err.Error())
		return res
	}
	var statusErr *HTTPStatusError
	if errors.As(err, &statusErr) && (statusErr.StatusCode == http.StatusUnauthorized || statusErr.StatusCode == http.StatusForbidden) {
		res.NeedsAuth = true
		wrapped := errs.New(errs.ReasonMCPOAuthFailed,
			fmt.Sprintf("MCP server %q rejected authentication (HTTP %d)", s.Name, statusErr.StatusCode),
			map[string]string{"server": s.Name}).Wrap(err)
		res.Err = wrapped
		res.ErrorText = redact.Redact(wrapped.Error())
		return res
	}
	wrapped := errs.New(errs.ReasonMCPUnreachable,
		fmt.Sprintf("MCP server %q did not respond", s.Name),
		map[string]string{"server": s.Name}).Wrap(errors.New(redact.Redact(err.Error())))
	res.Err = wrapped
	res.ErrorText = redact.Redact(wrapped.Error())
	return res
}

// ProbeAll probes all servers concurrently (bounded to 4 workers) while
// preserving the caller's slice order.
func ProbeAll(ctx context.Context, servers []ServerConfig, opts ProbeOptions) []ProbeResult {
	results := make([]ProbeResult, len(servers))
	if len(servers) == 0 {
		return results
	}
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for i, s := range servers {
		wg.Add(1)
		go func(idx int, sc ServerConfig) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			results[idx] = ProbeServer(ctx, sc, opts)
		}(i, s)
	}
	wg.Wait()
	return results
}

// Doctor validates and live-probes every configured MCP server, returning
// actionable health findings (MCP-2, MCP-4).
func Doctor(ctx context.Context, servers []ServerConfig, opts ProbeOptions) []DoctorFinding {
	if len(servers) == 0 {
		return []DoctorFinding{{
			Name:    "mcp",
			Status:  "ok",
			Summary: "no MCP servers configured",
		}}
	}
	probed := ProbeAll(ctx, servers, opts)
	findings := make([]DoctorFinding, 0, len(probed))
	for _, r := range probed {
		findings = append(findings, findingFromProbe(r))
	}
	return findings
}

func findingFromProbe(r ProbeResult) DoctorFinding {
	switch r.State {
	case StateConnected:
		summary := fmt.Sprintf("connected (%s, %d tools, ~%d schema tokens)",
			r.Latency.Round(time.Millisecond), r.ToolCount, r.SchemaTokens)
		if ShouldDefer(r.ToolCount) {
			summary += " · deferred via tool_search"
		}
		return DoctorFinding{
			Name:    r.Server.Name,
			Status:  "ok",
			Summary: summary,
		}
	case StateDisabled:
		return DoctorFinding{
			Name:    r.Server.Name,
			Status:  "ok",
			Summary: "disabled",
		}
	case StatePending:
		return DoctorFinding{
			Name:    r.Server.Name,
			Status:  "warn",
			Summary: "project server pending approval (MCP_PROJECT_UNAPPROVED)",
			Fix:     "review and approve in /mcp, or leave disabled",
		}
	default:
		fix := "check command, URL, headers, and network access"
		var ge *errs.Error
		if errors.As(r.Err, &ge) && ge.Fix() != "" {
			fix = ge.Fix()
		}
		if r.NeedsAuth {
			fix = fmt.Sprintf("run gty mcp login %s or press l in /mcp", r.Server.Name)
		}
		return DoctorFinding{
			Name:    r.Server.Name,
			Status:  "fail",
			Summary: r.ErrorText,
			Fix:     fix,
		}
	}
}
