package session

import (
	"fmt"

	"github.com/fledgeling-co/gravity/internal/errs"
)

// migration migrates a session directory from one schema version to the next.
type migration func(dir string) error

// migrations[v] takes a session at schema v to schema v+1 (SESS-6). It is empty
// while SchemaVersion is 1; each future bump adds its migration here.
var migrations = map[int]migration{}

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
