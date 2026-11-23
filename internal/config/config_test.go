package config

import (
	"errors"
	"testing"

	"github.com/lprhodes/gravity/internal/errs"
)

func noEnv(string) string { return "" }

// CFG-1: precedence flag > env > repo > user > default.
func TestPrecedence(t *testing.T) {
	r := New().WithEnv(func(k string) string {
		if k == "GRAVITY_THINKING_LEVEL" {
			return "high"
		}
		return ""
	})
	r.SetUser("thinking.level", "low")
	r.SetRepo("thinking.level", "medium")

	// env beats repo and user
	res, err := r.Resolve("thinking.level")
	if err != nil {
		t.Fatal(err)
	}
	if res.Value != "high" || res.Source != LayerEnv {
		t.Errorf("got %q from %s, want high from env", res.Value, res.Source)
	}
	// flag beats env
	r.SetFlag("thinking.level", "low")
	res, _ = r.Resolve("thinking.level")
	if res.Value != "low" || res.Source != LayerFlag {
		t.Errorf("got %q from %s, want low from flag", res.Value, res.Source)
	}
}

func TestRepoBeatsUserBeatsDefault(t *testing.T) {
	r := New().WithEnv(noEnv)
	// default
	res, _ := r.Resolve("concurrency.max")
	if res.Value != "4" || res.Source != LayerDefault {
		t.Errorf("default concurrency.max = %q/%s, want 4/default", res.Value, res.Source)
	}
	r.SetUser("concurrency.max", "2")
	res, _ = r.Resolve("concurrency.max")
	if res.Value != "2" || res.Source != LayerUser {
		t.Errorf("user concurrency.max = %q/%s, want 2/user", res.Value, res.Source)
	}
	r.SetRepo("concurrency.max", "8")
	res, _ = r.Resolve("concurrency.max")
	if res.Value != "8" || res.Source != LayerRepo {
		t.Errorf("repo concurrency.max = %q/%s, want 8/repo", res.Value, res.Source)
	}
}

// CFG-4: an unknown key is an error, not silently ignored.
func TestUnknownKey(t *testing.T) {
	r := New().WithEnv(noEnv)
	_, err := r.Resolve("not.a.key")
	assertReason(t, err, errs.ReasonUnknownConfigKey)
	err = r.Set("also.not.a.key", "x")
	assertReason(t, err, errs.ReasonUnknownConfigKey)
}

// CFG-5: Set refuses a secret-shaped value.
func TestSecretRejected(t *testing.T) {
	r := New().WithEnv(noEnv)
	for _, v := range []string{
		"GOCSPX-abcdefghijklmnopqrstuvwx",
		"AIzaSyA1234567890abcdefghijklmnopqrstuv",
		"Bearer abcdefghijklmnopqrstuvwxyz",
		"sk-abcdefghijklmnopqrstuvwxyz",
	} {
		if !LooksLikeSecret(v) {
			t.Errorf("%q should look like a secret", v)
		}
		if err := r.Set("model.default", v); err == nil {
			t.Errorf("Set accepted a secret value %q", v)
		} else {
			assertReason(t, err, errs.ReasonSecretInConfig)
		}
	}
	// a normal value is accepted and lands in the user layer
	if err := r.Set("model.default", "gemini-4-argon"); err != nil {
		t.Fatalf("Set rejected a normal value: %v", err)
	}
	res, _ := r.Resolve("model.default")
	if res.Value != "gemini-4-argon" || res.Source != LayerUser {
		t.Errorf("after Set: %q/%s, want gemini-4-argon/user", res.Value, res.Source)
	}
}

func TestEnvKey(t *testing.T) {
	cases := map[string]string{
		"model.default":            "GRAVITY_MODEL_DEFAULT",
		"mcp.idle_timeout_minutes": "GRAVITY_MCP_IDLE_TIMEOUT_MINUTES",
		"theme":                    "GRAVITY_THEME",
	}
	for key, want := range cases {
		if got := EnvKey(key); got != want {
			t.Errorf("EnvKey(%q) = %q, want %q", key, got, want)
		}
	}
}

func TestListCoversEverything(t *testing.T) {
	r := New().WithEnv(noEnv)
	list, err := r.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != len(Keys()) {
		t.Errorf("List returned %d, want %d keys", len(list), len(Keys()))
	}
	for _, res := range list {
		if !Known(res.Key) {
			t.Errorf("List returned unknown key %q", res.Key)
		}
	}
}

