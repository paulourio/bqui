package store

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"
	"time"
)

// An existing database (schema version before the script column) opens,
// migrates, and reads its old rows as not scripts.
func TestRunsScriptColumnMigrates(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "bqui.db")

	raw, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	for i, s := range schema[:len(schema)-1] {
		if _, err = raw.ExecContext(ctx, s); err != nil {
			t.Fatalf("schema %d: %v", i, err)
		}
	}
	if _, err = raw.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", len(schema)-1)); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if _, err = raw.ExecContext(ctx, `INSERT INTO runs (started, project, job_id, location, sql, state, rows, bytes, elapsed_ms, error, file_id, file_path, user_email)
		VALUES (?, 'p', 'old', 'US', 'SELECT 1', 'done', 1, 1, 5, '', 'f', '', '')`, now.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	_ = raw.Close()

	db, err := Open(path)
	if err != nil {
		t.Fatalf("open migrated: %v", err)
	}
	defer db.Close()

	if err = db.RecordRun(ctx, Run{Started: now.Add(time.Second), Project: "p", JobID: "new", State: "done", FileID: "f", Script: true}); err != nil {
		t.Fatal(err)
	}

	runs, err := db.RecentFileRuns(ctx, "f", now.Add(-time.Hour), 10)
	if err != nil || len(runs) != 2 {
		t.Fatalf("runs %+v %v", runs, err)
	}
	if runs[0].JobID != "new" || !runs[0].Script || runs[1].JobID != "old" || runs[1].Script {
		t.Errorf("got %+v", runs)
	}
}
