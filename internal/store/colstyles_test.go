package store

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func countColumnStyles(t *testing.T, db *DB) int {
	t.Helper()

	var n int
	if err := db.db.QueryRowContext(context.Background(), `SELECT count(*) FROM column_styles`).Scan(&n); err != nil {
		t.Fatal(err)
	}

	return n
}

func TestColumnStylesRoundTrip(t *testing.T) {
	ctx := context.Background()
	db, _ := openTest(t)

	if got, err := db.ColumnStyles(ctx, "f1"); err != nil || got != nil {
		t.Fatalf("missing key = %q, %v", got, err)
	}

	if err := db.SaveColumnStyles(ctx, "f1", []byte(`{"v":1}`), testAt); err != nil {
		t.Fatal(err)
	}

	if err := db.SaveColumnStyles(ctx, "f1", []byte(`{"v":2}`), testAt); err != nil {
		t.Fatal(err)
	}

	if got, err := db.ColumnStyles(ctx, "f1"); err != nil || string(got) != `{"v":2}` {
		t.Fatalf("got %q, %v", got, err)
	}

	key := ColumnStylesTableKey("p", "d", "t")
	if key != "table:p.d.t" {
		t.Fatalf("table key %q", key)
	}

	if err := db.SaveColumnStyles(ctx, key, []byte(`{}`), testAt); err != nil {
		t.Fatal(err)
	}

	if err := db.ForgetColumnStyles(ctx, "f1"); err != nil {
		t.Fatal(err)
	}

	if got, _ := db.ColumnStyles(ctx, "f1"); got != nil || countColumnStyles(t, db) != 1 {
		t.Fatalf("after forget: %q, %d rows", got, countColumnStyles(t, db))
	}

	if err := db.SaveColumnStyles(ctx, "", []byte(`{}`), testAt); err == nil {
		t.Fatal("empty key saved")
	}
}

func TestColumnStylesSizeBound(t *testing.T) {
	ctx := context.Background()
	db, _ := openTest(t)

	if err := db.SaveColumnStyles(ctx, "f", bytes.Repeat([]byte("a"), MaxColumnStylesBytes), testAt); err != nil {
		t.Fatalf("record of the limit: %v", err)
	}

	err := db.SaveColumnStyles(ctx, "f", bytes.Repeat([]byte("b"), MaxColumnStylesBytes+1), testAt)
	if !errors.Is(err, ErrColumnStylesTooLarge) {
		t.Fatalf("record over the limit: %v", err)
	}

	if got, _ := db.ColumnStyles(ctx, "f"); len(got) != MaxColumnStylesBytes || got[0] != 'a' {
		t.Fatalf("old record not kept: %d bytes", len(got))
	}

	long := strings.Repeat("k", MaxColumnStyleKeyBytes)
	if err := db.SaveColumnStyles(ctx, long, []byte(`{}`), testAt); err != nil {
		t.Fatalf("key of the limit: %v", err)
	}

	if err := db.SaveColumnStyles(ctx, long+"k", []byte(`{}`), testAt); !errors.Is(err, ErrColumnStylesTooLarge) {
		t.Fatalf("key over the limit: %v", err)
	}
}

