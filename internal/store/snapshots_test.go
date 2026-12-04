package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

var testAt = time.Date(2026, 11, 29, 14, 5, 0, 0, time.UTC)

func addSnap(t *testing.T, db *DB, fileID, text string, lim SnapshotLimits) bool {
	t.Helper()

	added, err := db.AddSnapshot(context.Background(), fileID, SnapshotSave, text, testAt, lim)
	if err != nil {
		t.Fatalf("AddSnapshot(%q): %v", text, err)
	}

	return added
}

// previews lists fileID's snapshot previews newest first.
func previews(t *testing.T, db *DB, fileID string) []string {
	t.Helper()

	list, err := db.Snapshots(context.Background(), fileID, MaxSnapshotKeep*100)
	if err != nil {
		t.Fatal(err)
	}

	out := make([]string, 0, len(list))
	for _, s := range list {
		out = append(out, s.Preview)
	}

	return out
}

func TestSnapshotDedupe(t *testing.T) {
	cases := []struct {
		name  string
		texts []string
		want  []string
	}{
		{"same twice", []string{"A", "A"}, []string{"A"}},
		{"trailing newline", []string{"A", "A\n\n"}, []string{"A"}},
		{"only newest compared", []string{"A", "B", "A"}, []string{"A", "B", "A"}},
		{"blank", []string{" \n\t\n"}, []string{}},
		{"control: different", []string{"A", "B"}, []string{"B", "A"}},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			db, _ := openTest(t)
			for _, text := range c.texts {
				addSnap(t, db, "f", text, DefaultSnapshotLimits)
			}

			if got := previews(t, db, "f"); !slices.Equal(got, c.want) {
				t.Fatalf("got %q, want %q", got, c.want)
			}
		})
	}
}

func TestSnapshotKeepCount(t *testing.T) {
	lim := DefaultSnapshotLimits
	lim.Keep = 3

	db, _ := openTest(t)
	for _, s := range []string{"1", "2", "3"} {
		addSnap(t, db, "f", s, lim)
	}

	if got := previews(t, db, "f"); !slices.Equal(got, []string{"3", "2", "1"}) {
		t.Fatalf("control at keep: got %q", got)
	}

	addSnap(t, db, "f", "4", lim)

	if got := previews(t, db, "f"); !slices.Equal(got, []string{"4", "3", "2"}) {
		t.Fatalf("over keep: got %q", got)
	}
}

func TestSnapshotLoweringKeepIsLazy(t *testing.T) {
	ctx := context.Background()
	lim := DefaultSnapshotLimits
	lim.Keep = 5

	db, _ := openTest(t)
	for i := range 5 {
		addSnap(t, db, "f", strconv.Itoa(i), lim)
	}

	list, err := db.Snapshots(ctx, "f", 2)
	if err != nil || len(list) != 2 || list[0].Preview != "4" {
		t.Fatalf("Snapshots(limit 2) = %+v, %v", list, err)
	}

	if got := previews(t, db, "f"); len(got) != 5 {
		t.Fatalf("listing deleted rows: %q", got)
	}

	lim.Keep = 2
	addSnap(t, db, "f", "5", lim)

	if got := previews(t, db, "f"); !slices.Equal(got, []string{"5", "4"}) {
		t.Fatalf("after next write: got %q", got)
	}
}

func TestSnapshotKeepZero(t *testing.T) {
	lim := DefaultSnapshotLimits
	lim.Keep = 0

	db, _ := openTest(t)
	if addSnap(t, db, "f", "A", lim) {
		t.Fatal("keep 0 added a row")
	}

	if got := previews(t, db, "f"); len(got) != 0 {
		t.Fatalf("got %q", got)
	}
}

