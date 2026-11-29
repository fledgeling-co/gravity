package errs

import (
	"encoding/json"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"testing"
)

// ERR-1: the JSON output is the AIP-193 envelope.
func TestAIPEnvelope(t *testing.T) {
	e := New(ReasonEditTargetNotUnique, "the anchor matched 3 locations", map[string]string{
		"path": "routes/auth.ts", "matchCount": "3",
	})
	b, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	var env struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
			Details []struct {
				Type     string            `json:"@type"`
				Reason   string            `json:"reason"`
				Domain   string            `json:"domain"`
				Metadata map[string]string `json:"metadata"`
			} `json:"details"`
		} `json:"error"`
	}
	if err := json.Unmarshal(b, &env); err != nil {
		t.Fatal(err)
	}
	if env.Error.Code != "FAILED_PRECONDITION" {
		t.Errorf("code = %q, want FAILED_PRECONDITION", env.Error.Code)
	}
	if env.Error.Message == "" {
		t.Error("message is empty")
	}
	if len(env.Error.Details) != 1 {
		t.Fatalf("details len = %d, want 1", len(env.Error.Details))
	}
	d := env.Error.Details[0]
	if d.Type != "type.googleapis.com/google.rpc.ErrorInfo" {
		t.Errorf("@type = %q", d.Type)
	}
	if d.Reason != "EDIT_TARGET_NOT_UNIQUE" {
		t.Errorf("reason = %q", d.Reason)
	}
	if d.Domain != Domain {
		t.Errorf("domain = %q, want %q", d.Domain, Domain)
	}
	if d.Metadata["matchCount"] != "3" {
		t.Errorf("metadata[matchCount] = %q, want 3", d.Metadata["matchCount"])
	}
}

// ERR-2: every catalogued reason is UPPER_SNAKE_CASE, <=63 chars; codes are set.
func TestReasonAndCodeShape(t *testing.T) {
	for _, r := range Reasons() {
		if !ValidReason(r) {
			t.Errorf("reason %q fails the ERR-2 shape", r)
		}
		code, meaning, fix, ok := Catalogue(r)
		if !ok {
			t.Errorf("reason %q not in catalogue", r)
			continue
		}
		if code == "" {
			t.Errorf("reason %q has no code", r)
		}
		if meaning == "" || fix == "" {
			t.Errorf("reason %q missing meaning or fix", r)
		}
	}
}

// ERR-3: a reason always resolves to the same code.
func TestReasonCodeStable(t *testing.T) {
	a := New(ReasonModelRateLimited, "x", nil)
	b := New(ReasonModelRateLimited, "y", nil)
	if a.Code != b.Code {
		t.Fatalf("same reason, different codes: %q vs %q", a.Code, b.Code)
	}
	if a.Code != CodeResourceExhausted {
		t.Errorf("MODEL_RATE_LIMITED code = %q, want RESOURCE_EXHAUSTED", a.Code)
	}
}

func TestMetadataKeyValidation(t *testing.T) {
	for _, k := range []string{"path", "matchCount", "requestId"} {
		if !ValidMetadataKey(k) {
			t.Errorf("%q should be a valid metadata key", k)
		}
	}
	for _, k := range []string{"Path", "match_count", "2nd", "with-dash", ""} {
		if ValidMetadataKey(k) {
			t.Errorf("%q should be rejected", k)
		}
	}
}

// ERR-4: Render yields what-happened, what-to-do, reason.
func TestRender(t *testing.T) {
	e := New(ReasonSubscriptionAuthExpired, "the subscription sign-in has expired", nil)
	happened, todo, reason := e.Render()
	if happened == "" || todo == "" {
		t.Errorf("render parts empty: %q / %q", happened, todo)
	}
	if reason != ReasonSubscriptionAuthExpired {
		t.Errorf("reason = %q", reason)
	}
	line := e.RenderLine()
	if !contains(line, "sign in again") || !contains(line, string(reason)) {
		t.Errorf("RenderLine missing fix or reason: %q", line)
	}
}

