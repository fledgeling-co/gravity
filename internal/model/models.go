package model

import (
	"fmt"
	"sort"
)

// Model is a backend-served model (MODEL-11): ids are data, not code. The
// registry is seeded with the Gemini 4 family and its known prices (§8.2), and a
// backend's live list or config can add to or override it (MODEL-7, MODEL-11).
type Model struct {
	ID              string
	Description     string
	Role            string
	DefaultThinking ThinkingLevel
	Levels          []ThinkingLevel
	Price           Price // introductory per-million prices (§8.2); double on 1 Dec 2026
}

var publicLevels = []ThinkingLevel{ThinkingLow, ThinkingMedium, ThinkingHigh}

// builtins are the Gemini 4 family with introductory prices (§8.2). These are a
// default shipped as data; the owner overrides them in config as prices change.
var builtins = []Model{
	{ID: "gemini-4-argon", Role: "main", Description: "efficient frontier reasoning, lower spend per turn",
		DefaultThinking: ThinkingMedium, Levels: publicLevels, Price: Price{2, 0.10, 10}},
	{ID: "gemini-4-carbon", Role: "hard", Description: "latest model for coding, reasoning and agents",
		DefaultThinking: ThinkingMedium, Levels: publicLevels, Price: Price{2, 0.10, 10}},
	{ID: "gemini-4-neon", Role: "candidate", Description: "frontier intelligence, fast end-to-end completion",
		DefaultThinking: ThinkingHigh, Levels: publicLevels, Price: Price{3, 0.15, 15}},
	{ID: "gemini-4-hydrogen", Role: "subagent", Description: "speed and efficiency for everyday coding",
		DefaultThinking: ThinkingHigh, Levels: publicLevels, Price: Price{1.50, 0.075, 7.50}},
}

// DefaultModelID is the starting default main-loop model (MODEL-11); the active
// default ultimately lives in config.
const DefaultModelID = "gemini-4-argon"

// Registry holds the known models.
type Registry struct {
	byID      map[string]Model
	defaultID string
}

// NewRegistry returns a registry seeded with the built-in Gemini 4 family.
func NewRegistry() *Registry {
	r := &Registry{byID: map[string]Model{}, defaultID: DefaultModelID}
	for _, m := range builtins {
		r.byID[m.ID] = m
	}
	return r
}

// Register adds or overrides a model (MODEL-7 price override, MODEL-11 live list).
func (r *Registry) Register(m Model) { r.byID[m.ID] = m }

// Get returns a model by id.
func (r *Registry) Get(id string) (Model, bool) { m, ok := r.byID[id]; return m, ok }

// List returns every model, sorted by id.
func (r *Registry) List() []Model {
	out := make([]Model, 0, len(r.byID))
	for _, m := range r.byID {
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// SetDefault sets the default model, which must be registered.
func (r *Registry) SetDefault(id string) error {
	if _, ok := r.byID[id]; !ok {
		return fmt.Errorf("unknown model %q", id)
	}
	r.defaultID = id
	return nil
}

// Default returns the default model.
func (r *Registry) Default() (Model, bool) { return r.Get(r.defaultID) }