func TestSnapshotTooLarge(t *testing.T) {
	ctx := context.Background()
	db, _ := openTest(t)

	at := strings.Repeat("x", MaxSnapshotBytes)
	if ok, err := db.AddSnapshot(ctx, "f", SnapshotRun, at, testAt, DefaultSnapshotLimits); err != nil || !ok {
		t.Fatalf("at the limit: %v, %v", ok, err)
	}

	_, err := db.AddSnapshot(ctx, "f", SnapshotRun, at+"y", testAt, DefaultSnapshotLimits)
	if !errors.Is(err, ErrSnapshotTooLarge) || !strings.Contains(err.Error(), "1 MiB") {
		t.Fatalf("over the limit: %v", err)
	}

	// Metadata only: the listing matches without reading the 1 MiB text.
	list, err := db.Snapshots(ctx, "f", 10)
	if err != nil || len(list) != 1 {
		t.Fatalf("Snapshots = %v, %v", list, err)
	}

	if s := list[0]; s.Bytes != MaxSnapshotBytes || s.Lines != 1 || s.Source != SnapshotRun ||
		!s.Taken.Equal(testAt) || s.Preview != strings.Repeat("x", 80)+"…" {
		t.Fatalf("metadata = %+v", s)
	}
}

func TestSnapshotFileBytes(t *testing.T) {
	lim := DefaultSnapshotLimits
	lim.FileBytes = 30 // three 10-byte texts fit

	db, _ := openTest(t)
	for _, s := range []string{"aaaaaaaaa1", "aaaaaaaaa2", "aaaaaaaaa3"} {
		addSnap(t, db, "f", s, lim)
	}

	if got := previews(t, db, "f"); len(got) != 3 {
		t.Fatalf("control at the cap: %q", got)
	}

	addSnap(t, db, "f", "a4", lim) // 32 bytes in all: the oldest goes

	if got := previews(t, db, "f"); !slices.Equal(got, []string{"a4", "aaaaaaaaa3", "aaaaaaaaa2"}) {
		t.Fatalf("over the cap: %q", got)
	}

	big := strings.Repeat("b", 40)
	addSnap(t, db, "f", big, lim) // alone over the cap: kept, the rest go

	if got := previews(t, db, "f"); !slices.Equal(got, []string{big}) {
		t.Fatalf("newest over the cap: %q", got)
	}
}

func TestSnapshotGlobalBounds(t *testing.T) {
	t.Run("rows", func(t *testing.T) {
		lim := DefaultSnapshotLimits
		lim.TotalRows = 3

		db, _ := openTest(t)
		addSnap(t, db, "a", "a1", lim)
		addSnap(t, db, "b", "b1", lim)
		addSnap(t, db, "a", "a2", lim)

		if n := len(previews(t, db, "a")) + len(previews(t, db, "b")); n != 3 {
			t.Fatalf("control at the cap: %d rows", n)
		}

		addSnap(t, db, "b", "b2", lim) // the globally oldest (a1) goes

		if got := previews(t, db, "a"); !slices.Equal(got, []string{"a2"}) {
			t.Fatalf("a: %q", got)
		}

		if got := previews(t, db, "b"); !slices.Equal(got, []string{"b2", "b1"}) {
			t.Fatalf("b: %q", got)
		}
	})

	t.Run("bytes", func(t *testing.T) {
		lim := DefaultSnapshotLimits
		lim.TotalBytes = 6

		db, _ := openTest(t)
		addSnap(t, db, "a", "a1", lim)
		addSnap(t, db, "b", "b1", lim)
		addSnap(t, db, "a", "a2", lim)

		if n := len(previews(t, db, "a")) + len(previews(t, db, "b")); n != 3 {
			t.Fatalf("control at the cap: %d rows", n)
		}

		addSnap(t, db, "b", "b222", lim) // 4 bytes: a1 and b1 go (2+2 removed, 6 left)

		if got := previews(t, db, "a"); !slices.Equal(got, []string{"a2"}) {
			t.Fatalf("a: %q", got)
		}

		if got := previews(t, db, "b"); !slices.Equal(got, []string{"b222"}) {
			t.Fatalf("b: %q", got)
		}

		addSnap(t, db, "a", strings.Repeat("n", 10), lim) // new row alone over: kept

		if got := previews(t, db, "a"); !slices.Equal(got, []string{strings.Repeat("n", 10)}) {
			t.Fatalf("new row evicted: %q", got)
		}
	})
}