func TestUnwrap(t *testing.T) {
	cause := errors.New("boom")
	e := New(ReasonSandboxUnavailable, "sandbox missing", nil).Wrap(cause)
	if !errors.Is(e, cause) {
		t.Error("errors.Is did not find the cause")
	}
	var ge *Error
	if !errors.As(e, &ge) {
		t.Error("errors.As did not find *Error")
	}
}

func TestUncataloguedReasonIsInternal(t *testing.T) {
	e := New(Reason("NOT_IN_CATALOGUE"), "x", nil)
	if e.Code != CodeInternal {
		t.Errorf("uncatalogued reason code = %q, want INTERNAL", e.Code)
	}
}

// ERR-5: docs/errors.md lists exactly the catalogued reasons.
func TestErrorsDocMatchesCatalogue(t *testing.T) {
	path := filepath.Join("..", "..", "docs", "errors.md")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	rowRe := regexp.MustCompile("(?m)^\\|\\s*`([A-Z][A-Z0-9_]+[A-Z0-9])`")
	var inDoc []string
	for _, m := range rowRe.FindAllStringSubmatch(string(data), -1) {
		inDoc = append(inDoc, m[1])
	}
	sort.Strings(inDoc)

	var inCode []string
	for _, r := range Reasons() {
		inCode = append(inCode, string(r))
	}
	if !equal(inDoc, inCode) {
		t.Errorf("docs/errors.md and catalogue disagree:\n  doc:  %v\n  code: %v", inDoc, inCode)
	}
}

