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

func savePicks(t *testing.T, db *DB, fileID, data string, at time.Time, lim ChartPicksLimits) {
	t.Helper()

	if err := db.SaveChartPicks(context.Background(), fileID, "lib", []byte(data), at, lim); err != nil {
		t.Fatalf("SaveChartPicks(%s): %v", fileID, err)
	}
}

func loadPicks(t *testing.T, db *DB, fileID string) (ChartPicks, bool) {
	t.Helper()

	p, ok, err := db.LoadChartPicks(context.Background(), fileID)
	if err != nil {
		t.Fatalf("LoadChartPicks(%s): %v", fileID, err)
	}

	return p, ok
}

func picksCount(t *testing.T, db *DB) int {
	t.Helper()

	var n int
	if err := db.db.QueryRowContext(context.Background(), `SELECT count(*) FROM chart_picks`).Scan(&n); err != nil {
		t.Fatal(err)
	}

	return n
}

// seedPicks inserts n records f0…f(n-1) of library lib in one
// transaction, record i last used at base+i ms.
func seedPicks(t *testing.T, db *DB, lib string, n int, base time.Time) {
	t.Helper()

	ctx := context.Background()

	tx, err := db.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}

	for i := range n {
		at := base.Add(time.Duration(i) * time.Millisecond)
		if err := putChartPicks(ctx, tx, fmt.Sprintf("f%d", i), lib, []byte("{}"), at); err != nil {
			t.Fatal(err)
		}
	}

	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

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
	if err = oldDB.SaveChartPicks(ctx, "f", "lib", []byte("{}"), testAt, DefaultChartPicksLimits); err == nil ||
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

	if tabs, err := db.Tabs(ctx); err != nil || len(tabs) != 1 {
		t.Fatalf("tabs = %v, %v", tabs, err)
	}

	savePicks(t, db, "f", `{"x":"a"}`, testAt, DefaultChartPicksLimits)

	if p, ok := loadPicks(t, db, "f"); !ok || string(p.Data) != `{"x":"a"}` {
		t.Fatalf("after migration: %+v %v", p, ok)
	}
}

func TestChartPicksRoundTrip(t *testing.T) {
	db, _ := openTest(t)

	if _, ok := loadPicks(t, db, "f"); ok {
		t.Fatal("picks before any save")
	}

	savePicks(t, db, "f", `{"y":["revenue"]}`, testAt, DefaultChartPicksLimits)

	p, ok := loadPicks(t, db, "f")
	if !ok || p.FileID != "f" || p.Library != "lib" || string(p.Data) != `{"y":["revenue"]}` ||
		!p.Updated.Equal(testAt) || !p.LastUsed.Equal(testAt) || !p.GoneSince.IsZero() {
		t.Fatalf("loaded %+v, %v", p, ok)
	}

	later := testAt.Add(time.Minute)
	savePicks(t, db, "f", `{}`, later, DefaultChartPicksLimits)

	if p, _ := loadPicks(t, db, "f"); string(p.Data) != `{}` || !p.Updated.Equal(later) {
		t.Fatalf("after update %+v", p)
	}

	if err := db.DeleteChartPicks(context.Background(), "f"); err != nil {
		t.Fatal(err)
	}

	if _, ok := loadPicks(t, db, "f"); ok {
		t.Fatal("picks after delete")
	}
}

// TestChartPicksSizeCap saves exactly MaxChartPicksBytes (kept) and one
// byte more (refused, the previous record intact).
func TestChartPicksSizeCap(t *testing.T) {
	db, _ := openTest(t)
	at := bytes.Repeat([]byte("a"), MaxChartPicksBytes)

	if err := db.SaveChartPicks(context.Background(), "f", "lib", at, testAt, DefaultChartPicksLimits); err != nil {
		t.Fatalf("at the cap: %v", err)
	}

	over := bytes.Repeat([]byte("b"), MaxChartPicksBytes+1)

	err := db.SaveChartPicks(context.Background(), "f", "lib", over, testAt.Add(time.Second), DefaultChartPicksLimits)
	if !errors.Is(err, ErrChartPicksTooLarge) {
		t.Fatalf("over the cap: %v", err)
	}

	if p, _ := loadPicks(t, db, "f"); !bytes.Equal(p.Data, at) || !p.Updated.Equal(testAt) {
		t.Fatalf("previous record changed: %d bytes, updated %v", len(p.Data), p.Updated)
	}
}

