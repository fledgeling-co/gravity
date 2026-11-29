package runtime

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/fledgeling-co/gravity/internal/errs"
	"github.com/fledgeling-co/gravity/internal/outcome"
)

// Structured JSON output validation for `--json-schema` (CLI-9).
//
// Implements a zero-dependency JSON Schema Draft-7 core validator supporting
// `type`, `required`, `properties`, `additionalProperties`, `items`, `minItems`,
// `maxItems`, `enum`, `const`, `minLength`, `maxLength`, `minimum`, `maximum`,
// `exclusiveMinimum`, `exclusiveMaximum`, `pattern`, and recursive nested
// objects/arrays. Validation failures return AIP-193 `JSON_SCHEMA_MISMATCH`.

const (
	maxJSONSchemaBytes = 256 << 10 // 256 KiB cap for loaded schema files
	maxSchemaDepth     = 64        // recursion guard for nested schemas/values
	maxPatternBytes    = 4096      // cap on regex pattern length
)

// JSONSchema is a validated, compiled-ready JSON Schema loaded from inline JSON
// or a schema file for `--json-schema` enforcement.
type JSONSchema struct {
	Raw    string
	Root   map[string]any
	Source string // "inline" or file path
	SHA256 string
}

// LoadJSONSchema loads and validates a JSON Schema from either an inline JSON
// object string (starting with '{') or a file path on disk.
func LoadJSONSchema(inlineOrFile string) (*JSONSchema, error) {
	spec := strings.TrimSpace(inlineOrFile)
	if spec == "" {
		return nil, fmt.Errorf("json schema cannot be empty")
	}

	var rawBytes []byte
	source := "inline"
	if strings.HasPrefix(spec, "{") {
		if len(spec) > maxJSONSchemaBytes {
			return nil, fmt.Errorf("inline json schema exceeds %d bytes", maxJSONSchemaBytes)
		}
		rawBytes = []byte(spec)
	} else {
		source = spec
		f, err := os.Open(spec)
		if err != nil {
			return nil, fmt.Errorf("open json schema %q: %w", spec, err)
		}
		defer f.Close()
		fi, err := f.Stat()
		if err != nil {
			return nil, fmt.Errorf("stat json schema %q: %w", spec, err)
		}
		if fi.IsDir() {
			return nil, fmt.Errorf("json schema path %q is a directory", spec)
		}
		limited, err := io.ReadAll(io.LimitReader(f, maxJSONSchemaBytes+1))
		if err != nil {
			return nil, fmt.Errorf("read json schema %q: %w", spec, err)
		}
		if len(limited) > maxJSONSchemaBytes {
			return nil, fmt.Errorf("json schema file %q exceeds %d bytes", spec, maxJSONSchemaBytes)
		}
		rawBytes = limited
	}

	val, err := decodeSingleJSON(rawBytes)
	if err != nil {
		return nil, fmt.Errorf("parse json schema (%s): %w", source, err)
	}
	root, ok := val.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("json schema (%s) must be a JSON object", source)
	}
	if err := validateSchemaNode(root, "$", 0); err != nil {
		return nil, fmt.Errorf("invalid json schema (%s): %w", source, err)
	}

	canon, err := json.Marshal(root)
	if err != nil {
		return nil, fmt.Errorf("canonicalize json schema: %w", err)
	}
	sum := sha256.Sum256(canon)
	return &JSONSchema{
		Raw:    string(canon),
		Root:   root,
		Source: source,
		SHA256: hex.EncodeToString(sum[:]),
	}, nil
}

// PromptInstruction returns a user-turn formatting instruction constraining the
// model's final output to a single JSON value matching schema. Placing it in
// user-turn content keeps the cached system prefix byte-stable (CTX-1).
func PromptInstruction(schema *JSONSchema) string {
	if schema == nil {
		return ""
	}
	return "Respond with ONLY a single valid JSON value conforming strictly to this JSON Schema (no surrounding prose, explanations, or extra keys unless permitted by the schema):\n```json\n" + schema.Raw + "\n```"
}

