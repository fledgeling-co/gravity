package tools

import "fmt"

// DefaultOutputCap is the default per-tool-output text cap (TOOL-4): 32 KB.
const DefaultOutputCap = 32 * 1024

// Capped is the result of capping tool output (TOOL-4).
type Capped struct {
	Shown      string // what the model sees
	Overflowed bool   // true when the full output went to an artifact
	TotalBytes int    // the full output size
}

// CapOutput caps output at maxBytes (TOOL-4). Under the cap it is returned
// unchanged; over it, the model receives the head, the tail, the total size and
// a pointer to the artifact that holds the full output.
func CapOutput(s string, maxBytes int) Capped {
	if maxBytes <= 0 {
		maxBytes = DefaultOutputCap
	}
	if len(s) <= maxBytes {
		return Capped{Shown: s, TotalBytes: len(s)}
	}
	half := maxBytes / 2
	head := s[:half]
	tail := s[len(s)-half:]
	shown := fmt.Sprintf("%s\n… %d bytes omitted; full output in the artifact …\n%s", head, len(s)-2*half, tail)
	return Capped{Shown: shown, Overflowed: true, TotalBytes: len(s)}
}
