package store

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestWalkRunsCarryElapsed checks that every text variant of the run walk
// reads elapsed_ms, which Telescope's time windows use for a run's end.
func TestWalkRunsCarryElapsed(t *testing.T) {
	ctx := context.Background()
	db, reader := openPickerTestReader(t)

	if _, err := db.db.ExecContext(ctx, `INSERT INTO runs(started, project, job_id, location, sql, state, error, file_id, elapsed_ms)
		VALUES (1, 'p', 'j1', 'US', 'SELECT 1', 'DONE', 'e', 'f1', 1500), (2, 'p', 'j2', 'US', 'SELECT 2', 'RUNNING', '', 'f1', 0)`); err != nil {
		t.Fatal(err)
	}

	for _, v := range []struct{ sql, err bool }{{false, false}, {true, false}, {false, true}, {true, true}} {
		var got []PickerRun
		if _, err := reader.WalkRuns(ctx, v.sql, v.err, func(r PickerRun) bool { got = append(got, r); return true }); err != nil {
			t.Fatal(err)
		}

		if len(got) != 2 || got[0].JobID != "j2" || got[0].Elapsed != 0 || got[1].Elapsed != 1500*time.Millisecond {
			t.Errorf("sql=%v err=%v runs = %+v", v.sql, v.err, got)
		}

		if v.sql && got[1].SQL != "SELECT 1" || v.err && got[1].Error != "e" {
			t.Errorf("sql=%v err=%v lost a text column: %+v", v.sql, v.err, got[1])
		}
	}
}

// TestWalkPickerQueriesCarryModified checks that walked queries carry their
// file's modification time, a symlinked query its target's.
func TestWalkPickerQueriesCarryModified(t *testing.T) {
	l := findLib(t, map[string]string{"a.sql": "SELECT 1", "target/b.txt": "SELECT 2"})
	when := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	target := filepath.Join(l.Root, "target", "b.txt")

	if err := os.Chtimes(filepath.Join(l.Root, "a.sql"), when, when); err != nil {
		t.Fatal(err)
	}

	if err := os.Chtimes(target, when.Add(time.Hour), when.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}

	if err := os.Symlink(target, filepath.Join(l.Root, "link.sql")); err != nil {
		t.Fatal(err)
	}

	got := map[string]time.Time{}
	if _, err := l.WalkPickerQueries(context.Background(), func(q Query) { got[q.Name] = q.Modified }); err != nil {
		t.Fatal(err)
	}

	if !got["a"].Equal(when) || !got["link"].Equal(when.Add(time.Hour)) || len(got) != 2 {
		t.Errorf("modified = %v", got)
	}
}