func TestSaveChartPicksClearsGone(t *testing.T) {
	db, _ := openTest(t)
	savePicks(t, db, "f", "{}", testAt, DefaultChartPicksLimits)

	if _, err := db.db.ExecContext(context.Background(), `UPDATE chart_picks SET gone_since = 1`); err != nil {
		t.Fatal(err)
	}

	if p, _ := loadPicks(t, db, "f"); p.GoneSince.IsZero() {
		t.Fatal("control: gone mark not set")
	}

	savePicks(t, db, "f", "{}", testAt, DefaultChartPicksLimits)

	if p, _ := loadPicks(t, db, "f"); !p.GoneSince.IsZero() {
		t.Fatalf("gone since %v after save", p.GoneSince)
	}
}

// TestChartPicksLRU fills the table to MaxRecords (no eviction), then the
// next save evicts exactly the least recently used record.
func TestChartPicksLRU(t *testing.T) {
	lim := DefaultChartPicksLimits
	db, _ := openTest(t)

	seedPicks(t, db, "lib", lim.MaxRecords-1, testAt)
	savePicks(t, db, "new1", "{}", testAt.Add(time.Hour), lim)

	if n := picksCount(t, db); n != lim.MaxRecords {
		t.Fatalf("at the cap: %d records", n)
	}

	savePicks(t, db, "new2", "{}", testAt.Add(2*time.Hour), lim)

	if n := picksCount(t, db); n != lim.MaxRecords {
		t.Fatalf("over the cap: %d records", n)
	}

	if _, ok := loadPicks(t, db, "f0"); ok {
		t.Fatal("least recently used record kept")
	}

	if _, ok := loadPicks(t, db, "f1"); !ok {
		t.Fatal("second oldest evicted too")
	}
}

// TestChartPicksTouchSavesFromEviction touches the oldest record; the
// next eviction takes the second oldest instead.
func TestChartPicksTouchSavesFromEviction(t *testing.T) {
	lim := DefaultChartPicksLimits
	lim.MaxRecords = 3
	db, _ := openTest(t)

	seedPicks(t, db, "lib", 3, testAt)

	if err := db.TouchChartPicks(context.Background(), "f0", "lib", testAt.Add(2*time.Hour), time.Hour); err != nil {
		t.Fatal(err)
	}

	savePicks(t, db, "new", "{}", testAt.Add(3*time.Hour), lim)

	if _, ok := loadPicks(t, db, "f0"); !ok {
		t.Fatal("touched record evicted")
	}

	if _, ok := loadPicks(t, db, "f1"); ok {
		t.Fatal("oldest untouched record kept")
	}
}

// TestChartPicksSavedNeverEvicted saves a record with an old time, so it
// is the least recently used one, yet it stays.
func TestChartPicksSavedNeverEvicted(t *testing.T) {
	lim := DefaultChartPicksLimits
	lim.MaxRecords = 2
	db, _ := openTest(t)

	seedPicks(t, db, "lib", 2, testAt)
	savePicks(t, db, "old", "{}", testAt.Add(-time.Hour), lim)

	if _, ok := loadPicks(t, db, "old"); !ok {
		t.Fatal("the saved record was evicted")
	}

	if n := picksCount(t, db); n != 2 {
		t.Fatalf("%d records", n)
	}

	// MaxRecords 0 leaves only the saved record.
	lim.MaxRecords = 0
	savePicks(t, db, "only", "{}", testAt, lim)

	if n := picksCount(t, db); n != 1 {
		t.Fatalf("MaxRecords 0: %d records", n)
	}
}

