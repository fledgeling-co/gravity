// Package agents defines Gravity's subagent kinds and caps (PRD §14.2).
// Subagents are goroutines in the Gravity process (AGENT-1); each kind has a tool
// subset (AGENT-2), and depth and concurrency are capped (AGENT-3).
package agents

import "time"

// Kind is a subagent kind (AGENT-2).
type Kind string

const (
	Explore Kind = "explore" // read and search only
	Review  Kind = "review"  // read, search, read-only commands; given the diff, not the transcript
	Worker  Kind = "worker"  // writes in its own worktree (AGENT-4), off by default
)

// Valid reports whether k is a known kind.
func (k Kind) Valid() bool {
	switch k {
	case Explore, Review, Worker:
		return true
	}
	return false
}

// Caps on delegation (AGENT-3).
const (
	MaxDepth       = 1 // subagents may not spawn subagents
	MaxConcurrency = 3
)

// Limits is a per-subagent token and wall-clock budget (AGENT-3).
type Limits struct {
	MaxTokens int
	MaxWall   time.Duration
}

var (
	readTools   = []string{"view_file", "view_file_outline", "grep_search", "find_by_name", "list_dir"}
	reviewExtra = []string{"run_command"} // read-only commands, enforced by policy
	workerExtra = []string{"edit", "write_to_file", "run_command"}
)

// ToolSubset returns the tool names a subagent of kind k may use (AGENT-2). The
// policy layer still gates each call; this is the declared subset.
func ToolSubset(k Kind) []string {
	out := append([]string{}, readTools...)
	switch k {
	case Review:
		out = append(out, reviewExtra...)
	case Worker:
		out = append(out, workerExtra...)
	}
	return out
}

// CanWrite reports whether a kind may write to the workspace (only Worker, in
// its own worktree — AGENT-4).
func CanWrite(k Kind) bool { return k == Worker }