// ExtractJSONPayload extracts a single JSON value from text, tolerating either
// raw JSON or a single fenced ```json ... ``` code block, while rejecting
// trailing non-whitespace garbage or multiple top-level values.
func ExtractJSONPayload(text string) (string, error) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return "", errors.New("model output is empty; expected JSON")
	}
	if strings.HasPrefix(trimmed, "```") {
		nl := strings.IndexByte(trimmed, '\n')
		if nl < 0 {
			return "", errors.New("unterminated fenced code block in model output")
		}
		lang := strings.ToLower(strings.TrimSpace(trimmed[3:nl]))
		if lang != "" && lang != "json" {
			return "", fmt.Errorf("unexpected fenced code block language %q; expected json", lang)
		}
		rest := trimmed[nl+1:]
		closeIdx := strings.LastIndex(rest, "```")
		if closeIdx < 0 {
			return "", errors.New("unterminated fenced json block in model output")
		}
		after := strings.TrimSpace(rest[closeIdx+3:])
		if after != "" {
			return "", errors.New("unexpected trailing text after fenced json block")
		}
		trimmed = strings.TrimSpace(rest[:closeIdx])
		if trimmed == "" {
			return "", errors.New("fenced json block is empty")
		}
	}
	return trimmed, nil
}

// ValidateStructuredOutput parses text as JSON and validates it strictly
// against schema. Any parse or constraint violation returns an AIP-193
// `JSON_SCHEMA_MISMATCH` error detailing the violating path(s).
func ValidateStructuredOutput(schema *JSONSchema, text string) (any, error) {
	if schema == nil || schema.Root == nil {
		return nil, errs.New(errs.ReasonJSONSchemaMismatch, "no JSON schema provided for validation", nil)
	}
	payload, err := ExtractJSONPayload(text)
	if err != nil {
		return nil, errs.New(errs.ReasonJSONSchemaMismatch, err.Error(), map[string]string{
			"path": "$",
		})
	}
	val, err := decodeSingleJSON([]byte(payload))
	if err != nil {
		return nil, errs.New(errs.ReasonJSONSchemaMismatch, fmt.Sprintf("output is not valid JSON: %v", err), map[string]string{
			"path": "$",
		})
	}
	var violations []string
	validateValue(schema.Root, val, "$", 0, &violations)
	if len(violations) > 0 {
		msg := fmt.Sprintf("output does not conform to --json-schema (%d violation(s)): %s", len(violations), strings.Join(violations, "; "))
		return nil, errs.New(errs.ReasonJSONSchemaMismatch, msg, map[string]string{
			"violations": strings.Join(violations, "; "),
			"schemaHash": schema.SHA256,
		})
	}
	return val, nil
}

// RunHeadlessStructured runs one headless turn with `--json-schema` injected
// into the user turn (preserving CTX-1) and validates the final response before
// writing output. Fails closed with `JSON_SCHEMA_MISMATCH` (ExitError) if the
// response does not conform.
func RunHeadlessStructured(ctx context.Context, l *Loop, prompt string, schema *JSONSchema, format OutputFormat, w io.Writer) int {
	if schema == nil {
		return RunHeadless(ctx, l, prompt, format, w)
	}
	userPrompt := PromptInstruction(schema) + "\n\n" + prompt
	if format == FormatStreamJSON {
		res, runErr := runLoopStreamJSON(ctx, l, userPrompt, w, 0, schema)
		if runErr != nil {
			return outcome.ExitError
		}
		return res.Outcome.ExitCode()
	}

	res, runErr := l.Run(ctx, userPrompt)
	var structured any
	var schemaErr error
	if runErr == nil && (res.Outcome == outcome.Done || res.Outcome == outcome.DoneUnverified) {
		structured, schemaErr = ValidateStructuredOutput(schema, res.Text)
	}

	if format == FormatJSON {
		out := struct {
			headlessResult
			Structured any `json:"structured,omitempty"`
		}{
			headlessResult: headlessResult{
				Outcome:  string(res.Outcome),
				ExitCode: res.Outcome.ExitCode(),
				Model:    l.Model,
				Text:     res.Text,
				Reason:   res.Reason,
				Turns:    res.Turns,
			},
			Structured: structured,
		}
		out.Usage.Input = res.Usage.InputTokens
		out.Usage.Output = res.Usage.OutputTokens
		out.Usage.Cached = res.Usage.CachedInputTokens
		out.Usage.Thought = res.Usage.ThoughtTokens
		if c, ok := l.usageCost(res.Usage); ok {
			out.CostUSD = &c
		}
		if runErr != nil {
			out.Outcome = string(outcome.Error)
			out.ExitCode = outcome.ExitError
			out.Reason = runErr.Error()
		} else if schemaErr != nil {
			out.Outcome = string(outcome.Error)
			out.ExitCode = outcome.ExitError
			out.Reason = schemaErr.Error()
			out.Structured = nil
		}
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		_ = enc.Encode(out)
		return out.ExitCode
	}

	// Text format: emit validated JSON payload on success, or error on failure.
	if runErr != nil {
		fmt.Fprintln(w, "error:", runErr)
		return outcome.ExitError
	}
	if schemaErr != nil {
		fmt.Fprintln(w, "error:", schemaErr)
		return outcome.ExitError
	}
	if structured != nil {
		b, err := json.Marshal(structured)
		if err == nil {
			fmt.Fprintln(w, string(b))
		} else {
			fmt.Fprintln(w, res.Text)
		}
	} else if res.Text != "" {
		fmt.Fprintln(w, res.Text)
	}
	if res.Reason != "" && res.Outcome != outcome.Done {
		fmt.Fprintf(w, "[%s] %s\n", res.Outcome, res.Reason)
	}
	return res.Outcome.ExitCode()
}