// fillColumnStyles inserts n records "k0".."k<n-1>", record i used at
// testAt+i ms, in one transaction.
func fillColumnStyles(t *testing.T, db *DB, n int) {
	t.Helper()

	ctx := context.Background()

	tx, err := db.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}

	for i := range n {
		at := testAt.Add(time.Duration(i) * time.Millisecond).UnixMilli()
		if _, err := tx.ExecContext(ctx, `INSERT INTO column_styles VALUES (?, ?, ?, ?)`, fmt.Sprint("k", i), at, at, []byte(`{}`)); err != nil {
			t.Fatal(err)
		}
	}

	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func TestColumnStylesEviction(t *testing.T) {
	ctx := context.Background()
	db, _ := openTest(t)

	fillColumnStyles(t, db, MaxColumnStyleRecords-1)

	// Control: the record that reaches the limit evicts nothing.
	if err := db.SaveColumnStyles(ctx, "new1", []byte(`{}`), testAt.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}

	if n := countColumnStyles(t, db); n != MaxColumnStyleRecords {
		t.Fatalf("%d records at the limit", n)
	}

	// The next evicts the least recently used one, k0, and not the record
	// just saved, though it is older still.
	if err := db.TouchColumnStyles(ctx, "k0", testAt.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}

	if err := db.SaveColumnStyles(ctx, "new2", []byte(`{}`), testAt.Add(-2*time.Hour)); err != nil {
		t.Fatal(err)
	}

	if n := countColumnStyles(t, db); n != MaxColumnStyleRecords {
		t.Fatalf("%d records past the limit", n)
	}

	for key, want := range map[string]bool{"new2": true, "k0": true, "new1": false, "k1": true} {
		got, err := db.ColumnStyles(ctx, key)
		if err != nil || (got != nil) != want {
			t.Errorf("%s kept = %v, want %v (%v)", key, got != nil, want, err)
		}
	}
}

func TestCleanColumnStyles(t *testing.T) {
	ctx := context.Background()
	db, _ := openTest(t)

	// 1,201 records used at testAt+i ms: cleaning at testAt+180d+1200 ms
	// deletes those strictly older than the cut (k0..k1199) in three
	// batches and keeps k1200, used exactly at the cut.
	fillColumnStyles(t, db, 2*columnStylesDeleteBatch+201)

	n, err := db.CleanColumnStyles(ctx, testAt.Add(ColumnStylesUnused+1200*time.Millisecond))
	if err != nil || n != 1200 {
		t.Fatalf("cleaned %d, %v", n, err)
	}

	if got, _ := db.ColumnStyles(ctx, "k1200"); got == nil || countColumnStyles(t, db) != 1 {
		t.Fatalf("after clean: %d rows", countColumnStyles(t, db))
	}

	if n, err := db.CleanColumnStyles(ctx, testAt.Add(ColumnStylesUnused+1200*time.Millisecond)); err != nil || n != 0 {
		t.Fatalf("second clean: %d, %v", n, err)
	}
}

// TestResetUIStateClearsPreviewColumnStyles: the reset deletes the
// styles of table previews and keeps queries' records (not yet moved to
// their sidecars).
func TestResetUIStateClearsPreviewColumnStyles(t *testing.T) {
	ctx := context.Background()
	db, _ := openTest(t)

	fillColumnStyles(t, db, 3)

	preview := ColumnStylesTableKey("p", "d", "t")
	if err := db.SaveColumnStyles(ctx, preview, []byte(`{"v":1}`), testAt); err != nil {
		t.Fatal(err)
	}

	if err := db.ResetUIState(ctx); err != nil {
		t.Fatal(err)
	}

	if n := countColumnStyles(t, db); n != 3 {
		t.Fatalf("%d records after reset, want the 3 queries'", n)
	}

	if got, _ := db.ColumnStyles(ctx, preview); got != nil {
		t.Fatal("a preview's styles survived the reset")
	}
}

// TestColumnStylesMigration opens a database at the schema version
// before column styles: it migrates to the latest version and keeps
// its rows.
func TestColumnStylesMigration(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "old.db")

	old, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}

	prev := migrationIndex(t, "CREATE TABLE column_styles")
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

	// Negative control: the old schema has no column_styles table.
	if err = oldDB.SaveColumnStyles(ctx, "f", []byte(`{}`), testAt); err == nil ||
		!strings.Contains(err.Error(), "no such table") {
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
		t.Fatalf("version %d of %d, %v", version, len(schema), err)
	}

	if tabs, err := db.Tabs(ctx); err != nil || len(tabs) != 1 {
		t.Fatalf("tabs = %v, %v", tabs, err)
	}

	if err := db.SaveColumnStyles(ctx, "f", []byte(`{}`), testAt); err != nil {
		t.Fatal(err)
	}
}
