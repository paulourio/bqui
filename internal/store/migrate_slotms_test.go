package store

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"
	"time"
)

// An existing database (schema version before the slot_ms column) opens,
// migrates, reads old rows with SlotMs == 0, and records new runs with SlotMs.
func TestRunsSlotMsColumnMigrates(t *testing.T) {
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
	if _, err = raw.ExecContext(ctx, `INSERT INTO runs (started, project, job_id, location, sql, state, rows, bytes, elapsed_ms, error, file_id, file_path, user_email, script)
		VALUES (?, 'p', 'old', 'US', 'SELECT 1', 'done', 1, 1024, 5, '', 'f', '', '', 0)`, now.UnixMilli()); err != nil {
		t.Fatal(err)
	}

	_ = raw.Close()

	db, err := Open(path)
	if err != nil {
		t.Fatalf("open migrated: %v", err)
	}
	defer db.Close()

	if err = db.RecordRun(ctx, Run{
		Started: now.Add(time.Second), Project: "p", JobID: "new", State: "done",
		FileID: "f", SlotMs: 42_000,
	}); err != nil {
		t.Fatal(err)
	}

	// Negative slot_ms is clamped to 0.
	if err = db.RecordRun(ctx, Run{
		Started: now.Add(2 * time.Second), Project: "p", JobID: "neg", State: "done",
		FileID: "f", SlotMs: -50,
	}); err != nil {
		t.Fatal(err)
	}

	runs, err := db.FileRuns(ctx, "f", "", 10)
	if err != nil || len(runs) != 3 {
		t.Fatalf("runs %+v %v", runs, err)
	}

	if runs[0].JobID != "neg" || runs[0].SlotMs != 0 ||
		runs[1].JobID != "new" || runs[1].SlotMs != 42_000 ||
		runs[2].JobID != "old" || runs[2].SlotMs != 0 {
		t.Errorf("got %+v", runs)
	}
}
