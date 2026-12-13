package store

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

// TestMigrateStepWithStaleSchema is the race TestOpenConcurrentMigrations
// hits now and then, made deterministic: handle B loads the schema while
// view_states exists, handle A then applies the step that drops it, and B
// applies the next one, which renames another table to view_states. B's
// copy of the schema is stale, and the rename used to fail on it ("there
// is already another table … view_states"). Control: the same steps on one
// handle.
func TestMigrateStepWithStaleSchema(t *testing.T) {
	ctx := context.Background()

	drop := -1
	for i, s := range schema {
		if strings.HasPrefix(s, "DROP TABLE view_states") {
			drop = i
		}
	}

	if drop < 0 || !strings.Contains(schema[drop+1], "RENAME TO view_states") {
		t.Fatal("the schema no longer drops and renames view_states in consecutive steps")
	}

	full := schema
	t.Cleanup(func() { schema = full })

	for _, sameHandle := range []bool{false, true} {
		path := filepath.Join(t.TempDir(), "stale.db")

		schema = full[:drop] // up to the step before the DROP

		a, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}

		b := a
		if !sameHandle {
			if b, err = Open(path); err != nil {
				t.Fatal(err)
			}
		}

		// B's connection loads the schema while view_states exists.
		var n int
		if err := b.db.QueryRowContext(ctx, `SELECT count(*) FROM view_states`).Scan(&n); err != nil {
			t.Fatal(err)
		}

		schema = full[:drop+2]

		if v, err := migrateStep(ctx, a.db); err != nil || v != drop+1 {
			t.Fatalf("A's DROP step: %d, %v", v, err)
		}

		if v, err := migrateStep(ctx, b.db); err != nil || v != drop+2 {
			t.Errorf("sameHandle=%v: B's RENAME step: %d, %v", sameHandle, v, err)
		}

		_ = a.Close()
		if !sameHandle {
			_ = b.Close()
		}
	}
}
