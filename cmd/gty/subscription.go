package main

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/lprhodes/gravity/internal/account"
	"github.com/lprhodes/gravity/internal/agyauth"
	"github.com/lprhodes/gravity/internal/agyident"
	"github.com/lprhodes/gravity/internal/keyring"
	"github.com/lprhodes/gravity/internal/model"
	"github.com/lprhodes/gravity/internal/runtime"
	"github.com/lprhodes/gravity/internal/session"
)

// Building the present-as-agy subscription transport (AUTH-1..10). This composes
// the pieces verified live on 2026-11-24: read agy's keyring token, read the agy
// identity (version + changelist) from the installed binary (AUTH-3), bootstrap
// the project with loadCodeAssist (AUTH-10), and build the transport. A
// terms-of-service refusal from the bootstrap latches the account so later runs
// stop before any network call (AUTH-13a).

// agyBinaryPath finds the installed agy binary (for the version and changelist).
func agyBinaryPath() string {
	if p, err := exec.LookPath("agy"); err == nil {
		return p
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "bin", "agy")
}

// agyIdentity reads the agy identity to present (AUTH-3): the version from
// `agy --version`, the changelist scanned from the binary, and the auth_method
// from the stored token.
func agyIdentity(tok agyauth.AgyToken) (agyauth.Identity, error) {
	bin := agyBinaryPath()
	data, err := os.ReadFile(bin)
	if err != nil {
		return agyauth.Identity{}, fmt.Errorf("read agy binary for its identity: %w", err)
	}
	cl, ok := agyauth.ScanChangelist(data)
	if !ok {
		return agyauth.Identity{}, fmt.Errorf("could not read agy's changelist from %s", bin)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, "--version").Output()
	if err != nil {
		return agyauth.Identity{}, fmt.Errorf("read agy --version: %w", err)
	}
	version := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(string(out)), "agy"))
	return agyauth.NewIdentity(strings.TrimSpace(version), cl, tok.AuthMethod), nil
}

// subscriptionResult is a built subscription transport or a terminal reason.
type subscriptionResult struct {
	Transport    *model.HTTPTransport
	Blocked      string // non-empty: a terminal reason + fix, no transport
	TOSViolation bool   // the account should be latched
	AuthExpired  bool   // the sign-in expired and could not be refreshed (AUTH-9/11)
}

// readSubscriptionToken reads the subscription token, preferring Gravity's own
// keychain item (written by gty auth login / --import-agy) and falling back to
// agy's own item so a fresh agy sign-in works without re-importing (AUTH-7/8).
func readSubscriptionToken(ctx context.Context, kr keyring.Keyring) (agyauth.AgyToken, error) {
	store := loadAccounts()
	if active, ok := store.Active(); ok && active.Mode == account.Subscription {
		if raw, err := kr.Get(ctx, keyring.Service, active.ID); err == nil {
			if tok, derr := agyauth.DecodeAgyToken(raw); derr == nil {
				return tok, nil
			}
		}
	}
	return agyauth.ReadAgyToken(ctx, kr)
}