// CFG-3 / SEC: the repo layer may only make a sensitive key stricter.
func TestRepoCannotLoosenSensitiveKeys(t *testing.T) {
	// permission.mode default is "ask"; a repo trying to loosen to "auto" is ignored.
	r := New().WithEnv(noEnv)
	r.SetRepo("permission.mode", "auto")
	res, _ := r.Resolve("permission.mode")
	if res.Value != "ask" || res.Source == LayerRepo {
		t.Errorf("repo loosened permission.mode to %q/%s; want ask from a trusted layer", res.Value, res.Source)
	}
	// sandbox.mode default is "auto"; a repo trying to disable it is ignored.
	r = New().WithEnv(noEnv)
	r.SetRepo("sandbox.mode", "none")
	res, _ = r.Resolve("sandbox.mode")
	if res.Value == "none" {
		t.Error("repo disabled the sandbox via sandbox.mode=none")
	}
}

func TestRepoCanTightenSensitiveKeys(t *testing.T) {
	r := New().WithEnv(noEnv)
	r.SetRepo("permission.mode", "plan") // stricter than default "ask"
	res, _ := r.Resolve("permission.mode")
	if res.Value != "plan" || res.Source != LayerRepo {
		t.Errorf("repo could not tighten permission.mode: got %q/%s, want plan/repo", res.Value, res.Source)
	}
	r = New().WithEnv(noEnv)
	r.SetRepo("sandbox.mode", "bwrap") // stricter than default "auto"
	res, _ = r.Resolve("sandbox.mode")
	if res.Value != "bwrap" || res.Source != LayerRepo {
		t.Errorf("repo could not tighten sandbox.mode: got %q/%s, want bwrap/repo", res.Value, res.Source)
	}
}

func TestSensitiveBudgetRepoOnlyLowers(t *testing.T) {
	// default budget.tokens is 0 (unlimited); a repo may impose a limit (stricter).
	r := New().WithEnv(noEnv)
	r.SetRepo("budget.tokens", "1000")
	res, _ := r.Resolve("budget.tokens")
	if res.Value != "1000" || res.Source != LayerRepo {
		t.Errorf("repo could not lower budget: %q/%s, want 1000/repo", res.Value, res.Source)
	}
	// user sets 500 (stricter); a repo of 1000 is looser than the user limit, so ignored.
	r = New().WithEnv(noEnv)
	r.SetUser("budget.tokens", "500")
	r.SetRepo("budget.tokens", "1000")
	res, _ = r.Resolve("budget.tokens")
	if res.Value != "500" {
		t.Errorf("repo raised the user budget: got %q, want 500", res.Value)
	}
	// repo may not lift a user limit back to unlimited (0).
	r = New().WithEnv(noEnv)
	r.SetUser("budget.tokens", "500")
	r.SetRepo("budget.tokens", "0")
	res, _ = r.Resolve("budget.tokens")
	if res.Value == "0" {
		t.Error("repo lifted the user budget to unlimited")
	}
}

func TestEnumValidation(t *testing.T) {
	r := New().WithEnv(noEnv)
	if err := r.Set("thinking.level", "ludicrous"); err == nil {
		t.Error("Set accepted an out-of-enum value")
	} else {
		assertReason(t, err, errs.ReasonInvalidConfigValue)
	}
	if err := r.Set("thinking.level", "high"); err != nil {
		t.Errorf("Set rejected a valid enum value: %v", err)
	}
	// an invalid value in a file layer is ignored at resolution, not fatal.
	r = New().WithEnv(noEnv)
	r.SetRepo("permission.mode", "bogus")
	res, _ := r.Resolve("permission.mode")
	if res.Value != "ask" {
		t.Errorf("invalid repo value not ignored: got %q, want ask", res.Value)
	}
}

func assertReason(t *testing.T, err error, want errs.Reason) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error with reason %s, got nil", want)
	}
	var ge *errs.Error
	if !errors.As(err, &ge) {
		t.Fatalf("error is not *errs.Error: %v", err)
	}
	if ge.Reason != want {
		t.Errorf("reason = %s, want %s", ge.Reason, want)
	}
}

// SEC-4: telemetry is off by default.
func TestTelemetryDefaultOff(t *testing.T) {
	r := New().WithEnv(noEnv)
	if v, _ := r.Get("telemetry"); v != "false" {
		t.Errorf("telemetry default = %q, want false", v)
	}
}
