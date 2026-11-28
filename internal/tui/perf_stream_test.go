package tui

import (
	"fmt"
	"sort"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/fledgeling-co/gravity/internal/perf"
)

// PERF-6 (PRD §19, TUI-9): keystroke-to-screen latency while streaming must
// stay under 50 ms at p95. This drives the real Bubble Tea Model Update+View
// cycle while a multi-kilobyte markdown reply streams in chunks.
func TestPERF6_StreamingKeystrokeLatencyP95(t *testing.T) {
	m := New(true, WithContext("gemini-4-argon", "auto", "/work/gravity"))
	m = upd(m, tea.WindowSizeMsg{Width: 110, Height: 36})

	// Seed an active streaming turn with realistic markdown transcript chunks.
	m = upd(m, EvText{Text: "## Summary\n\n"})

	const samples = 60
	latencies := make([]time.Duration, 0, samples)
	chunk := "Investigating `internal/runtime/loop.go` and verifying edit safety across turns.\n"

	for i := 0; i < samples; i++ {
		// Stream incoming text chunks before the user presses a key.
		m = upd(m, EvText{Text: fmt.Sprintf("- Turn chunk %d: %s", i+1, chunk)})

		t0 := time.Now()
		m = upd(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'a' + rune(i%26)}})
		rendered := m.View()
		dt := time.Since(t0)
		if rendered == "" {
			t.Fatalf("empty View() at sample %d", i)
		}
		latencies = append(latencies, dt)
	}

	sort.Slice(latencies, func(i, j int) bool { return latencies[i] < latencies[j] })
	p95 := latencies[(len(latencies)*95)/100]
	maxAllowed := time.Duration(perf.StreamKeystrokeMaxMS) * time.Millisecond
	t.Logf("PERF-6 streaming keystroke-to-screen: p50=%v p95=%v max=%v (budget <=%v)",
		latencies[len(latencies)/2], p95, latencies[len(latencies)-1], maxAllowed)
	if p95 > maxAllowed {
		t.Fatalf("PERF-6 p95 keystroke-to-screen latency %v exceeded budget %v", p95, maxAllowed)
	}
}
