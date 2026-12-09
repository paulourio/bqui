package store

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"
	"time"
)

// TestRunUser: runs keep the account that ran them, and RunUser names the
// newest recorded run's account, skipping runs that name none.
func TestRunUser(t *testing.T) {
	ctx := context.Background()
	db, _ := openTest(t)
	base := time.Date(2026, 12, 9, 9, 0, 0, 0, time.UTC)

	if user, err := db.RunUser(ctx); err != nil || user != "" {
		t.Fatalf("empty history: %q, %v", user, err)
	}

	for i, r := range []Run{
		{FileID: "a", JobID: "j1", User: "ana@example.com"},
		{FileID: "a", JobID: "j2", User: "you@example.com"},
		{FileID: "b", State: "failed"}, // no job, no account
	} {
		r.Started, r.Project, r.SQL = base.Add(time.Duration(i)*time.Minute), "p", "SELECT 1"
		if r.State == "" {
			r.State = "done"
		}

		if err := db.RecordRun(ctx, r); err != nil {
			t.Fatal(err)
		}
	}

	if user, err := db.RunUser(ctx); err != nil || user != "you@example.com" {
		t.Errorf("RunUser = %q, %v; want the newest run that names an account", user, err)
	}

	runs, err := db.FileRuns(ctx, "a", "", 10)
	if err != nil || len(runs) != 2 || runs[0].User != "you@example.com" || runs[1].User != "ana@example.com" {
		t.Fatalf("file runs = %+v, %v", runs, err)
	}

	if runs, _ := db.SearchRuns(ctx, "", 10); len(runs) != 3 || runs[1].User != "you@example.com" {
		t.Errorf("searched runs = %+v", runs)
	}
}

// TestRunUserMigration opens a database made before runs named their
// account: its runs migrate with no account, which RunUser skips.
func TestRunUserMigration(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "old.db")

	old, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}

	prev := migrationIndex(t, "ALTER TABLE runs ADD COLUMN user_email")
	for _, stmt := range schema[:prev] {
		if _, err = old.ExecContext(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}

	if _, err = old.ExecContext(ctx, fmt.Sprintf(`PRAGMA user_version = %d`, prev)); err != nil {
		t.Fatal(err)
	}

	if _, err = old.ExecContext(ctx, `INSERT INTO runs (started, project, job_id, sql, state, file_id) VALUES (1, 'p', 'j_old', 'SELECT 1', 'done', 'a')`); err != nil {
		t.Fatal(err)
	}

	// Negative control: the old schema has no user_email column.
	if _, err = (&DB{db: old}).RunUser(ctx); err == nil {
		t.Fatal("old schema answered RunUser")
	}

	_ = old.Close()

	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	runs, err := db.FileRuns(ctx, "a", "", 10)
	if err != nil || len(runs) != 1 || runs[0].JobID != "j_old" || runs[0].User != "" {
		t.Fatalf("migrated runs = %+v, %v", runs, err)
	}

	if user, err := db.RunUser(ctx); err != nil || user != "" {
		t.Errorf("RunUser after migration = %q, %v; want none", user, err)
	}
}
