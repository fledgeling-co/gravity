package runtime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fledgeling-co/gravity/internal/errs"
	"github.com/fledgeling-co/gravity/internal/model/modeltest"
	"github.com/fledgeling-co/gravity/internal/outcome"
)

func TestLoadJSONSchemaInlineAndFile(t *testing.T) {
	raw := `{"type":"object","required":["name"],"properties":{"name":{"type":"string","minLength":1}}}`
	s1, err := LoadJSONSchema(raw)
	if err != nil {
		t.Fatalf("inline load: %v", err)
	}
	if s1.Source != "inline" || len(s1.SHA256) != 64 {
		t.Fatalf("unexpected inline schema metadata: %+v", s1)
	}

	dir := t.TempDir()
	path := filepath.Join(dir, "schema.json")
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	s2, err := LoadJSONSchema(path)
	if err != nil {
		t.Fatalf("file load: %v", err)
	}
	if s2.Source != path {
		t.Errorf("source = %q, want %q", s2.Source, path)
	}
	if s2.SHA256 != s1.SHA256 {
		t.Errorf("deterministic hash mismatch: %s vs %s", s2.SHA256, s1.SHA256)
	}
}

func TestLoadJSONSchemaRejectsInvalid(t *testing.T) {
	dir := t.TempDir()
	oversizePath := filepath.Join(dir, "huge.json")
	huge := `{"type":"string","description":"` + strings.Repeat("a", maxJSONSchemaBytes+10) + `"}`
	if err := os.WriteFile(oversizePath, []byte(huge), 0o600); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name string
		spec string
	}{
		{"empty", "   "},
		{"missing file", filepath.Join(dir, "does-not-exist.json")},
		{"directory", dir},
		{"oversize file", oversizePath},
		{"oversize inline", huge},
		{"malformed json", `{"type":`},
		{"trailing garbage", `{"type":"string"} {"extra":true}`},
		{"unknown type", `{"type":"datetime"}`},
		{"empty type array", `{"type":[]}`},
		{"bad required", `{"required":[123]}`},
		{"bad properties", `{"properties":"nope"}`},
		{"bad property node", `{"properties":{"a":"not-an-object"}}`},
		{"bad additionalProperties", `{"additionalProperties":"yes"}`},
		{"bad items", `{"items":42}`},
		{"empty enum", `{"enum":[]}`},
		{"negative minLength", `{"minLength":-1}`},
		{"overflow minLength above MaxInt64", `{"minLength":9223372036854775808}`},
		{"fractional maxItems", `{"maxItems":1.5}`},
		{"non-number minimum", `{"minimum":"10"}`},
		{"invalid regex pattern", `{"pattern":"[unclosed"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := LoadJSONSchema(tc.spec); err == nil {
				t.Errorf("LoadJSONSchema(%q) succeeded, want error", tc.name)
			}
		})
	}
}

func TestValidateStructuredOutputKeywords(t *testing.T) {
	schemaJSON := `{
		"type": "object",
		"required": ["id", "status", "score", "tags", "version"],
		"additionalProperties": false,
		"properties": {
			"id": {"type": "integer", "minimum": 1, "exclusiveMaximum": 1000},
			"status": {"type": "string", "enum": ["ok", "warn", "fail"]},
			"score": {"type": "number", "exclusiveMinimum": 0, "maximum": 100},
			"label": {"type": ["string", "null"], "minLength": 2, "maxLength": 4, "pattern": "^[a-zα-ω]+$"},
			"tags": {
				"type": "array",
				"minItems": 1,
				"maxItems": 3,
				"items": {"type": "string", "minLength": 1}
			},
			"version": {"const": 2},
			"meta": {
				"type": "object",
				"additionalProperties": {"type": "boolean"}
			}
		}
	}`
	schema, err := LoadJSONSchema(schemaJSON)
	if err != nil {
		t.Fatalf("LoadJSONSchema: %v", err)
	}

	t.Run("valid raw JSON", func(t *testing.T) {
		raw := `{"id":42,"status":"ok","score":99.5,"label":"αβγ","tags":["a","b"],"version":2,"meta":{"dry":true}}`
		val, err := ValidateStructuredOutput(schema, raw)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if m, ok := val.(map[string]any); !ok || m["status"] != "ok" {
			t.Fatalf("unexpected decoded value: %#v", val)
		}
	})

	t.Run("valid fenced JSON and null union", func(t *testing.T) {
		fenced := "```json\n{\"id\":1,\"status\":\"warn\",\"score\":0.5,\"label\":null,\"tags\":[\"x\"],\"version\":2}\n```"
		if _, err := ValidateStructuredOutput(schema, fenced); err != nil {
			t.Fatalf("unexpected error for fenced json: %v", err)
		}
	})

	failures := []struct {
		name    string
		payload string
		wantSub string
	}{
		{"empty output", "   ", "empty"},
		{"non-json prose", "Here is the answer: 42", "not valid JSON"},
		{"wrong fence language", "```yaml\nid: 1\n```", "yaml"},
		{"trailing text after fence", "```json\n{\"id\":1}\n```\nDone!", "trailing text"},
		{"multiple json values", `{"id":1} {"id":2}`, "trailing"},
		{"missing required", `{"id":1,"status":"ok","score":1,"tags":["a"]}`, "$.version"},
		{"float where integer required", `{"id":42.5,"status":"ok","score":1,"tags":["a"],"version":2}`, "$.id"},
		{"additional property forbidden", `{"id":1,"status":"ok","score":1,"tags":["a"],"version":2,"extra":true}`, `additional property "extra"`},
		{"enum mismatch", `{"id":1,"status":"unknown","score":1,"tags":["a"],"version":2}`, "$.status"},
		{"const mismatch", `{"id":1,"status":"ok","score":1,"tags":["a"],"version":3}`, "$.version"},
		{"exclusiveMinimum boundary", `{"id":1,"status":"ok","score":0,"tags":["a"],"version":2}`, "exclusiveMinimum"},
		{"exclusiveMaximum boundary", `{"id":1000,"status":"ok","score":1,"tags":["a"],"version":2}`, "exclusiveMaximum"},
		{"maximum exceeded", `{"id":1,"status":"ok","score":100.1,"tags":["a"],"version":2}`, "maximum"},
		{"utf8 rune minLength", `{"id":1,"status":"ok","score":1,"label":"α","tags":["a"],"version":2}`, "minLength"},
		{"utf8 rune maxLength", `{"id":1,"status":"ok","score":1,"label":"αβγδε","tags":["a"],"version":2}`, "maxLength"},
		{"pattern mismatch", `{"id":1,"status":"ok","score":1,"label":"AB","tags":["a"],"version":2}`, "pattern"},
		{"minItems violation", `{"id":1,"status":"ok","score":1,"tags":[],"version":2}`, "minItems"},
		{"maxItems violation", `{"id":1,"status":"ok","score":1,"tags":["a","b","c","d"],"version":2}`, "maxItems"},
		{"array item type violation", `{"id":1,"status":"ok","score":1,"tags":["a",5],"version":2}`, "$.tags[1]"},
		{"additionalProperties schema violation", `{"id":1,"status":"ok","score":1,"tags":["a"],"version":2,"meta":{"bad":"str"}}`, "$.meta.bad"},
	}

	for _, tc := range failures {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ValidateStructuredOutput(schema, tc.payload)
			if err == nil {
				t.Fatalf("expected validation error for %s", tc.name)
			}
			var ae *errs.Error
			if !errors.As(err, &ae) {
				t.Fatalf("expected *errs.Error, got %T: %v", err, err)
			}
			if ae.Reason != errs.ReasonJSONSchemaMismatch {
				t.Errorf("reason = %q, want %q", ae.Reason, errs.ReasonJSONSchemaMismatch)
			}
			if !strings.Contains(err.Error(), tc.wantSub) {
				t.Errorf("error %q missing expected detail %q", err.Error(), tc.wantSub)
			}
		})
	}
}

