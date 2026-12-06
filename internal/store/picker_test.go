package store

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/fsbound"
)

func openPickerTestReader(t *testing.T) (*DB, *PickerReader) {
	t.Helper()

	db, _ := openTest(t)
	reader, err := db.OpenPickerReader(context.Background())
	if err != nil {
		t.Fatalf("OpenPickerReader: %v", err)
	}
	t.Cleanup(func() { _ = reader.Close() })
	return db, reader
}

func insertRunsBatch(t *testing.T, db *DB, count int, sqlText, errText string) {
	t.Helper()

	ctx := context.Background()
	tx, err := db.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO runs(started, project, job_id, location, sql, state, error, file_id) VALUES (?, 'p', ?, 'US', ?, 'DONE', ?, 'f1')`)
	if err != nil {
		_ = tx.Rollback()
		t.Fatal(err)
	}
	defer stmt.Close()

	base := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC).UnixMilli()
	for i := range count {
		if _, err := stmt.ExecContext(ctx, base+int64(i), "job-"+strconv.Itoa(i), sqlText, errText); err != nil {
			_ = tx.Rollback()
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func insertSnapshotsBatch(t *testing.T, db *DB, fileID string, count int, text string) {
	t.Helper()

	ctx := context.Background()
	tx, err := db.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO snapshots(file_id, taken, source, bytes, lines, hash, preview, text) VALUES (?, ?, ?, ?, 1, X'00', 'SELECT', ?)`)
	if err != nil {
		_ = tx.Rollback()
		t.Fatal(err)
	}
	defer stmt.Close()

	base := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC).UnixMilli()
	for i := range count {
		if _, err := stmt.ExecContext(ctx, fileID, base+int64(i), SnapshotSave, len(text), text); err != nil {
			_ = tx.Rollback()
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func TestReadPickerQueryBounds(t *testing.T) {
	dir := t.TempDir()
	header := "/* bqui\ntitle = \"Sample\"\nid = \"qid-1\"\n*/\n"

	atMax := filepath.Join(dir, "at.sql")
	overMax := filepath.Join(dir, "over.sql")
	writeSparse(t, atMax, header, MaxQueryBytes)
	writeSparse(t, overMax, header, MaxQueryBytes+1)

	// Zero/negative remaining fails immediately without reading.
	if _, _, used, err := ReadPickerQuery(atMax, 0, true); !errors.Is(err, fsbound.ErrTooLarge) || used != 0 {
		t.Fatalf("remaining=0 headerOnly: used=%d err=%v, want ErrTooLarge", used, err)
	}
	if _, _, used, err := ReadPickerQuery(atMax, -1, false); !errors.Is(err, fsbound.ErrTooLarge) || used != 0 {
		t.Fatalf("remaining=-1 full: used=%d err=%v, want ErrTooLarge", used, err)
	}

	// Full read: sparse 16 MiB succeeds; 16 MiB + 1 fails naming the 16.0 MiB limit.
	q, body, used, err := ReadPickerQuery(atMax, MaxQueryBytes, false)
	if err != nil || used != MaxQueryBytes || q.Title != "Sample" || q.ID != "qid-1" || len(body) != MaxQueryBytes-len(header) {
		t.Fatalf("full at MaxQueryBytes: q=%+v bodyLen=%d used=%d err=%v", q, len(body), used, err)
	}

	if _, _, _, overErr := ReadPickerQuery(overMax, MaxQueryBytes+1024, false); !errors.Is(overErr, fsbound.ErrTooLarge) || !strings.Contains(overErr.Error(), "16.0 MiB") {
		t.Fatalf("full over MaxQueryBytes: err=%v, want ErrTooLarge naming 16.0 MiB", overErr)
	}

	// Remaining budget below MaxQueryBytes caps full reads cleanly.
	small := filepath.Join(dir, "small.sql")
	if writeErr := os.WriteFile(small, []byte("SELECT 123"), 0o600); writeErr != nil {
		t.Fatal(writeErr)
	}
	if _, b, u, smallErr := ReadPickerQuery(small, 10, false); smallErr != nil || u != 10 || b != "SELECT 123" {
		t.Fatalf("full at remaining=10: b=%q u=%d err=%v", b, u, smallErr)
	}
	if _, _, _, overRemErr := ReadPickerQuery(small, 9, false); !errors.Is(overRemErr, fsbound.ErrTooLarge) {
		t.Fatalf("full over remaining=9: err=%v, want ErrTooLarge", overRemErr)
	}

	// Header-only read enforces canonical 64 KiB listHeadBytes even on >16 MiB files.
	q, body, used, err = ReadPickerQuery(overMax, MaxQueryBytes, true)
	if err != nil || used != listHeadBytes || body != "" || q.Title != "Sample" || q.ID != "qid-1" {
		t.Fatalf("headerOnly on >16 MiB file: q=%+v body=%q used=%d err=%v", q, body, used, err)
	}

	// Header longer than 64 KiB is cut at listHeadBytes and falls back to file name.
	longHeaderPath := filepath.Join(dir, "long-header.sql")
	longHeader := "/* bqui\ntitle = \"Ignored\"\n# " + strings.Repeat("x", listHeadBytes) + "\n*/\nSELECT 1\n"
	if writeErr := os.WriteFile(longHeaderPath, []byte(longHeader), 0o600); writeErr != nil {
		t.Fatal(writeErr)
	}
	q, body, used, err = ReadPickerQuery(longHeaderPath, MaxQueryBytes, true)
	if err != nil || used != listHeadBytes || body != "" || q.Title != "long-header" || q.ID != "" {
		t.Fatalf("headerOnly >64 KiB header: q=%+v body=%q used=%d err=%v", q, body, used, err)
	}

	// Remaining smaller than listHeadBytes caps header-only read.
	if _, _, used, err := ReadPickerQuery(small, 6, true); err != nil || used != 6 {
		t.Fatalf("headerOnly remaining=6: used=%d err=%v", used, err)
	}
}

func TestWalkRunsBounds(t *testing.T) {
	ctx := context.Background()
	db, reader := openPickerTestReader(t)

	// Insert runBodyPageSize + 1 rows while maxStoredRuns is MaxStoredRuns.
	const totalRows = runBodyPageSize + 1
	insertRunsBatch(t, db, totalRows, "SELECT 1", "")

	oldCap := maxStoredRuns
	t.Cleanup(func() { maxStoredRuns = oldCap })

	// Exact bound on a page boundary (32 rows) -> truncated must be false.
	maxStoredRuns = totalRows
	var seen int
	truncated, err := reader.WalkRuns(ctx, true, false, func(PickerRun) bool {
		seen++
		return true
	})
	if err != nil || truncated || seen != totalRows {
		t.Fatalf("exact cap (%d): seen=%d truncated=%v err=%v", totalRows, seen, truncated, err)
	}

	// Bound + 1 (cap=32, rows=33) -> visits 32 rows and sets truncated=true.
	maxStoredRuns = runBodyPageSize
	seen = 0
	truncated, err = reader.WalkRuns(ctx, true, false, func(PickerRun) bool {
		seen++
		return true
	})
	if err != nil || !truncated || seen != runBodyPageSize {
		t.Fatalf("cap+1 (%d vs %d): seen=%d truncated=%v err=%v", runBodyPageSize, totalRows, seen, truncated, err)
	}

	// Early stop from callback sets truncated=true.
	maxStoredRuns = oldCap
	seen = 0
	truncated, err = reader.WalkRuns(ctx, false, false, func(PickerRun) bool {
		seen++
		return false
	})
	if err != nil || !truncated || seen != 1 {
		t.Fatalf("early stop: seen=%d truncated=%v err=%v", seen, truncated, err)
	}
}

func TestWalkRunsTextBounds(t *testing.T) {
	ctx := context.Background()
	db, reader := openPickerTestReader(t)

	exactSQL := strings.Repeat("a", MaxRunTextBytes)
	exactErr := strings.Repeat("e", MaxRunTextBytes)
	insertRunsBatch(t, db, 1, exactSQL, exactErr)

	var got []PickerRun
	truncated, err := reader.WalkRuns(ctx, true, true, func(r PickerRun) bool {
		got = append(got, r)
		return true
	})
	if err != nil || truncated || len(got) != 1 || len(got[0].SQL) != MaxRunTextBytes || len(got[0].Error) != MaxRunTextBytes {
		t.Fatalf("at MaxRunTextBytes: len=%d truncated=%v err=%v", len(got), truncated, err)
	}

	// Insert multi-byte UTF-8 SQL over MaxRunTextBytes bytes (even though rune count <= MaxRunTextBytes).
	overUTF8 := strings.Repeat("é", MaxRunTextBytes/2+1)
	insertRunsBatch(t, db, 1, overUTF8, "")
	// Insert a normal older/newer row alongside oversized error row to verify accumulation across rows.
	insertRunsBatch(t, db, 1, "SELECT 2", strings.Repeat("x", MaxRunTextBytes+1))

	// Metadata-only walk ignores unrequested oversized columns and reports truncated=false.
	got = nil
	truncated, err = reader.WalkRuns(ctx, false, false, func(r PickerRun) bool {
		got = append(got, r)
		return true
	})
	if err != nil || truncated || len(got) != 3 {
		t.Fatalf("metadata-only walk: len=%d truncated=%v err=%v", len(got), truncated, err)
	}

	// SQL walk drops oversized SQL to "" and sets truncated=true.
	got = nil
	truncated, err = reader.WalkRuns(ctx, true, false, func(r PickerRun) bool {
		got = append(got, r)
		return true
	})
	if err != nil || !truncated || len(got) != 3 {
		t.Fatalf("withSQL oversized: len=%d truncated=%v err=%v", len(got), truncated, err)
	}
	// Newest row (idx 0) has SELECT 2; idx 1 had oversized SQL -> cleared to "".
	if got[0].SQL != "SELECT 2" || got[1].SQL != "" || len(got[2].SQL) != MaxRunTextBytes {
		t.Fatalf("withSQL rows: [0]=%q [1]=%q [2]len=%d", got[0].SQL, got[1].SQL, len(got[2].SQL))
	}

	// Error walk drops oversized Error to "" and sets truncated=true.
	got = nil
	truncated, err = reader.WalkRuns(ctx, false, true, func(r PickerRun) bool {
		got = append(got, r)
		return true
	})
	if err != nil || !truncated || len(got) != 3 || got[0].Error != "" || len(got[2].Error) != MaxRunTextBytes {
		t.Fatalf("withError oversized: len=%d truncated=%v err=%v", len(got), truncated, err)
	}
}

func TestWalkSnapshotsBounds(t *testing.T) {
	ctx := context.Background()
	db, reader := openPickerTestReader(t)

	const totalRows = snapshotPageSize + 1
	insertSnapshotsBatch(t, db, "file-1", totalRows, "SELECT 1")

	oldCap := maxWalkSnapshots
	t.Cleanup(func() { maxWalkSnapshots = oldCap })

	// Exact cap (129 rows) -> truncated=false.
	maxWalkSnapshots = totalRows
	var seen int
	truncated, err := reader.WalkSnapshots(ctx, func(PickerSnapshot) bool {
		seen++
		return true
	})
	if err != nil || truncated || seen != totalRows {
		t.Fatalf("exact cap (%d): seen=%d truncated=%v err=%v", totalRows, seen, truncated, err)
	}

	// Page-boundary cap (128 vs 129) -> visits 128 rows and sets truncated=true.
	maxWalkSnapshots = snapshotPageSize
	seen = 0
	truncated, err = reader.WalkSnapshots(ctx, func(PickerSnapshot) bool {
		seen++
		return true
	})
	if err != nil || !truncated || seen != snapshotPageSize {
		t.Fatalf("cap+1 (%d vs %d): seen=%d truncated=%v err=%v", snapshotPageSize, totalRows, seen, truncated, err)
	}
}

func TestRunTextAndSnapshotTextBounds(t *testing.T) {
	ctx := context.Background()
	db, reader := openPickerTestReader(t)

	// RunText: exact MaxRunTextBytes succeeds, +1 byte fails with ErrTooLarge naming 256 KiB.
	exactRun := strings.Repeat("r", MaxRunTextBytes)
	overRun := strings.Repeat("r", MaxRunTextBytes+1)
	insertRunsBatch(t, db, 1, exactRun, "")
	insertRunsBatch(t, db, 1, overRun, "")

	var exactRunID, overRunID int64
	if err := db.db.QueryRowContext(ctx, `SELECT id FROM runs ORDER BY id ASC LIMIT 1`).Scan(&exactRunID); err != nil {
		t.Fatal(err)
	}
	if err := db.db.QueryRowContext(ctx, `SELECT id FROM runs ORDER BY id DESC LIMIT 1`).Scan(&overRunID); err != nil {
		t.Fatal(err)
	}

	gotRun, err := reader.RunText(ctx, exactRunID)
	if err != nil || gotRun != exactRun {
		t.Fatalf("RunText at cap: len=%d err=%v", len(gotRun), err)
	}
	if _, overRunErr := reader.RunText(ctx, overRunID); !errors.Is(overRunErr, fsbound.ErrTooLarge) || !strings.Contains(overRunErr.Error(), "256 KiB") {
		t.Fatalf("RunText over cap: err=%v, want ErrTooLarge naming 256 KiB", overRunErr)
	}
	if _, missingErr := reader.RunText(ctx, 999_999); !errors.Is(missingErr, sql.ErrNoRows) {
		t.Fatalf("RunText missing: err=%v, want sql.ErrNoRows", missingErr)
	}

	// SnapshotText: exact MaxSnapshotBytes succeeds, +1 byte fails with ErrTooLarge naming 1 MiB.
	has, err := reader.HasSnapshots(ctx)
	if err != nil || has {
		t.Fatalf("HasSnapshots empty: has=%v err=%v", has, err)
	}

	exactSnap := strings.Repeat("s", MaxSnapshotBytes)
	overSnap := strings.Repeat("s", MaxSnapshotBytes+1)
	insertSnapshotsBatch(t, db, "f-snap", 1, exactSnap)
	insertSnapshotsBatch(t, db, "f-snap", 1, overSnap)

	has, err = reader.HasSnapshots(ctx)
	if err != nil || !has {
		t.Fatalf("HasSnapshots populated: has=%v err=%v", has, err)
	}

	var exactSnapID, overSnapID int64
	if scanErr := db.db.QueryRowContext(ctx, `SELECT id FROM snapshots ORDER BY id ASC LIMIT 1`).Scan(&exactSnapID); scanErr != nil {
		t.Fatal(scanErr)
	}
	if scanErr := db.db.QueryRowContext(ctx, `SELECT id FROM snapshots ORDER BY id DESC LIMIT 1`).Scan(&overSnapID); scanErr != nil {
		t.Fatal(scanErr)
	}

	gotSnap, err := reader.SnapshotText(ctx, "f-snap", exactSnapID, 10)
	if err != nil || gotSnap != exactSnap {
		t.Fatalf("SnapshotText at cap: len=%d err=%v", len(gotSnap), err)
	}
	if _, err := reader.SnapshotText(ctx, "f-snap", overSnapID, 10); !errors.Is(err, fsbound.ErrTooLarge) || !strings.Contains(err.Error(), "1 MiB") {
		t.Fatalf("SnapshotText over cap: err=%v, want ErrTooLarge naming 1 MiB", err)
	}
	if _, err := reader.SnapshotText(ctx, "f-snap", exactSnapID, 1); !errors.Is(err, ErrSnapshotGone) {
		t.Fatalf("SnapshotText evicted by keep=1: err=%v, want ErrSnapshotGone", err)
	}
}
