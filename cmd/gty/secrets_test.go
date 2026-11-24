package main

import (
	"testing"

	"github.com/lprhodes/gravity/internal/policy"
)

// Only a host-only allow rule grants network; a scoped allow does not widen to
// every sandboxed command, and any deny naming a host refuses it.
func TestNetworkForHostRules(t *testing.T) {
	pol := policy.Policy{Rules: []policy.Rule{
		{Effect: policy.Allow, Host: "registry.npmjs.org"},
		{Effect: policy.Allow, Host: "scoped.example.com", Tool: "run_command"},
		{Effect: policy.Allow, Host: "denied.example.com"},
		{Effect: policy.Deny, Host: "denied.example.com", Tool: "run_command"},
	}}
	np := networkFor(pol)
	if !np.Allows("registry.npmjs.org:443") {
		t.Fatal("a host-only allow rule did not grant the host")
	}
	if np.Allows("scoped.example.com:443") {
		t.Fatal("an allow scoped to a tool granted network to every sandboxed command")
	}
	if np.Allows("denied.example.com:443") {
		t.Fatal("a deny naming the host was ignored")
	}
}