func TestValidateStructuredOutputDisallowedItems(t *testing.T) {
	schema, err := LoadJSONSchema(`{"type":"array","items":false}`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ValidateStructuredOutput(schema, `[]`); err != nil {
		t.Fatalf("empty array should pass items:false: %v", err)
	}
	if _, err := ValidateStructuredOutput(schema, `[1]`); err == nil {
		t.Fatal("non-empty array should fail items:false")
	}
}

func TestJSONNonNegIntMaxInt64NoOverflow(t *testing.T) {
	// math.MaxInt64 must not round up to 2^63 via float64 and wrap negative.
	s, err := LoadJSONSchema(`{"type":"string","minLength":9223372036854775807}`)
	if err != nil {
		t.Fatalf("LoadJSONSchema(MaxInt64 minLength): %v", err)
	}
	if _, err := ValidateStructuredOutput(s, `"short"`); err == nil {
		t.Fatal("short string must fail MaxInt64 minLength (would pass if int overflowed negative)")
	}
}

func TestRunHeadlessStructuredModesAndCTX1Stability(t *testing.T) {
	schema, err := LoadJSONSchema(`{"type":"object","required":["ok"],"additionalProperties":false,"properties":{"ok":{"type":"boolean"}}}`)
	if err != nil {
		t.Fatal(err)
	}

	t.Run("json format success preserves system prefix", func(t *testing.T) {
		l, _ := newLoop(t, []modeltest.Turn{modeltest.Text(`{"ok":true}`)})
		origSystem := l.System
		var buf bytes.Buffer
		code := RunHeadlessStructured(context.Background(), l, "check", schema, FormatJSON, &buf)
		if code != outcome.ExitDone {
			t.Fatalf("exit=%d, want 0\n%s", code, buf.String())
		}
		if l.System != origSystem {
			t.Errorf("CTX-1 violation: system prompt mutated from %q to %q", origSystem, l.System)
		}
		var out map[string]any
		if err := json.Unmarshal(buf.Bytes(), &out); err != nil {
			t.Fatalf("invalid json output: %v\n%s", err, buf.String())
		}
		if out["outcome"] != "done" {
			t.Errorf("outcome=%v, want done", out["outcome"])
		}
		structured, ok := out["structured"].(map[string]any)
		if !ok || structured["ok"] != true {
			t.Errorf("structured=%#v, want {ok:true}", out["structured"])
		}
	})

	t.Run("json format mismatch fails closed with JSON_SCHEMA_MISMATCH", func(t *testing.T) {
		l, _ := newLoop(t, []modeltest.Turn{modeltest.Text(`{"ok":"not-a-bool"}`)})
		var buf bytes.Buffer
		code := RunHeadlessStructured(context.Background(), l, "check", schema, FormatJSON, &buf)
		if code != outcome.ExitError {
			t.Fatalf("exit=%d, want %d\n%s", code, outcome.ExitError, buf.String())
		}
		var out map[string]any
		if err := json.Unmarshal(buf.Bytes(), &out); err != nil {
			t.Fatalf("invalid json output: %v", err)
		}
		if out["outcome"] != "error" || !strings.Contains(out["reason"].(string), string(errs.ReasonJSONSchemaMismatch)) {
			t.Errorf("expected JSON_SCHEMA_MISMATCH error, got %+v", out)
		}
		if _, hasStructured := out["structured"]; hasStructured {
			t.Errorf("failed run must not emit structured field: %+v", out)
		}
	})

	t.Run("text format success and failure", func(t *testing.T) {
		lOK, _ := newLoop(t, []modeltest.Turn{modeltest.Text("```json\n{\"ok\":true}\n```")})
		var okBuf bytes.Buffer
		if code := RunHeadlessStructured(context.Background(), lOK, "check", schema, FormatText, &okBuf); code != outcome.ExitDone {
			t.Fatalf("text ok exit=%d\n%s", code, okBuf.String())
		}
		if strings.TrimSpace(okBuf.String()) != `{"ok":true}` {
			t.Errorf("text output = %q", okBuf.String())
		}

		lBad, _ := newLoop(t, []modeltest.Turn{modeltest.Text(`not json`)})
		var badBuf bytes.Buffer
		if code := RunHeadlessStructured(context.Background(), lBad, "check", schema, FormatText, &badBuf); code != outcome.ExitError {
			t.Fatalf("text bad exit=%d, want %d", code, outcome.ExitError)
		}
		if !strings.Contains(badBuf.String(), string(errs.ReasonJSONSchemaMismatch)) {
			t.Errorf("text bad output missing reason: %q", badBuf.String())
		}
	})

	t.Run("stream-json format mismatch emits error outcome", func(t *testing.T) {
		l, _ := newLoop(t, []modeltest.Turn{modeltest.Text(`{"extra":1}`)})
		var buf bytes.Buffer
		code := RunHeadlessStructured(context.Background(), l, "check", schema, FormatStreamJSON, &buf)
		if code != outcome.ExitError {
			t.Fatalf("stream-json mismatch exit=%d, want %d\n%s", code, outcome.ExitError, buf.String())
		}
		if !strings.Contains(buf.String(), string(errs.ReasonJSONSchemaMismatch)) {
			t.Errorf("stream-json output missing JSON_SCHEMA_MISMATCH:\n%s", buf.String())
		}
	})
}