func decodeSingleJSON(data []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var val any
	if err := dec.Decode(&val); err != nil {
		return nil, err
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		if err == nil {
			return nil, errors.New("unexpected trailing JSON token")
		}
		return nil, fmt.Errorf("unexpected trailing data: %w", err)
	}
	return val, nil
}

// allowedSchemaKeywords is the exact set of JSON Schema keywords permitted in
// `--json-schema` (CLI-9): the validated Draft-7 core subset plus harmless
// metadata annotations. Every other keyword (such as `$ref`, `$defs`, `oneOf`,
// `anyOf`, `allOf`, `not`, `if`/`then`/`else`, `patternProperties`,
// `uniqueItems`, `multipleOf`, `minProperties`, `maxProperties`,
// `propertyNames`, `dependencies`, `dependentRequired`, `contains`, `format`)
// is rejected at load time so `--json-schema` never fails open.
var allowedSchemaKeywords = map[string]bool{
	"type":                 true,
	"required":             true,
	"properties":           true,
	"additionalProperties": true,
	"items":                true,
	"enum":                 true,
	"const":                true,
	"minLength":            true,
	"maxLength":            true,
	"minItems":             true,
	"maxItems":             true,
	"minimum":              true,
	"maximum":              true,
	"exclusiveMinimum":     true,
	"exclusiveMaximum":     true,
	"pattern":              true,
	"$schema":              true,
	"$id":                  true,
	"title":                true,
	"description":          true,
	"default":              true,
	"examples":             true,
	"$comment":             true,
}

