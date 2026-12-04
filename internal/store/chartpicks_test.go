package store

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

// TestChartPicksMigration opens a database made before the chart_picks
// table: it migrates, and records then save, load and delete.
func TestChartPicksMigration(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "old.db")

	old, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}

	prev := migrationIndex(t, "CREATE TABLE chart_picks")
	for _, stmt := range schema[:prev] {
		if _, err = old.ExecContext(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}

	if _, err = old.ExecContext(ctx, fmt.Sprintf(`PRAGMA user_version = %d`, prev)); err != nil {
		t.Fatal(err)
	}

	oldDB := &DB{db: old}
	if err = oldDB.SaveTab(ctx, Tab{ID: "t", Title: "T", SQL: "SELECT 2"}); err != nil {
		t.Fatal(err)
	}

	// Negative control: the old schema has no chart_picks table.
	if err = oldDB.SaveChartPicks(ctx, "f", []byte("{}"), testAt); err == nil || !strings.Contains(err.Error(), "no such table") {
		t.Fatalf("old schema: %v", err)
	}

	_ = old.Close()

	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	var version int
	if err := db.db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil || version != len(schema) {
		t.Fatalf("version %d, %v", version, err)
	}

	if tabs, err := db.Tabs(ctx); err != nil || len(tabs) != 1 {
		t.Fatalf("tabs = %v, %v", tabs, err)
	}

	if err := db.SaveChartPicks(ctx, "f", []byte(`{"x":"a"}`), testAt); err != nil {
		t.Fatal(err)
	}

	if data, ok, err := db.LoadChartPicks(ctx, "f"); err != nil || !ok || string(data) != `{"x":"a"}` {
		t.Fatalf("after migration: %s %v %v", data, ok, err)
	}

	if _, ok, _ := db.LoadChartPicks(ctx, "missing"); ok {
		t.Fatal("a missing record loaded")
	}

	if err := db.DeleteChartPicks(ctx, "f"); err != nil {
		t.Fatal(err)
	}

	if _, ok, _ := db.LoadChartPicks(ctx, "f"); ok {
		t.Fatal("a deleted record loaded")
	}
}