// buildSubscriptionTransport composes the present-as-agy transport for the active
// account (AUTH-1..10). It makes one network call — the loadCodeAssist bootstrap
// — and returns a terminal reason (not a transport) on a token or bootstrap
// failure, so a run never proceeds unauthenticated or against a dead project.
func buildSubscriptionTransport(modelID string, surface runtime.ToolSurface) subscriptionResult {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	kr, err := keyring.OS()
	if err != nil {
		return subscriptionResult{Blocked: "no OS keychain available for the agy token: " + err.Error()}
	}
	tok, err := readSubscriptionToken(ctx, kr)
	if err != nil {
		return subscriptionResult{Blocked: "no agy subscription token found; sign in with gty auth login, or sign in with agy then gty auth login --import-agy (" + err.Error() + ")"}
	}
	// A refreshing token source (AUTH-9): the bootstrap and every model call take a
	// fresh access token, refreshed before expiry rather than blocking a run on an
	// expired sign-in.
	acctID := tok.Email
	if acctID == "" {
		acctID = "subscription"
	}
	ts := newTokenSource(acctID, tok)
	access, err := ts.Token()
	if err != nil {
		return subscriptionResult{Blocked: err.Error(), AuthExpired: true}
	}
	id, err := agyIdentity(tok)
	if err != nil {
		return subscriptionResult{Blocked: err.Error()}
	}
	boot := agyauth.Bootstrap{Host: model.CloudCodeDailyHost, Identity: id, AuthToken: access}
	binding, err := boot.Binding(ctx)
	if err != nil {
		if strings.Contains(err.Error(), "TOS_VIOLATION") || strings.Contains(err.Error(), "Terms of Service") {
			return subscriptionResult{Blocked: "this subscription account is disabled for a terms-of-service violation; appeal it or use a different account", TOSViolation: true}
		}
		return subscriptionResult{Blocked: "subscription bootstrap failed: " + err.Error()}
	}
	// Resolve the model's enum from fetchAvailableModels, which agy sends as
	// labels.model_enum; a model the backend does not list is a refusal to make now
	// rather than a 400 at generation.
	modelEnum := ""
	if models, err := boot.Models(ctx, binding.Project); err == nil {
		if mi, ok := models[modelID]; ok {
			modelEnum = mi.ModelEnum
		} else {
			return subscriptionResult{Blocked: fmt.Sprintf("the subscription backend does not offer model %q; choose one from gty models list", modelID)}
		}
	}
	// Fire agy's session-start telemetry RPCs so the traffic pattern matches agy's
	// (AUTH-2), when presenting as agy. Best-effort; it does not block the build on
	// failure.
	trajectoryID := newUUID()
	if presentAsAgy() {
		boot.Telemetry(ctx, binding.Project, trajectoryID)
	}
	tr := runtime.BuildSubscriptionTransport(nil, runtime.SubscriptionConfig{
		Host:         model.CloudCodeDailyHost,
		UserAgent:    id.UserAgent(),
		Token:        ts.Token, // AUTH-9: refreshed before expiry, re-stored on refresh
		SessionID:    conversationSessionID(),
		CascadeID:    newUUID(),
		TrajectoryID: trajectoryID,
		Project:      binding.Project,
		ModelEnum:    modelEnum,
		Tools:        subscriptionToolBlock(surface), // agy's verbatim tools, or gravity's (AUTH-2)
	})
	tr.Retry = retryPolicy() // MODEL-8
	return subscriptionResult{Transport: tr}
}

// newUUID returns a random version-4-shaped UUID for a cascade/trajectory id.
func newUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// conversationSessionID returns a signed 64-bit decimal session id, the shape agy
// sends. A headless run is one conversation, so one id for the process is right.
func conversationSessionID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	v := int64(binary.BigEndian.Uint64(b[:]))
	return strconv.FormatInt(v, 10)
}

// startSession creates and attaches a session so a run is persisted (SESS-1), the
// record gty sessions list|describe|search|resume|fork read. A failure to create
// it is not fatal — the run proceeds without a persisted record rather than not
// running — but it is reported, because a silently unsaved run is the gap this
// fixes.
func startSession(cwd string) (*session.Session, string) {
	id := time.Now().UTC().Format("20060102T150405") + "-" + newUUID()[:8]
	s, err := session.Create(session.DefaultRoot(), id)
	if err != nil {
		fmt.Fprintln(os.Stderr, "gty: could not create a session record (the run will not be saved):", err)
		return nil, ""
	}
	_ = s.RecordWorkDir(cwd)
	s.Redactor = redactorFor(cwd) // SEC-2: no secret value reaches the session log
	return s, id
}

// presentAsAgy reports whether the subscription reconstruct path should send
// agy's own system prompt and tool declarations (AUTH-2); default false now that
// MODEL-9 (subscription.drive_agy) is the verified default.
func presentAsAgy() bool { return setting("subscription.present_as_agy") == "true" }

// subscriptionToolBlock is agy's verbatim tool declarations when presenting as
// agy, else gravity's own shaped from the surface.
func subscriptionToolBlock(surface runtime.ToolSurface) any {
	if presentAsAgy() {
		return agyident.ToolBlock()
	}
	return runtime.SubscriptionTools(surface)
}

// applyAgyIdentity makes a loop present as agy on the subscription path (AUTH-2):
// agy's own system prompt, and the executor adapts agy's tool names onto
// gravity's. A no-op unless the active account is a subscription account and
// subscription.present_as_agy is on.
func applyAgyIdentity(l *runtime.Loop) {
	store := loadAccounts()
	a, ok := store.Active()
	if !ok || a.Mode != account.Subscription || !presentAsAgy() {
		return
	}
	l.System = agyident.SystemPrompt()
	l.Exec.AgyTools = true
}
