// Package eval is Gravity's evaluation harness (PRD §18). It records every run
// with its full accounting (EVAL-1), computes the paired comparison that is the
// unit of evidence (EVAL-2), names every field a published number must carry
// (EVAL-7), splits tasks once into development and held-out sets (EVAL-8), and
// scans a trace for answer-lookup leaks (EVAL-6). The SQLite backend and the
// suite adapters are built on this; live baselines need metered/subscription
// access (M0).
package eval

import (
	"crypto/sha256"
	"encoding/hex"
	"math"
	"math/rand"
	"strings"
)

// TokenCounts is usage by kind (EVAL-1).
type TokenCounts struct {
	Input       int
	CachedInput int
	Output      int
	Thought     int
}

// Run is one recorded evaluation run (EVAL-1).
type Run struct {
	Suite         string      `json:"suite,omitempty"`
	TaskID        string      `json:"task_id,omitempty"`
	ConfigHash    string      `json:"config_hash"`
	PromptHash    string      `json:"prompt_hash"`
	Model         string      `json:"model"`
	ThinkingLevel string      `json:"thinking_level"`
	Backend       string      `json:"backend"`
	Outcome       string      `json:"outcome"`
	Verified      bool        `json:"verified"`
	Tokens        TokenCounts `json:"tokens"`
	Dollars       float64     `json:"dollars"`
	WallMS        int64       `json:"wall_ms"`
	PeakRSSBytes  int64       `json:"peak_rss_bytes"`
	ProcessCount  int         `json:"process_count"`
	TracePath     string      `json:"trace_path,omitempty"`
	LeakFlags     []string    `json:"leak_flags,omitempty"`
	Timestamp     string      `json:"timestamp,omitempty"`
}

// ConfigHash is the stable hash of a run's configuration (EVAL-1), including the
// prompt hash (PROMPT-6), so runs with the same config group together.
func ConfigHash(model, thinking, backend, promptHash string, extra ...string) string {
	parts := append([]string{model, thinking, backend, promptHash}, extra...)
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:])
}

// Store persists runs. The production backend is SQLite; MemStore is for tests.
type Store interface {
	Save(Run) error
	All() []Run
}

// MemStore is an in-memory Store.
type MemStore struct{ runs []Run }

func (m *MemStore) Save(r Run) error { m.runs = append(m.runs, r); return nil }
func (m *MemStore) All() []Run       { return append([]Run{}, m.runs...) }

// PairedStats is the mean paired difference and its 95% interval (EVAL-2).
type PairedStats struct {
	N     int
	Mean  float64
	Lower float64
	Upper float64
}

// Paired computes the per-task mean paired difference and a 95% interval, the
// large-sample normal approximation (mean ± 1.96·SE) (EVAL-2). The release gate
// reads Lower (the lower bound of the interval).
func Paired(diffs []float64) PairedStats {
	n := len(diffs)
	if n == 0 {
		return PairedStats{}
	}
	var sum float64
	for _, d := range diffs {
		sum += d
	}
	mean := sum / float64(n)
	if n == 1 {
		return PairedStats{N: 1, Mean: mean, Lower: mean, Upper: mean}
	}
	var ss float64
	for _, d := range diffs {
		ss += (d - mean) * (d - mean)
	}
	sd := math.Sqrt(ss / float64(n-1))
	se := sd / math.Sqrt(float64(n))
	return PairedStats{N: n, Mean: mean, Lower: mean - 1.96*se, Upper: mean + 1.96*se}
}

// ReportHeader is the metadata every published number must carry (EVAL-7).
type ReportHeader struct {
	SuiteVersion   string
	GravityVersion string
	PromptHash     string
	Model          string
	ThinkingLevel  string
	Backend        string
	RunCount       int
	Date           string
}

// Complete reports whether every field is set (EVAL-7): a number missing any is
// not publishable.
func (h ReportHeader) Complete() bool {
	return h.SuiteVersion != "" && h.GravityVersion != "" && h.PromptHash != "" &&
		h.Model != "" && h.ThinkingLevel != "" && h.Backend != "" && h.RunCount > 0 && h.Date != ""
}

// Split divides tasks once into a development set and a held-out set (EVAL-8).
// The split is deterministic for a seed, so it is stable across runs; published
// numbers come from the held-out set only.
func Split(tasks []string, heldoutFraction float64, seed int64) (dev, heldout []string) {
	shuffled := append([]string{}, tasks...)
	r := rand.New(rand.NewSource(seed))
	r.Shuffle(len(shuffled), func(i, j int) { shuffled[i], shuffled[j] = shuffled[j], shuffled[i] })
	h := int(float64(len(shuffled)) * heldoutFraction)
	return shuffled[h:], shuffled[:h]
}

// ScanForLeak returns any answer strings found in a trace (EVAL-6): a pass whose
// trace contains the fix it was supposed to produce may have read it from git
// history rather than solved the task.
func ScanForLeak(trace string, answers []string) []string {
	var found []string
	for _, a := range answers {
		if a != "" && strings.Contains(trace, a) {
			found = append(found, a)
		}
	}
	return found
}