func contains(s, sub string) bool {
	return len(s) >= len(sub) && (s == sub || indexOf(s, sub) >= 0)
}
func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}
func equal(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// A backend cannot spoof a local reason: an upstream "SANDBOX_UNAVAILABLE" string
// must not become the local sandbox reason (trust boundary).
func TestParseAIPCannotSpoofLocalReason(t *testing.T) {
	body := []byte(`{"error":{"code":400,"message":"nope","status":"INVALID_ARGUMENT","details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"SANDBOX_UNAVAILABLE","domain":"evil","metadata":{"bad key":"x","goodKey":"y"}}]}}`)
	e := ParseAIP(body)
	if e == nil {
		t.Fatal("expected an error")
	}
	_, _, r := e.Render()
	if r == ReasonSandboxUnavailable {
		t.Error("backend spoofed a local reason")
	}
	if r != ReasonModelBackendError {
		t.Errorf("reason = %q, want MODEL_BACKEND_ERROR", r)
	}
	// the raw upstream reason is preserved, namespaced; invalid metadata keys dropped
	j, _ := e.MarshalJSON()
	s := string(j)
	if !contains(s, "upstreamReason") || !contains(s, "SANDBOX_UNAVAILABLE") {
		t.Error("upstream reason should be preserved in metadata")
	}
	if contains(s, "bad key") {
		t.Error("invalid metadata key should be dropped")
	}
}

// A known upstream signal maps to the catalogued model reason.
func TestParseAIPMapsRateLimit(t *testing.T) {
	body := []byte(`{"error":{"code":429,"message":"slow down","status":"RESOURCE_EXHAUSTED"}}`)
	e := ParseAIP(body)
	if e == nil {
		t.Fatal("expected an error")
	}
	if _, _, r := e.Render(); r != ReasonModelRateLimited {
		t.Errorf("reason = %q, want MODEL_RATE_LIMITED", r)
	}
}

// Wave 0 pre-registered AIP-193 error reasons resolve to stable non-internal codes.
func TestWave12ErrorReasonsCatalogued(t *testing.T) {
	want := map[Reason]Code{
		ReasonMCPProjectUnapproved:   CodePermissionDenied,
		ReasonMCPOAuthFailed:         CodeUnauthenticated,
		ReasonMCPUnreachable:         CodeUnavailable,
		ReasonSessionImportUnsafe:    CodeInvalidArgument,
		ReasonWorktreeConflict:       CodeAborted,
		ReasonZDRUnavailable:         CodeFailedPrecondition,
		ReasonJSONSchemaMismatch:     CodeFailedPrecondition,
		ReasonUpdateChecksumMismatch: CodeFailedPrecondition,
		ReasonLSPUnavailable:         CodeUnavailable,
	}
	for reason, wantCode := range want {
		code, meaning, fix, ok := Catalogue(reason)
		if !ok {
			t.Errorf("reason %q missing from catalogue", reason)
			continue
		}
		if code != wantCode {
			t.Errorf("reason %q code = %q, want %q", reason, code, wantCode)
		}
		if meaning == "" || fix == "" {
			t.Errorf("reason %q has empty meaning or fix", reason)
		}
	}
}

// ERR-3 / ERR-5: every Reason* constant declared in catalogue.go must have a
// catalogue entry (and vice versa), so an uncatalogued constant can never slip
// past the tautological Reasons()-only check.
func TestAllDeclaredReasonsInCatalogue(t *testing.T) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "catalogue.go", nil, 0)
	if err != nil {
		t.Fatalf("parse catalogue.go: %v", err)
	}
	var declared []string
	for _, decl := range f.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok || gd.Tok != token.CONST {
			continue
		}
		for _, spec := range gd.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			for i, name := range vs.Names {
				if len(name.Name) < len("Reason") || name.Name[:len("Reason")] != "Reason" {
					continue
				}
				if i >= len(vs.Values) {
					t.Errorf("constant %s has no explicit literal value", name.Name)
					continue
				}
				bl, ok := vs.Values[i].(*ast.BasicLit)
				if !ok || bl.Kind != token.STRING {
					t.Errorf("constant %s is not a string literal", name.Name)
					continue
				}
				val, uerr := strconv.Unquote(bl.Value)
				if uerr != nil {
					t.Errorf("unquote %s: %v", name.Name, uerr)
					continue
				}
				declared = append(declared, val)
				code, meaning, fix, exists := Catalogue(Reason(val))
				if !exists {
					t.Errorf("declared constant %s (%q) is missing from catalogue", name.Name, val)
					continue
				}
				if code == "" || meaning == "" || fix == "" {
					t.Errorf("declared constant %s (%q) has incomplete catalogue entry: code=%q meaning=%q fix=%q", name.Name, val, code, meaning, fix)
				}
			}
		}
	}
	if len(declared) == 0 {
		t.Fatal("parsed zero Reason* constants from catalogue.go")
	}
	sort.Strings(declared)
	var catalogued []string
	for _, r := range Reasons() {
		catalogued = append(catalogued, string(r))
	}
	if !equal(declared, catalogued) {
		t.Errorf("declared Reason* constants and catalogue keys disagree:\n  declared:   %v\n  catalogued: %v", declared, catalogued)
	}
}

// ERR-3 / ERR-4: TOS_VIOLATION resolves to PERMISSION_DENIED with a non-empty Fix.
func TestParseAIPMapsTOSViolation(t *testing.T) {
	body := []byte(`{"error":{"code":403,"message":"account disabled","status":"PERMISSION_DENIED","details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"TOS_VIOLATION","domain":"googleapis.com"}]}}`)
	e := ParseAIP(body)
	if e == nil {
		t.Fatal("expected parsed error")
	}
	if e.Reason != ReasonTOSViolation {
		t.Errorf("reason = %q, want %q", e.Reason, ReasonTOSViolation)
	}
	if e.Code != CodePermissionDenied {
		t.Errorf("code = %q, want %q", e.Code, CodePermissionDenied)
	}
	if e.Fix() == "" {
		t.Error("TOS_VIOLATION Fix() must not be empty")
	}
}