func validateSchemaNode(node map[string]any, path string, depth int) error {
	if depth > maxSchemaDepth {
		return fmt.Errorf("%s: schema nesting depth exceeds %d", path, maxSchemaDepth)
	}
	keys := make([]string, 0, len(node))
	for k := range node {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if !allowedSchemaKeywords[k] {
			return fmt.Errorf("%s.%s: unsupported JSON Schema keyword (only core Draft-7 keywords and metadata annotations are supported)", path, k)
		}
	}
	if rawType, ok := node["type"]; ok {
		switch t := rawType.(type) {
		case string:
			if !validSchemaTypeName(t) {
				return fmt.Errorf("%s.type: unknown JSON Schema type %q", path, t)
			}
		case []any:
			if len(t) == 0 {
				return fmt.Errorf("%s.type: type array cannot be empty", path)
			}
			for i, item := range t {
				s, ok := item.(string)
				if !ok || !validSchemaTypeName(s) {
					return fmt.Errorf("%s.type[%d]: invalid JSON Schema type %v", path, i, item)
				}
			}
		default:
			return fmt.Errorf("%s.type: must be a string or array of strings", path)
		}
	}
	if req, ok := node["required"]; ok {
		arr, ok := req.([]any)
		if !ok {
			return fmt.Errorf("%s.required: must be an array of strings", path)
		}
		for i, item := range arr {
			if _, ok := item.(string); !ok {
				return fmt.Errorf("%s.required[%d]: must be a string", path, i)
			}
		}
	}
	if props, ok := node["properties"]; ok {
		pm, ok := props.(map[string]any)
		if !ok {
			return fmt.Errorf("%s.properties: must be an object", path)
		}
		for k, sub := range pm {
			sm, ok := sub.(map[string]any)
			if !ok {
				return fmt.Errorf("%s.properties.%s: must be a schema object", path, k)
			}
			if err := validateSchemaNode(sm, path+".properties."+k, depth+1); err != nil {
				return err
			}
		}
	}
	if ap, ok := node["additionalProperties"]; ok {
		switch v := ap.(type) {
		case bool:
		case map[string]any:
			if err := validateSchemaNode(v, path+".additionalProperties", depth+1); err != nil {
				return err
			}
		default:
			return fmt.Errorf("%s.additionalProperties: must be a boolean or schema object", path)
		}
	}
	if items, ok := node["items"]; ok {
		switch v := items.(type) {
		case bool:
		case map[string]any:
			if err := validateSchemaNode(v, path+".items", depth+1); err != nil {
				return err
			}
		default:
			return fmt.Errorf("%s.items: must be a schema object or boolean", path)
		}
	}
	if enumVal, ok := node["enum"]; ok {
		arr, ok := enumVal.([]any)
		if !ok || len(arr) == 0 {
			return fmt.Errorf("%s.enum: must be a non-empty array", path)
		}
	}
	for _, k := range []string{"minLength", "maxLength", "minItems", "maxItems"} {
		if raw, ok := node[k]; ok {
			n, ok := jsonNonNegInt(raw)
			if !ok || n < 0 {
				return fmt.Errorf("%s.%s: must be a non-negative integer", path, k)
			}
		}
	}
	for _, k := range []string{"minimum", "maximum", "exclusiveMinimum", "exclusiveMaximum"} {
		if raw, ok := node[k]; ok {
			if _, ok := jsonFloat(raw); !ok {
				return fmt.Errorf("%s.%s: must be a finite number", path, k)
			}
		}
	}
	if patRaw, ok := node["pattern"]; ok {
		pat, ok := patRaw.(string)
		if !ok {
			return fmt.Errorf("%s.pattern: must be a string", path)
		}
		if len(pat) > maxPatternBytes {
			return fmt.Errorf("%s.pattern: exceeds %d bytes", path, maxPatternBytes)
		}
		if _, err := regexp.Compile(pat); err != nil {
			return fmt.Errorf("%s.pattern: invalid regexp %q: %w", path, pat, err)
		}
	}
	return nil
}

func validSchemaTypeName(t string) bool {
	switch t {
	case "object", "array", "string", "number", "integer", "boolean", "null":
		return true
	default:
		return false
	}
}