// TestChartPicksEvictInBatches evicts more rows than one batch.
func TestChartPicksEvictInBatches(t *testing.T) {
	lim := DefaultChartPicksLimits
	lim.MaxRecords, lim.Batch = 2, 2
	db, _ := openTest(t)

	seedPicks(t, db, "lib", 7, testAt)
	savePicks(t, db, "new", "{}", testAt.Add(time.Hour), lim)

	if n := picksCount(t, db); n != 2 {
		t.Fatalf("%d records", n)
	}

	for _, id := range []string{"f6", "new"} {
		if _, ok := loadPicks(t, db, id); !ok {
			t.Errorf("%s evicted", id)
		}
	}
}

func TestTouchChartPicks(t *testing.T) {
	ctx := context.Background()
	db, _ := openTest(t)
	savePicks(t, db, "f", "{}", testAt, DefaultChartPicksLimits)

	within := testAt.Add(time.Hour - time.Millisecond)
	if err := db.TouchChartPicks(ctx, "f", "lib", within, time.Hour); err != nil {
		t.Fatal(err)
	}

	if p, _ := loadPicks(t, db, "f"); !p.LastUsed.Equal(testAt) {
		t.Fatalf("within every: last used %v", p.LastUsed)
	}

	after := testAt.Add(time.Hour + time.Millisecond)
	if err := db.TouchChartPicks(ctx, "f", "lib", after, time.Hour); err != nil {
		t.Fatal(err)
	}

	if p, _ := loadPicks(t, db, "f"); !p.LastUsed.Equal(after) || !p.Updated.Equal(testAt) {
		t.Fatalf("after every: last used %v, updated %v", p.LastUsed, p.Updated)
	}

	if err := db.TouchChartPicks(ctx, "missing", "lib", after, time.Hour); err != nil {
		t.Fatal(err)
	}

	if _, ok := loadPicks(t, db, "missing"); ok {
		t.Fatal("touch created a record")
	}
}

func TestTouchChartPicksClearsGone(t *testing.T) {
	db, _ := openTest(t)
	savePicks(t, db, "f", "{}", testAt, DefaultChartPicksLimits)

	if _, err := db.db.ExecContext(context.Background(), `UPDATE chart_picks SET gone_since = 1`); err != nil {
		t.Fatal(err)
	}

	// Within every: last used stays, the gone mark goes.
	if err := db.TouchChartPicks(context.Background(), "f", "lib", testAt, time.Hour); err != nil {
		t.Fatal(err)
	}

	if p, _ := loadPicks(t, db, "f"); !p.GoneSince.IsZero() || !p.LastUsed.Equal(testAt) {
		t.Fatalf("after touch %+v", p)
	}
}

func TestCopyChartPicks(t *testing.T) {
	ctx := context.Background()
	lim := DefaultChartPicksLimits
	db, _ := openTest(t)

	ok, err := db.CopyChartPicks(ctx, "missing", "to", "lib", testAt, lim)
	if err != nil || ok {
		t.Fatalf("from a missing record: %v, %v", ok, err)
	}

	if picksCount(t, db) != 0 {
		t.Fatal("copy from a missing record wrote")
	}

	savePicks(t, db, "from", `{"a":1}`, testAt, lim)
	savePicks(t, db, "to", `{"b":2}`, testAt, lim)

	later := testAt.Add(time.Minute)
	if ok, err = db.CopyChartPicks(ctx, "from", "to", "lib2", later, lim); err != nil || !ok {
		t.Fatalf("copy: %v, %v", ok, err)
	}

	p, _ := loadPicks(t, db, "to")
	if string(p.Data) != `{"a":1}` || p.Library != "lib2" || !p.LastUsed.Equal(later) {
		t.Fatalf("copied %+v", p)
	}

	if p, _ := loadPicks(t, db, "from"); string(p.Data) != `{"a":1}` {
		t.Fatalf("source changed: %+v", p)
	}

	// Evicts like Save: the copy is kept, the least recently used goes.
	lim.MaxRecords = 2
	if ok, err = db.CopyChartPicks(ctx, "from", "third", "lib", later, lim); err != nil || !ok {
		t.Fatalf("copy over the cap: %v, %v", ok, err)
	}

	if n := picksCount(t, db); n != 2 {
		t.Fatalf("%d records after copy over the cap", n)
	}

	if _, ok := loadPicks(t, db, "third"); !ok {
		t.Fatal("copy evicted")
	}

	if _, ok := loadPicks(t, db, "from"); ok {
		t.Fatal("least recently used record kept")
	}
}

