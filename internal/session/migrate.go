package session

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/fledgeling-co/gravity/internal/errs"
	"github.com/fledgeling-co/gravity/internal/redact"
)

// migration migrates a session directory from one schema version to the next.
type migration func(dir string) error

// migrations[v] takes a session at schema v to schema v+1 (SESS-6).
var migrations = map[int]migration{
	1: migrateV1ToV2,
}

// importMigrations migrates untrusted imported archives without probing host
// filesystem paths named inside the archive's workdir.
var importMigrations = map[int]migration{
	1: func(dir string) error { return migrateV1ToV2Opts(dir, false) },
}

// migrateV1ToV2 upgrades a schema v1 session directory to schema v2 (SESS-8).
// It preserves existing metadata fields, derives a redacted/sanitized default
// title from the first recorded user turn (or saved history) when none is set,
// and backfills git_branch from the recorded workdir's `.git/HEAD` when
// probeHostGit is true.
func migrateV1ToV2(dir string) error {
	return migrateV1ToV2Opts(dir, true)
}

func migrateV1ToV2Opts(dir string, probeHostGit bool) error {
	m, err := readMeta(dir)
	if err != nil {
		return err
	}
	if m.Title == "" {
		if evs, eerr := readEventsFile(filepath.Join(dir, logName)); eerr == nil {
			for _, ev := range evs {
				if ev.Type == EventUserTurn {
					if txt, ok := ev.Data["text"].(string); ok && txt != "" {
						m.Title = AutoTitle(redact.Redact(txt))
						if m.Title != "" {
							break
						}
					}
				}
			}
		}
		if m.Title == "" {
			if first := firstHistoryPrompt(filepath.Join(dir, historyName)); first != "" {
				m.Title = AutoTitle(redact.Redact(first))
			}
		}
	} else {
		m.Title = SanitizeWindowTitle(redact.Redact(m.Title))
	}
	if m.GitBranch == "" {
		if probeHostGit {
			if wdBytes, werr := os.ReadFile(filepath.Join(dir, workdirName)); werr == nil {
				if wd := strings.TrimSpace(string(wdBytes)); wd != "" {
					if br := DetectGitBranch(wd); br != "" {
						m.GitBranch = br
					}
				}
			}
		}
	} else {
		m.GitBranch = SanitizeWindowTitle(redact.Redact(m.GitBranch))
	}
	m.Schema = 2
	return writeMeta(dir, m)
}

// applyMigrations runs the registered migrations in order from `from` to `to`.
// A missing step is an error rather than a silent skip, so an un-migratable log
// is refused instead of misread.
func applyMigrations(dir string, from, to int, migs map[int]migration) error {
	for v := from; v < to; v++ {
		m, ok := migs[v]
		if !ok {
			return errs.New(errs.ReasonSchemaMigrationMissing,
				fmt.Sprintf("no migration from schema %d to %d", v, v+1),
				map[string]string{"from": fmt.Sprint(v), "to": fmt.Sprint(v + 1)})
		}
		if err := m(dir); err != nil {
			return err
		}
	}
	return nil
}
