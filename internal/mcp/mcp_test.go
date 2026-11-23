package mcp

import (
	"testing"
	"time"
)

func TestShouldDefer(t *testing.T) {
	if ShouldDefer(20) {
		t.Error("20 tools should not defer")
	}
	if !ShouldDefer(21) {
		t.Error("over 20 tools should defer")
	}
}

// EXT-2: stdio servers start lazily and idle-stop; HTTP servers do not fork.
func TestLazyAndIdle(t *testing.T) {
	now := time.Date(2026, 11, 23, 8, 0, 0, 0, time.UTC)
	m := NewManager(10 * time.Minute)
	m.SetNow(func() time.Time { return now })
	m.Add(Server{Name: "stdio1", Transport: Stdio})
	m.Add(Server{Name: "router", Transport: HTTP})

	if m.Started("stdio1") {
		t.Error("stdio server should not be started before use")
	}
	m.EnsureStarted("stdio1")
	if !m.Started("stdio1") {
		t.Error("stdio server should start on first use")
	}
	// not idle yet
	if len(m.IdleServers()) != 0 {
		t.Error("server used just now is not idle")
	}
	// advance past the idle timeout
	now = now.Add(11 * time.Minute)
	idle := m.IdleServers()
	if len(idle) != 1 || idle[0] != "stdio1" {
		t.Errorf("idle servers = %v, want [stdio1]", idle)
	}
	// an HTTP server never idles
	m.EnsureStarted("router")
	now = now.Add(time.Hour)
	for _, n := range m.IdleServers() {
		if n == "router" {
			t.Error("HTTP server should never be idle-stopped")
		}
	}
}

// EXT-4: mid-session tool changes do not alter the declared list.
func TestFixedDeclarations(t *testing.T) {
	var s Session
	s.FixDeclarations([]string{"a", "b"})
	s.AddMidSession("c")
	if len(s.Declared()) != 2 {
		t.Errorf("declared changed mid-session: %v", s.Declared())
	}
	if len(s.Deferred()) != 1 || s.Deferred()[0] != "c" {
		t.Errorf("mid-session tool not deferred: %v", s.Deferred())
	}
}