func validateValue(schema map[string]any, val any, path string, depth int, violations *[]string) {
	if depth > maxSchemaDepth {
		*violations = append(*violations, fmt.Sprintf("%s: value nesting exceeds %d", path, maxSchemaDepth))
		return
	}

	// 1. type
	if rawType, ok := schema["type"]; ok {
		if !matchesSchemaType(rawType, val) {
			*violations = append(*violations, fmt.Sprintf("%s: expected type %v, got %s", path, rawType, jsonTypeOf(val)))
			return
		}
	}

	// 2. const
	if want, ok := schema["const"]; ok {
		if !jsonEqual(want, val) {
			*violations = append(*violations, fmt.Sprintf("%s: value does not match const", path))
		}
	}

	// 3. enum
	if rawEnum, ok := schema["enum"]; ok {
		if arr, ok := rawEnum.([]any); ok {
			matched := false
			for _, cand := range arr {
				if jsonEqual(cand, val) {
					matched = true
					break
				}
			}
			if !matched {
				*violations = append(*violations, fmt.Sprintf("%s: value not in enum", path))
			}
		}
	}

	// 4. string constraints
	if s, ok := val.(string); ok {
		runeLen := utf8.RuneCountInString(s)
		if rawMin, ok := schema["minLength"]; ok {
			if minL, ok := jsonNonNegInt(rawMin); ok && runeLen < minL {
				*violations = append(*violations, fmt.Sprintf("%s: length %d < minLength %d", path, runeLen, minL))
			}
		}
		if rawMax, ok := schema["maxLength"]; ok {
			if maxL, ok := jsonNonNegInt(rawMax); ok && runeLen > maxL {
				*violations = append(*violations, fmt.Sprintf("%s: length %d > maxLength %d", path, runeLen, maxL))
			}
		}
		if rawPat, ok := schema["pattern"]; ok {
			if pat, ok := rawPat.(string); ok {
				if re, err := regexp.Compile(pat); err == nil && !re.MatchString(s) {
					*violations = append(*violations, fmt.Sprintf("%s: string does not match pattern %q", path, pat))
				}
			}
		}
	}

	// 5. numeric constraints
	if f, ok := jsonFloat(val); ok {
		if rawMin, ok := schema["minimum"]; ok {
			if minV, ok := jsonFloat(rawMin); ok && f < minV {
				*violations = append(*violations, fmt.Sprintf("%s: %v < minimum %v", path, f, minV))
			}
		}
		if rawMax, ok := schema["maximum"]; ok {
			if maxV, ok := jsonFloat(rawMax); ok && f > maxV {
				*violations = append(*violations, fmt.Sprintf("%s: %v > maximum %v", path, f, maxV))
			}
		}
		if rawExMin, ok := schema["exclusiveMinimum"]; ok {
			if minV, ok := jsonFloat(rawExMin); ok && f <= minV {
				*violations = append(*violations, fmt.Sprintf("%s: %v <= exclusiveMinimum %v", path, f, minV))
			}
		}
		if rawExMax, ok := schema["exclusiveMaximum"]; ok {
			if maxV, ok := jsonFloat(rawExMax); ok && f >= maxV {
				*violations = append(*violations, fmt.Sprintf("%s: %v >= exclusiveMaximum %v", path, f, maxV))
			}
		}
	}

	// 6. object constraints
	if obj, ok := val.(map[string]any); ok {
		if rawReq, ok := schema["required"]; ok {
			if arr, ok := rawReq.([]any); ok {
				for _, r := range arr {
					if key, ok := r.(string); ok {
						if _, exists := obj[key]; !exists {
							*violations = append(*violations, fmt.Sprintf("%s.%s: missing required property", path, key))
						}
					}
				}
			}
		}
		props, _ := schema["properties"].(map[string]any)
		// Validate keys in deterministic sorted order for reproducible error messages.
		keys := make([]string, 0, len(obj))
		for k := range obj {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			childPath := path + "." + k
			if props != nil {
				if sub, hasProp := props[k]; hasProp {
					if sm, ok := sub.(map[string]any); ok {
						validateValue(sm, obj[k], childPath, depth+1, violations)
					}
					continue
				}
			}
			if ap, hasAP := schema["additionalProperties"]; hasAP {
				switch apv := ap.(type) {
				case bool:
					if !apv {
						*violations = append(*violations, fmt.Sprintf("%s: additional property %q is not allowed", path, k))
					}
				case map[string]any:
					validateValue(apv, obj[k], childPath, depth+1, violations)
				}
			}
		}
	}

	// 7. array constraints
	if arr, ok := val.([]any); ok {
		if rawMin, ok := schema["minItems"]; ok {
			if minI, ok := jsonNonNegInt(rawMin); ok && len(arr) < minI {
				*violations = append(*violations, fmt.Sprintf("%s: length %d < minItems %d", path, len(arr), minI))
			}
		}
		if rawMax, ok := schema["maxItems"]; ok {
			if maxI, ok := jsonNonNegInt(rawMax); ok && len(arr) > maxI {
				*violations = append(*violations, fmt.Sprintf("%s: length %d > maxItems %d", path, len(arr), maxI))
			}
		}
		if rawItems, ok := schema["items"]; ok {
			switch it := rawItems.(type) {
			case bool:
				if !it && len(arr) > 0 {
					*violations = append(*violations, fmt.Sprintf("%s: array items are disallowed", path))
				}
			case map[string]any:
				for i, elem := range arr {
					validateValue(it, elem, fmt.Sprintf("%s[%d]", path, i), depth+1, violations)
				}
			}
		}
	}
}