func TestClearChartPicks(t *testing.T) {
	db, _ := openTest(t)
	seedPicks(t, db, "lib", 3, testAt)
	savePicks(t, db, "o", "{}", testAt, DefaultChartPicksLimits)
	seedPicks(t, db, "other", 1, testAt.Add(time.Hour)) // replaces f0 in another library

	if picksCount(t, db) != 4 {
		t.Fatal("control: records not saved")
	}

	if err := db.ClearChartPicks(context.Background()); err != nil {
		t.Fatal(err)
	}

	if n := picksCount(t, db); n != 0 {
		t.Fatalf("%d records after clear", n)
	}
}

const day = 24 * time.Hour

func clean(t *testing.T, db *DB, present map[string]bool, complete bool, now time.Time, lim ChartPicksLimits) CleanResult {
	t.Helper()

	res, err := db.CleanChartPicks(context.Background(), "lib", present, complete, now, lim)
	if err != nil {
		t.Fatalf("CleanChartPicks: %v", err)
	}

	return res
}

func goneSince(t *testing.T, db *DB, fileID string) time.Time {
	t.Helper()

	p, ok := loadPicks(t, db, fileID)
	if !ok {
		t.Fatalf("%s deleted", fileID)
	}

	return p.GoneSince
}

// TestCleanChartPicksUnused deletes a record unused for exactly 180 days
// and keeps one a millisecond younger, in any library.
func TestCleanChartPicksUnused(t *testing.T) {
	db, _ := openTest(t)
	seedPicks(t, db, "other", 2, testAt) // f0 at testAt, f1 1 ms later

	res := clean(t, db, nil, false, testAt.Add(180*day), DefaultChartPicksLimits)
	if res.Unused != 1 || !res.Skipped {
		t.Fatalf("result %+v", res)
	}

	if _, ok := loadPicks(t, db, "f0"); ok {
		t.Error("record unused for 180 days kept")
	}

	if _, ok := loadPicks(t, db, "f1"); !ok {
		t.Error("record unused for 180 days less 1 ms deleted")
	}
}

// TestCleanChartPicksGone marks this library's absent records, clears
// the mark of a returned one, and deletes those gone for 30 days, not
// one a millisecond sooner. Another library's records are untouched.
func TestCleanChartPicksGone(t *testing.T) {
	lim := DefaultChartPicksLimits
	db, _ := openTest(t)

	seedPicks(t, db, "lib", 3, testAt)
	savePicks(t, db, "x", "{}", testAt, lim)

	if _, err := db.db.ExecContext(context.Background(), `UPDATE chart_picks SET library = 'other' WHERE file_id = 'x'`); err != nil {
		t.Fatal(err)
	}

	mark := testAt.Add(day)

	res := clean(t, db, map[string]bool{"f0": true}, true, mark, lim)
	if res != (CleanResult{Marked: 2}) {
		t.Fatalf("first pass %+v", res)
	}

	if !goneSince(t, db, "f0").IsZero() || !goneSince(t, db, "f1").Equal(mark) || !goneSince(t, db, "f2").Equal(mark) {
		t.Fatal("marks after the first pass")
	}

	if !goneSince(t, db, "x").IsZero() {
		t.Fatal("another library's record marked")
	}

	// f1 is back; f2 stays marked since the first pass.
	res = clean(t, db, map[string]bool{"f0": true, "f1": true}, true, mark.Add(time.Hour), lim)
	if res != (CleanResult{Returned: 1}) {
		t.Fatalf("second pass %+v", res)
	}

	if !goneSince(t, db, "f1").IsZero() || !goneSince(t, db, "f2").Equal(mark) {
		t.Fatal("marks after the second pass")
	}

	present := map[string]bool{"f0": true, "f1": true}

	if res = clean(t, db, present, true, mark.Add(30*day-time.Millisecond), lim); res.Gone != 0 {
		t.Fatalf("gone for 30 days less 1 ms: %+v", res)
	}

	if res = clean(t, db, present, true, mark.Add(30*day), lim); res.Gone != 1 {
		t.Fatalf("gone for 30 days: %+v", res)
	}

	if _, ok := loadPicks(t, db, "f2"); ok {
		t.Fatal("gone record kept")
	}

	if n := picksCount(t, db); n != 3 {
		t.Fatalf("%d records left, want f0, f1, x", n)
	}
}

