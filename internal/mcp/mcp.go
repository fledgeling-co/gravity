// Package mcp holds Gravity's MCP client policy (PRD §15.1): stdio servers start
// on first use and stop after an idle period, with an HTTP endpoint preferred
// over per-server processes (EXT-2); above a tool threshold, MCP tools are
// deferred behind tool_search (EXT-3); and adding or removing a tool mid-session
// never changes the declared tool list (EXT-4).
package mcp

import "time"

// DeferThreshold is the tool count above which MCP tools are deferred and reached
// through retrieval (EXT-3): Google advises this "once you pass roughly 20 to 30".
const DeferThreshold = 20

// ShouldDefer reports whether a tool count triggers deferral (EXT-3).
func ShouldDefer(toolCount int) bool { return toolCount > DeferThreshold }

// Transport is how a server is reached.
type Transport string

const (
	Stdio Transport = "stdio" // a child process, started lazily (EXT-2)
	HTTP  Transport = "http"  // an endpoint such as the router; no child process
)

// Server is a configured MCP server.
type Server struct {
	Name      string
	Transport Transport
	started   bool
	lastUsed  time.Time
}

// Manager starts stdio servers lazily and stops them after an idle period
// (EXT-2). HTTP servers never fork, so they are never idle-stopped.
type Manager struct {
	idle    time.Duration
	now     func() time.Time
	servers map[string]*Server
}

// NewManager builds a manager with an idle timeout.
func NewManager(idle time.Duration) *Manager {
	return &Manager{idle: idle, now: time.Now, servers: map[string]*Server{}}
}

// Add registers a server definition without starting it.
func (m *Manager) Add(s Server) { m.servers[s.Name] = &Server{Name: s.Name, Transport: s.Transport} }

// EnsureStarted starts a stdio server on first use (EXT-2) and marks it used.
// An HTTP server is considered always available.
func (m *Manager) EnsureStarted(name string) bool {
	s, ok := m.servers[name]
	if !ok {
		return false
	}
	if s.Transport == Stdio {
		s.started = true
	}
	s.lastUsed = m.now()
	return true
}

// Started reports whether a stdio server has been started.
func (m *Manager) Started(name string) bool {
	s, ok := m.servers[name]
	return ok && s.started
}

// IdleServers returns the names of started stdio servers idle longer than the
// timeout, which the caller stops (EXT-2). HTTP servers are never returned.
func (m *Manager) IdleServers() []string {
	var out []string
	cutoff := m.now().Add(-m.idle)
	for name, s := range m.servers {
		if s.Transport == Stdio && s.started && s.lastUsed.Before(cutoff) {
			out = append(out, name)
		}
	}
	return out
}

// Stop marks a stdio server stopped.
func (m *Manager) Stop(name string) {
	if s, ok := m.servers[name]; ok {
		s.started = false
	}
}

// SetNow overrides the clock (for tests).
func (m *Manager) SetNow(f func() time.Time) { m.now = f }

// Session fixes the declared MCP tool list for a session (EXT-4). Tools added
// after it is fixed go into a deferred pool reached through tool_search; they
// never change the declared list, which the transport resends every turn.
type Session struct {
	declared []string
	deferred []string
}

// FixDeclarations sets the declared tools for the session.
func (s *Session) FixDeclarations(tools []string) {
	s.declared = append([]string{}, tools...)
}

// Declared returns the fixed declared tools (EXT-4): stable for the session.
func (s *Session) Declared() []string { return append([]string{}, s.declared...) }

// AddMidSession adds a tool discovered mid-session to the deferred pool, not the
// declared list (EXT-4).
func (s *Session) AddMidSession(tool string) { s.deferred = append(s.deferred, tool) }

// Deferred returns the tools reachable only through retrieval.
func (s *Session) Deferred() []string { return append([]string{}, s.deferred...) }
