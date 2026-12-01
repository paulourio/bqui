package store

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRecordUsageAccumulatesDeduplicatesAndPrunes(t *testing.T) {
	ctx := context.Background()
	db, path := openTest(t)

	day := time.Date(2026, 12, 1, 14, 30, 0, 0, time.UTC)

	// Old entry strictly beyond UsageRetentionDays is pruned on next write.
	tooOld := day.AddDate(0, 0, -(UsageRetentionDays + 1))
	justIn := day.AddDate(0, 0, -UsageRetentionDays)

	if ok, err := db.RecordUsage(ctx, tooOld, "p:US.old", 500, 100); err != nil || !ok {
		t.Fatalf("record old = %v, %v", ok, err)
	}

	if ok, err := db.RecordUsage(ctx, justIn, "p:US.edge", 700, 200); err != nil || !ok {
		t.Fatalf("record edge = %v, %v", ok, err)
	}

	// Same day, two distinct jobs + one duplicate job + one negative-clamped jobless run.
	if ok, err := db.RecordUsage(ctx, day, "p:US.j1", 3600_000, 10<<20); err != nil || !ok {
		t.Fatalf("record j1 = %v, %v", ok, err)
	}

	if ok, err := db.RecordUsage(ctx, day, "p:US.j1", 3600_000, 10<<20); err != nil || ok {
		t.Fatalf("duplicate j1 = %v, %v; want false, nil", ok, err)
	}

	// Non-UTC timestamp on the same UTC day rolls into the same UTC bucket.
	minus3 := time.FixedZone("BRT", -3*3600)
	if ok, err := db.RecordUsage(ctx, day.In(minus3), "p:US.j2", 1800_000, 5<<20); err != nil || !ok {
		t.Fatalf("record j2 = %v, %v", ok, err)
	}

	if ok, err := db.RecordUsage(ctx, day, "", -50, -10); err != nil || !ok {
		t.Fatalf("record jobless = %v, %v", ok, err)
	}

	// Reopen database to verify persistence and cross-restart deduplication.
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	db2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()

	if ok, rerr := db2.RecordUsage(ctx, day, "p:US.j1", 999, 999); rerr != nil || ok {
		t.Fatalf("post-reopen duplicate j1 = %v, %v; want false, nil", ok, rerr)
	}

	rows, err := db2.UsageRange(ctx, UsageDay(tooOld), UsageDay(day))
	if err != nil {
		t.Fatal(err)
	}

	if len(rows) != 2 {
		t.Fatalf("rows = %+v, want 2 (edge + today; tooOld pruned)", rows)
	}

	if rows[0].Day != UsageDay(justIn) || rows[0].SlotMs != 700 || rows[0].Jobs != 1 || rows[0].BytesBilled != 200 {
		t.Errorf("edge row = %+v", rows[0])
	}

	if rows[1].Day != UsageDay(day) || rows[1].SlotMs != 5400_000 || rows[1].Jobs != 3 || rows[1].BytesBilled != 15<<20 {
		t.Errorf("today row = %+v", rows[1])
	}
}

func TestUsageMigration(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "pre-usage.db")

	old, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}

	prev := migrationIndex(t, "CREATE TABLE daily_usage")
	for _, stmt := range schema[:prev] {
		if _, err = old.ExecContext(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}

	if _, err = old.ExecContext(ctx, fmt.Sprintf(`PRAGMA user_version = %d`, prev)); err != nil {
		t.Fatal(err)
	}

	// Negative control: pre-migration DB has no daily_usage table.
	oldDB := &DB{db: old}
	if _, err = oldDB.RecordUsage(ctx, testAt, "p:US.j1", 100, 0); err == nil || !strings.Contains(err.Error(), "no such table") {
		t.Fatalf("old schema: %v", err)
	}

	_ = old.Close()

	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	if ok, rerr := db.RecordUsage(ctx, testAt, "p:US.j1", 1000, 512); rerr != nil || !ok {
		t.Fatalf("migrated RecordUsage = %v, %v", ok, rerr)
	}

	rows, err := db.UsageRange(ctx, UsageDay(testAt), UsageDay(testAt))
	if err != nil || len(rows) != 1 || rows[0].SlotMs != 1000 {
		t.Fatalf("migrated UsageRange = %+v, %v", rows, err)
	}
}