// TestCleanChartPicksIncompleteScan is the negative control for the
// truncated-scan rule: a cut scan sets no marks, clears none and deletes
// no gone record, though the same pass with complete does all three.
func TestCleanChartPicksIncompleteScan(t *testing.T) {
	lim := DefaultChartPicksLimits
	db, _ := openTest(t)

	// f0 marked but present (would return), f1 marked and absent (would
	// be deleted), f2 present, f3 absent (would be marked).
	seedPicks(t, db, "lib", 4, testAt)

	mark := testAt.Add(day)

	if _, err := db.db.ExecContext(context.Background(),
		`UPDATE chart_picks SET gone_since = ? WHERE file_id IN ('f0', 'f1')`, mark.UnixMilli()); err != nil {
		t.Fatal(err)
	}

	present := map[string]bool{"f0": true, "f2": true}
	later := mark.Add(30 * day)

	res := clean(t, db, present, false, later, lim)
	if res != (CleanResult{Skipped: true}) {
		t.Fatalf("incomplete %+v", res)
	}

	if !goneSince(t, db, "f0").Equal(mark) || !goneSince(t, db, "f1").Equal(mark) || !goneSince(t, db, "f3").IsZero() {
		t.Fatal("an incomplete scan changed marks")
	}

	res = clean(t, db, present, true, later, lim)
	if res != (CleanResult{Gone: 1, Marked: 1, Returned: 1}) {
		t.Fatalf("control: complete %+v", res)
	}
}

// TestCleanChartPicksBatches runs every step over 7 rows in batches of 2.
func TestCleanChartPicksBatches(t *testing.T) {
	lim := DefaultChartPicksLimits
	lim.Batch = 2

	db, _ := openTest(t)
	seedPicks(t, db, "lib", 8, testAt)

	present := map[string]bool{"f7": true}

	if res := clean(t, db, present, true, testAt.Add(day), lim); res.Marked != 7 {
		t.Fatalf("marked %+v", res)
	}

	if res := clean(t, db, present, true, testAt.Add(31*day), lim); res.Gone != 7 || picksCount(t, db) != 1 {
		t.Fatalf("gone %+v", res)
	}

	seedPicks(t, db, "lib", 7, testAt)

	if res := clean(t, db, nil, false, testAt.Add(180*day+7*time.Millisecond), lim); res.Unused != 8 || picksCount(t, db) != 0 {
		t.Fatalf("unused %+v", res)
	}
}

func TestCleanChartPicksCancelled(t *testing.T) {
	db, _ := openTest(t)
	seedPicks(t, db, "lib", 1, testAt)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := db.CleanChartPicks(ctx, "lib", nil, true, testAt, DefaultChartPicksLimits); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}