func matchesSchemaType(rawType, val any) bool {
	switch t := rawType.(type) {
	case string:
		return matchesSingleType(t, val)
	case []any:
		for _, item := range t {
			if s, ok := item.(string); ok && matchesSingleType(s, val) {
				return true
			}
		}
		return false
	default:
		return false
	}
}

func matchesSingleType(want string, val any) bool {
	switch want {
	case "null":
		return val == nil
	case "boolean":
		_, ok := val.(bool)
		return ok
	case "string":
		_, ok := val.(string)
		return ok
	case "array":
		_, ok := val.([]any)
		return ok
	case "object":
		_, ok := val.(map[string]any)
		return ok
	case "number":
		_, ok := jsonFloat(val)
		return ok
	case "integer":
		return isJSONInteger(val)
	default:
		return false
	}
}

func jsonTypeOf(val any) string {
	switch val.(type) {
	case nil:
		return "null"
	case bool:
		return "boolean"
	case string:
		return "string"
	case []any:
		return "array"
	case map[string]any:
		return "object"
	case json.Number, float64, int, int64:
		if isJSONInteger(val) {
			return "integer"
		}
		return "number"
	default:
		return fmt.Sprintf("%T", val)
	}
}

func jsonFloat(val any) (float64, bool) {
	switch v := val.(type) {
	case json.Number:
		f, err := v.Float64()
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false
		}
		return f, true
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return 0, false
		}
		return v, true
	case int:
		return float64(v), true
	case int64:
		return float64(v), true
	default:
		return 0, false
	}
}

func isJSONInteger(val any) bool {
	switch v := val.(type) {
	case json.Number:
		if _, err := v.Int64(); err == nil {
			return true
		}
		f, err := v.Float64()
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return false
		}
		return math.Trunc(f) == f
	case float64:
		return !math.IsNaN(v) && !math.IsInf(v, 0) && math.Trunc(v) == v
	case int, int64:
		return true
	default:
		return false
	}
}

func jsonNonNegInt(val any) (int, bool) {
	switch v := val.(type) {
	case json.Number:
		if n, err := v.Int64(); err == nil {
			if n < 0 || uint64(n) > uint64(math.MaxInt) {
				return 0, false
			}
			return int(n), true
		}
	case int:
		if v < 0 {
			return 0, false
		}
		return v, true
	case int64:
		if v < 0 || uint64(v) > uint64(math.MaxInt) {
			return 0, false
		}
		return int(v), true
	}
	if !isJSONInteger(val) {
		return 0, false
	}
	f, ok := jsonFloat(val)
	// Use strict `<` because float64(math.MaxInt) rounds up to 2^63 on 64-bit,
	// where int(f) would overflow to math.MinInt.
	if !ok || f < 0 || f >= float64(math.MaxInt) {
		return 0, false
	}
	return int(f), true
}

func jsonEqual(a, b any) bool {
	if fa, oka := jsonFloat(a); oka {
		fb, okb := jsonFloat(b)
		return okb && fa == fb
	}
	if _, okb := jsonFloat(b); okb {
		return false
	}
	switch va := a.(type) {
	case nil:
		return b == nil
	case bool:
		vb, ok := b.(bool)
		return ok && va == vb
	case string:
		vb, ok := b.(string)
		return ok && va == vb
	case []any:
		vb, ok := b.([]any)
		if !ok || len(va) != len(vb) {
			return false
		}
		for i := range va {
			if !jsonEqual(va[i], vb[i]) {
				return false
			}
		}
		return true
	case map[string]any:
		vb, ok := b.(map[string]any)
		if !ok || len(va) != len(vb) {
			return false
		}
		for k, av := range va {
			bv, exists := vb[k]
			if !exists || !jsonEqual(av, bv) {
				return false
			}
		}
		return true
	default:
		return false
	}
}
