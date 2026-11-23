package tools

import (
	"strings"
	"testing"
)

// TOOL-1: the 14 core tools, gated per §9.0.
func TestCoreRegistry(t *testing.T) {
	r := Core()
	if len(r.All()) != 14 {
		t.Fatalf("core registry has %d tools, want 14", len(r.All()))
	}
	checks := map[string]Gating{
		"view_file": GatingAlways, "edit": GatingPolicy, "run_command": GatingPolicy,
		"google_search": GatingAlways, "update_plan": GatingPolicy, "delegate": GatingOff,
	}
	for name, want := range checks {
		tl, ok := r.Get(name)
		if !ok || tl.Gating != want {
			t.Errorf("%s: gating %v, want %v (ok=%v)", name, tl.Gating, want, ok)
		}
	}
	// delegate is off → not declared
	for _, d := range r.Declarations() {
		if d.Name == "delegate" {
			t.Error("delegate (off) should not be declared")
		}
	}
}

// TOOL-2: declarations are in fixed registration order.
func TestFixedOrder(t *testing.T) {
	r := Core()
	decls := r.Declarations()
	// the first declared tool is the first registered always/policy tool
	if decls[0].Name != "view_file" {
		t.Errorf("first declaration = %s, want view_file", decls[0].Name)
	}
	// order is stable across calls
	a := r.Declarations()
	b := r.Declarations()
	for i := range a {
		if a[i].Name != b[i].Name {
			t.Error("declaration order is not stable")
		}
	}
}

// EXT-3: a deferred tool is declared only once loaded.
func TestDeferredLoad(t *testing.T) {
	r := Core()
	r.Register(Tool{Name: "mcp_thing", Gating: GatingDeferred, Source: SourceMCP})
	for _, d := range r.Declarations() {
		if d.Name == "mcp_thing" {
			t.Fatal("deferred tool declared before load")
		}
	}
	r.Load("mcp_thing")
	found := false
	for _, d := range r.Declarations() {
		if d.Name == "mcp_thing" {
			found = true
		}
	}
	if !found {
		t.Error("deferred tool not declared after load")
	}
}

// TOOL-4: output is capped with head+tail and a size, overflow to artifact.
func TestCapOutput(t *testing.T) {
	small := "hello"
	c := CapOutput(small, 100)
	if c.Overflowed || c.Shown != small {
		t.Errorf("small output capped: %+v", c)
	}
	big := strings.Repeat("x", 10000)
	c = CapOutput(big, 1000)
	if !c.Overflowed || c.TotalBytes != 10000 || len(c.Shown) >= 10000 {
		t.Errorf("big output not capped: overflow=%v total=%d shown=%d", c.Overflowed, c.TotalBytes, len(c.Shown))
	}
	if !strings.Contains(c.Shown, "omitted") {
		t.Error("capped output missing the omission note")
	}
}
