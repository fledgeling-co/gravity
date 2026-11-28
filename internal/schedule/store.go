package schedule

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/fledgeling-co/gravity/internal/errs"
	"github.com/fledgeling-co/gravity/internal/redact"
)

const (
	// FileName is the crash-safe persistence file inside a session directory.
	FileName = "schedules.json"
	// SchemaVersion is the persisted schedule store schema version.
	SchemaVersion = 1

	maxRunOutputBytes = 2048
	maxHistoryEntries = 50
)

// Status represents a scheduled task's lifecycle state.
type Status string

const (
	StatusActive    Status = "active"
	StatusPaused    Status = "paused"
	StatusStopped   Status = "stopped"
	StatusCompleted Status = "completed"
	StatusFailed    Status = "failed"
)

// RunRecord captures one bounded iteration of a scheduled task.
type RunRecord struct {
	Iteration  int       `json:"iteration"`
	StartedAt  time.Time `json:"started_at"`
	FinishedAt time.Time `json:"finished_at"`
	CostUSD    float64   `json:"cost_usd,omitempty"`
	Output     string    `json:"output,omitempty"`
	Error      string    `json:"error,omitempty"`
	Reason     string    `json:"reason,omitempty"`
}

// Task is a persistent, bounded recurring task owned by a Scheduler.
type Task struct {
	ID            string      `json:"id"`
	Spec          string      `json:"spec"`
	Prompt        string      `json:"prompt"`
	Status        Status      `json:"status"`
	Iterations    int         `json:"iterations"`
	MaxIterations int         `json:"max_iterations"`
	SpendUSD      float64     `json:"spend_usd"`
	MaxSpendUSD   float64     `json:"max_spend_usd,omitempty"`
	CreatedAt     time.Time   `json:"created_at"`
	UpdatedAt     time.Time   `json:"updated_at"`
	NextRunAt     time.Time   `json:"next_run_at,omitempty"`
	LastRunAt     time.Time   `json:"last_run_at,omitempty"`
	LastError     string      `json:"last_error,omitempty"`
	LastReason    string      `json:"last_reason,omitempty"`
	History       []RunRecord `json:"history,omitempty"`
}

type persistedStore struct {
	SchemaVersion int    `json:"schema_version"`
	NextID        int    `json:"next_id"`
	Tasks         []Task `json:"tasks"`
}

func cloneTask(t Task) Task {
	cp := t
	if len(t.History) > 0 {
		cp.History = make([]RunRecord, len(t.History))
		copy(cp.History, t.History)
	}
	return cp
}

func redactTask(t Task, red *redact.Redactor) Task {
	cp := cloneTask(t)
	if red == nil {
		return cp
	}
	cp.Prompt = red.Redact(cp.Prompt)
	cp.LastError = red.Redact(cp.LastError)
	for i := range cp.History {
		cp.History[i].Output = truncateText(red.Redact(cp.History[i].Output), maxRunOutputBytes)
		cp.History[i].Error = truncateText(red.Redact(cp.History[i].Error), maxRunOutputBytes)
	}
	return cp
}

func truncateText(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	return s[:maxBytes] + "...[truncated]"
}

func storePath(sessionDir string) string {
	if sessionDir == "" {
		return ""
	}
	return filepath.Join(sessionDir, FileName)
}

func loadPersistedStore(path string) (persistedStore, error) {
	if path == "" {
		return persistedStore{SchemaVersion: SchemaVersion}, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return persistedStore{SchemaVersion: SchemaVersion}, nil
		}
		return persistedStore{}, fmt.Errorf("read schedule store %s: %w", path, err)
	}
	var st persistedStore
	if err := json.Unmarshal(data, &st); err != nil {
		return persistedStore{}, fmt.Errorf("parse schedule store %s: %w", path, err)
	}
	if st.SchemaVersion > SchemaVersion {
		return persistedStore{}, errs.New(errs.ReasonSchemaTooNew,
			fmt.Sprintf("schedule store schema version %d is newer than supported %d", st.SchemaVersion, SchemaVersion),
			map[string]string{"file": path})
	}
	return st, nil
}

// savePersistedStore writes the schedule store atomically with 0600 permissions
// inside a 0700 parent directory, scrubbing all secrets before hitting disk.
func savePersistedStore(path string, nextID int, tasks []Task, red *redact.Redactor) error {
	if path == "" {
		return nil
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create schedule store dir: %w", err)
	}

	sanitized := make([]Task, len(tasks))
	for i, t := range tasks {
		sanitized[i] = redactTask(t, red)
	}
	payload, err := json.MarshalIndent(persistedStore{
		SchemaVersion: SchemaVersion,
		NextID:        nextID,
		Tasks:         sanitized,
	}, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal schedule store: %w", err)
	}
	payload = append(payload, '\n')

	tmp, err := os.CreateTemp(dir, "schedules-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp schedule store: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := func() { _ = os.Remove(tmpPath) }

	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		cleanup()
		return fmt.Errorf("chmod schedule store 0600: %w", err)
	}
	if _, err := tmp.Write(payload); err != nil {
		_ = tmp.Close()
		cleanup()
		return fmt.Errorf("write schedule store: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		cleanup()
		return fmt.Errorf("sync schedule store: %w", err)
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return fmt.Errorf("close schedule store: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		cleanup()
		return fmt.Errorf("rename schedule store: %w", err)
	}
	return nil
}
