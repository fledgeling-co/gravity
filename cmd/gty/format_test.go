package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/fledgeling-co/gravity/internal/outcome"
)

func TestCLI3GlobalFormatProjections(t *testing.T) {
	// 1. JSON with projection on models list
	var buf bytes.Buffer
	handled, code := dispatchSubcommand([]string{"models", "list", "--format=json(id,input_per_m)"}, &buf)
	if !handled || code != outcome.ExitDone {
		t.Fatalf("models --format=json code=%d out=%s", code, buf.String())
	}
	var rows []map[string]any
	if err := json.Unmarshal(buf.Bytes(), &rows); err != nil || len(rows) == 0 {
		t.Fatalf("invalid json output: %v\n%s", err, buf.String())
	}
	if _, ok := rows[0]["id"]; !ok {
		t.Fatalf("missing projected key id: %+v", rows[0])
	}
	if _, leaked := rows[0]["description"]; leaked {
		t.Fatalf("unprojected key description should be omitted: %+v", rows[0])
	}

	// 2. CSV on tools list
	buf.Reset()
	handled, code = dispatchSubcommand([]string{"tools", "list", "--format=csv(name,gating)"}, &buf)
	if !handled || code != outcome.ExitDone || !strings.Contains(buf.String(), "name,gating") || !strings.Contains(buf.String(), "view_file,") {
		t.Fatalf("tools --format=csv code=%d out=%s", code, buf.String())
	}

	// 3. value projection on config list
	buf.Reset()
	handled, code = dispatchSubcommand([]string{"config", "list", "--format=value(key,value)"}, &buf)
	if !handled || code != outcome.ExitDone || !strings.Contains(buf.String(), "subscription.drive_agy\ttrue") {
		t.Fatalf("config --format=value code=%d out=%s", code, buf.String())
	}

	// 4. none suppresses stdout while keeping exit 0
	buf.Reset()
	handled, code = dispatchSubcommand([]string{"info", "--format=none"}, &buf)
	if !handled || code != outcome.ExitDone || buf.Len() != 0 {
		t.Fatalf("info --format=none code=%d len=%d", code, buf.Len())
	}

	// 5. invalid format is ExitUsage
	buf.Reset()
	handled, code = dispatchSubcommand([]string{"models", "list", "--format=xml"}, &buf)
	if !handled || code != outcome.ExitUsage {
		t.Fatalf("invalid --format=xml code=%d, want ExitUsage", code)
	}
}