func TestSnapshotText(t *testing.T) {
	ctx := context.Background()
	db, _ := openTest(t)

	addSnap(t, db, "f", "SELECT 1\n", DefaultSnapshotLimits)

	list, _ := db.Snapshots(ctx, "f", 1)
	id := list[0].ID

	if text, err := db.SnapshotText(ctx, "f", id); err != nil || text != "SELECT 1" {
		t.Fatalf("SnapshotText = %q, %v", text, err)
	}

	if _, err := db.SnapshotText(ctx, "other", id); !errors.Is(err, ErrSnapshotGone) {
		t.Fatalf("wrong file: %v", err)
	}

	lim := DefaultSnapshotLimits
	lim.Keep = 1
	addSnap(t, db, "f", "SELECT 2", lim)

	if _, err := db.SnapshotText(ctx, "f", id); !errors.Is(err, ErrSnapshotGone) {
		t.Fatalf("evicted: %v", err)
	}
}

func TestOverflow(t *testing.T) {
	rows := []sizedRow{{5, 10}, {4, 10}, {3, 10}, {2, 10}}
	cases := []struct {
		name     string
		rows     []sizedRow
		maxRows  int
		maxBytes int64
		want     []int64
	}{
		{"empty", nil, 3, 100, nil},
		{"all fit", rows, 4, 40, []int64{}},
		{"count cut", rows, 2, 100, []int64{3, 2}},
		{"byte cut", rows, 10, 25, []int64{3, 2}},
		{"newest always kept", rows, 0, 1, []int64{4, 3, 2}},
	}

	for _, c := range cases {
		if got := overflow(c.rows, c.maxRows, c.maxBytes); !slices.Equal(got, c.want) {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

func TestSnapshotPreview(t *testing.T) {
	cases := map[string]string{
		"\n  \n\t  SELECT 1  \nFROM t": "SELECT 1",
		strings.Repeat("a", 80):        strings.Repeat("a", 80),
		strings.Repeat("a", 81):        strings.Repeat("a", 80) + "…",
		strings.Repeat("é", 79) + "日本": strings.Repeat("é", 79) + "日…",
		"":                             "",
	}

	for in, want := range cases {
		if got := snapshotPreview(in); got != want {
			t.Errorf("snapshotPreview(%q) = %q, want %q", in, got, want)
		}
	}

	if normalizeSnapshot("A\n\n") != "A" || normalizeSnapshot("A \n") != "A " {
		t.Error("normalizeSnapshot")
	}
}

// TestSnapshotMigration opens a database made at the previous schema
// version: it migrates, keeps its rows and takes snapshots.
func TestSnapshotMigration(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "old.db")

	old, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}

	prev := migrationIndex(t, "CREATE TABLE snapshots")
	for _, stmt := range schema[:prev] {
		if _, err = old.ExecContext(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}

	if _, err = old.ExecContext(ctx, fmt.Sprintf(`PRAGMA user_version = %d`, prev)); err != nil {
		t.Fatal(err)
	}

	oldDB := &DB{db: old}
	// A run as that version recorded it (no file path yet).
	if _, err = old.ExecContext(ctx, `INSERT INTO runs (started, project, sql, state, file_id) VALUES (?, 'p', 'SELECT 1', 'done', 'f')`,
		testAt.UnixMilli()); err != nil {
		t.Fatal(err)
	}

	if err = oldDB.SaveTab(ctx, Tab{ID: "t", Title: "T", SQL: "SELECT 2"}); err != nil {
		t.Fatal(err)
	}

	// Negative control: the old schema has no snapshots table.
	if _, err = oldDB.AddSnapshot(ctx, "f", SnapshotSave, "A", testAt, DefaultSnapshotLimits); err == nil ||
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
		t.Fatalf("version %d, %v", version, err)
	}

	if runs, err := db.FileRuns(ctx, "f", "", 10); err != nil || len(runs) != 1 {
		t.Fatalf("runs = %v, %v", runs, err)
	}

	if tabs, err := db.Tabs(ctx); err != nil || len(tabs) != 1 {
		t.Fatalf("tabs = %v, %v", tabs, err)
	}

	if !addSnap(t, db, "f", "A", DefaultSnapshotLimits) {
		t.Fatal("no snapshot after migrating")
	}
}

func TestQueryID(t *testing.T) {
	dir := t.TempDir()

	withID := filepath.Join(dir, "a.sql")
	if err := WriteQuery(SavedQuery{Path: withID, ID: "abc"}, "SELECT 1"); err != nil {
		t.Fatal(err)
	}

	if id, err := QueryID(withID); err != nil || id != "abc" {
		t.Fatalf("with header: %q, %v", id, err)
	}

	plain := filepath.Join(dir, "b.sql")
	if err := os.WriteFile(plain, []byte("SELECT 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if id, err := QueryID(plain); err != nil || id != "" {
		t.Fatalf("no header: %q, %v", id, err)
	}

	// A header that closes past 64 KiB: only the head is read, so no ID.
	// The control closes just inside it.
	for _, c := range []struct {
		pad  int
		want string
	}{{listHeadBytes, ""}, {listHeadBytes - 200, "big"}} {
		path := filepath.Join(dir, fmt.Sprintf("big-%d.sql", c.pad))
		head := headerOpen + "id = \"big\"\n# " + strings.Repeat("x", c.pad) + "\n" + headerClose

		f, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}

		if _, err := f.WriteString(head); err != nil {
			t.Fatal(err)
		}

		if err := f.Truncate(int64(len(head)) + 1<<30); err != nil { // sparse 1 GiB body
			t.Fatal(err)
		}

		_ = f.Close()

		if id, err := QueryID(path); err != nil || id != c.want {
			t.Fatalf("pad %d: %q, %v; want %q", c.pad, id, err, c.want)
		}
	}
}

// TestGlobalEvictionReadsOnlyTheEvicted fills the table to its row cap and
// adds one more: eviction reads the oldest row only (and the byte cap,
// crossed by two rows, reads two), not the whole table.
func TestGlobalEvictionReadsOnlyTheEvicted(t *testing.T) {
	ctx := context.Background()
	lim := DefaultSnapshotLimits
	lim.TotalRows = 200

	db, _ := openTest(t)
	for i := range lim.TotalRows + 1 {
		addSnap(t, db, "f"+strconv.Itoa(i), "SELECT "+strconv.Itoa(i), lim)
	}

	tx, err := db.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()

	var newest int64
	if err = tx.QueryRowContext(ctx, `SELECT max(id) FROM snapshots`).Scan(&newest); err != nil {
		t.Fatal(err)
	}

	// The table holds TotalRows rows (one was evicted on the last add).
	ids, read, err := oldestOver(ctx, tx, newest, 1, 0)
	if err != nil || read != 1 || len(ids) != 1 {
		t.Fatalf("one row over: ids %v, read %d, %v", ids, read, err)
	}

	ids, read, err = oldestOver(ctx, tx, newest, 0, 9) // "SELECT 1".."SELECT 9" are 8 bytes each
	if err != nil || read != 2 || len(ids) != 2 {
		t.Fatalf("bytes over: ids %v, read %d, %v", ids, read, err)
	}

	if ids, read, _ = oldestOver(ctx, tx, newest, 0, 0); len(ids) != 0 || read != 0 {
		t.Fatalf("control, nothing over: ids %v, read %d", ids, read)
	}

	// The new row is never picked, even when every row is asked for.
	ids, _, _ = oldestOver(ctx, tx, newest, lim.TotalRows+10, 0)
	if slices.Contains(ids, newest) || len(ids) != lim.TotalRows-1 {
		t.Fatalf("all rows: %d picked, newest picked %v", len(ids), slices.Contains(ids, newest))
	}
}