// TestCleanChartPicksEmptyScan takes a complete scan that found no query
// as incomplete while the library has records: nothing is marked. The
// control is a scan that found one other query, which marks them all.
func TestCleanChartPicksEmptyScan(t *testing.T) {
	lim := DefaultChartPicksLimits
	db, _ := openTest(t)

	// An empty library without records is a complete scan.
	if res := clean(t, db, map[string]bool{}, true, testAt, lim); res.Skipped {
		t.Fatalf("no records: %+v", res)
	}

	seedPicks(t, db, "lib", 3, testAt)

	if res := clean(t, db, map[string]bool{}, true, testAt.Add(day), lim); res != (CleanResult{Skipped: true}) {
		t.Fatalf("empty scan %+v", res)
	}

	if !goneSince(t, db, "f0").IsZero() {
		t.Fatal("an empty scan marked a record")
	}

	if res := clean(t, db, map[string]bool{"f0": true}, true, testAt.Add(day), lim); res.Marked != 2 {
		t.Fatalf("control: %+v", res)
	}
}

// TestCleanChartPicksClockBack cleans with records used after now: their
// time is set to now and nothing is deleted that pass, though another
// record is past the unused limit. The next pass (the control) deletes
// it, and the clamped record ages from now instead of being kept forever.
func TestCleanChartPicksClockBack(t *testing.T) {
	lim := DefaultChartPicksLimits
	db, _ := openTest(t)

	savePicks(t, db, "future", "{}", testAt.Add(10*day), lim)
	savePicks(t, db, "old", "{}", testAt.Add(-200*day), lim)

	res := clean(t, db, nil, false, testAt, lim)
	if !res.ClockBack || res.Unused != 0 {
		t.Fatalf("clock back: %+v", res)
	}

	if p, ok := loadPicks(t, db, "future"); !ok || !p.LastUsed.Equal(testAt) {
		t.Fatalf("future record %+v, %v; want last used now", p, ok)
	}

	if _, ok := loadPicks(t, db, "old"); !ok {
		t.Fatal("deleted while the clock went back")
	}

	if res = clean(t, db, nil, false, testAt, lim); res.ClockBack || res.Unused != 1 {
		t.Fatalf("control: next pass %+v", res)
	}

	if res = clean(t, db, nil, false, testAt.Add(180*day), lim); res.Unused != 1 || picksCount(t, db) != 0 {
		t.Fatalf("the clamped record is kept past 180 days: %+v", res)
	}
}

// TestCleanChartPicksGoneClockBack keeps a record marked gone after now
// (no early or late delete): its mark is set to now and it goes 30 days
// later.
func TestCleanChartPicksGoneClockBack(t *testing.T) {
	lim := DefaultChartPicksLimits
	db, _ := openTest(t)
	seedPicks(t, db, "lib", 2, testAt)

	if _, err := db.db.ExecContext(context.Background(), `UPDATE chart_picks SET gone_since = ? WHERE file_id = 'f0'`, testAt.Add(90*day).UnixMilli()); err != nil {
		t.Fatal(err)
	}

	other := map[string]bool{"f1": true}
	now := testAt.Add(day)

	if res := clean(t, db, other, true, now, lim); !res.ClockBack || res.Gone != 0 {
		t.Fatalf("clock back: %+v", res)
	}

	if !goneSince(t, db, "f0").Equal(now) {
		t.Fatalf("gone since %v, want %v", goneSince(t, db, "f0"), now)
	}

	if res := clean(t, db, other, true, now.Add(30*day), lim); res.Gone != 1 {
		t.Fatalf("30 days after the clamp: %+v", res)
	}
}

// TestTouchChartPicksFuture touches a record used after now, within
// every: its time comes back to now so it ages normally.
func TestTouchChartPicksFuture(t *testing.T) {
	db, _ := openTest(t)
	savePicks(t, db, "f", "{}", testAt.Add(10*day), DefaultChartPicksLimits)

	if err := db.TouchChartPicks(context.Background(), "f", "lib", testAt, time.Hour); err != nil {
		t.Fatal(err)
	}

	if p, _ := loadPicks(t, db, "f"); !p.LastUsed.Equal(testAt) {
		t.Fatalf("last used %v, want %v", p.LastUsed, testAt)
	}
}

// TestTouchChartPicksSetsLibrary moves a record to the library the file
// is in now, within every too, and out of every library ("").
func TestTouchChartPicksSetsLibrary(t *testing.T) {
	ctx := context.Background()
	db, _ := openTest(t)
	savePicks(t, db, "f", "{}", testAt, DefaultChartPicksLimits)

	for _, lib := range []string{"other", ""} {
		if err := db.TouchChartPicks(ctx, "f", lib, testAt, time.Hour); err != nil {
			t.Fatal(err)
		}

		if p, _ := loadPicks(t, db, "f"); p.Library != lib || !p.LastUsed.Equal(testAt) {
			t.Fatalf("touched into %q: %+v", lib, p)
		}
	}
}

// TestCleanChartPicksOutsideFiles never marks a record of a file outside
// every library (library ""), though no scan lists it; the unused rule
// still applies. The control is the same record in the library.
func TestCleanChartPicksOutsideFiles(t *testing.T) {
	lim := DefaultChartPicksLimits
	db, _ := openTest(t)

	if err := db.SaveChartPicks(context.Background(), "out", "", []byte("{}"), testAt, lim); err != nil {
		t.Fatal(err)
	}

	savePicks(t, db, "in", "{}", testAt, lim)
	savePicks(t, db, "kept", "{}", testAt, lim)

	present := map[string]bool{"kept": true}
	if res := clean(t, db, present, true, testAt.Add(day), lim); res.Marked != 1 {
		t.Fatalf("control: %+v", res)
	}

	if !goneSince(t, db, "out").IsZero() {
		t.Fatal("an outside file's record marked gone")
	}

	if res := clean(t, db, present, true, testAt.Add(180*day), lim); res.Unused != 3 {
		t.Fatalf("unused rule: %+v", res)
	}
}

// TestCleanChartPicksInUse marks only records last used before the
// cleanup started: one saved at its start (or during it) is in use. The
// control is a record used 1 ms earlier.
func TestCleanChartPicksInUse(t *testing.T) {
	lim := DefaultChartPicksLimits
	db, _ := openTest(t)
	now := testAt.Add(day)

	savePicks(t, db, "before", "{}", now.Add(-time.Millisecond), lim)
	savePicks(t, db, "during", "{}", now, lim)

	savePicks(t, db, "kept", "{}", testAt, lim)

	if res := clean(t, db, map[string]bool{"kept": true}, true, now, lim); res.Marked != 1 {
		t.Fatalf("result %+v", res)
	}

	if goneSince(t, db, "before").IsZero() {
		t.Error("control: a record used before the cleanup is not marked")
	}

	if !goneSince(t, db, "during").IsZero() {
		t.Error("a record used during the cleanup is marked")
	}
}

// TestCleanChartPicksNoneOfTheRecords takes a scan that found queries,
// but none with a record of the library (an emptied library with a fresh
// Untitled query), as incomplete: nothing is marked; the unused rule
// still deletes. The control is a scan that finds one of the records.
func TestCleanChartPicksNoneOfTheRecords(t *testing.T) {
	lim := DefaultChartPicksLimits
	db, _ := openTest(t)
	seedPicks(t, db, "lib", 3, testAt)

	fresh := map[string]bool{"untitled-1": true}

	if res := clean(t, db, fresh, true, testAt.Add(day), lim); res != (CleanResult{Skipped: true}) {
		t.Fatalf("no recorded ID found: %+v", res)
	}

	lim.Batch = 2 // the presence check pages too
	if res := clean(t, db, map[string]bool{"untitled-1": true, "f2": true}, true, testAt.Add(day), lim); res.Marked != 2 {
		t.Fatalf("control: %+v", res)
	}

	if res := clean(t, db, fresh, true, testAt.Add(181*day), lim); res.Unused != 3 {
		t.Fatalf("unused rule: %+v", res)
	}
}
