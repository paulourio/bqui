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

	if ok, err := db.RecordUsage(ctx, tooOld, time.UTC, "p:US.old", 500, 100); err != nil || !ok {
		t.Fatalf("record old = %v, %v", ok, err)
	}

	if ok, err := db.RecordUsage(ctx, justIn, time.UTC, "p:US.edge", 700, 200); err != nil || !ok {
		t.Fatalf("record edge = %v, %v", ok, err)
	}

	// Same day, two distinct jobs + one duplicate job + one negative-clamped jobless run.
	if ok, err := db.RecordUsage(ctx, day, time.UTC, "p:US.j1", 3600_000, 10<<20); err != nil || !ok {
		t.Fatalf("record j1 = %v, %v", ok, err)
	}

	if ok, err := db.RecordUsage(ctx, day, time.UTC, "p:US.j1", 3600_000, 10<<20); err != nil || ok {
		t.Fatalf("duplicate j1 = %v, %v; want false, nil", ok, err)
	}

	// A timestamp in another zone is keyed by its day in the zone passed (UTC).
	minus3 := time.FixedZone("BRT", -3*3600)
	if ok, err := db.RecordUsage(ctx, day.In(minus3), time.UTC, "p:US.j2", 1800_000, 5<<20); err != nil || !ok {
		t.Fatalf("record j2 = %v, %v", ok, err)
	}

	if ok, err := db.RecordUsage(ctx, day, time.UTC, "", -50, -10); err != nil || !ok {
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

	if ok, rerr := db2.RecordUsage(ctx, day, time.UTC, "p:US.j1", 999, 999); rerr != nil || ok {
		t.Fatalf("post-reopen duplicate j1 = %v, %v; want false, nil", ok, rerr)
	}

	rows, err := db2.UsageRange(ctx, UsageDay(tooOld, time.UTC), UsageDay(day, time.UTC))
	if err != nil {
		t.Fatal(err)
	}

	if len(rows) != 2 {
		t.Fatalf("rows = %+v, want 2 (edge + today; tooOld pruned)", rows)
	}

	if rows[0].Day != UsageDay(justIn, time.UTC) || rows[0].SlotMs != 700 || rows[0].Jobs != 1 || rows[0].BytesBilled != 200 {
		t.Errorf("edge row = %+v", rows[0])
	}

	if rows[1].Day != UsageDay(day, time.UTC) || rows[1].SlotMs != 5400_000 || rows[1].Jobs != 3 || rows[1].BytesBilled != 15<<20 {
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
	if _, err = oldDB.RecordUsage(ctx, testAt, time.UTC, "p:US.j1", 100, 0); err == nil || !strings.Contains(err.Error(), "no such table") {
		t.Fatalf("old schema: %v", err)
	}

	_ = old.Close()

	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	if ok, rerr := db.RecordUsage(ctx, testAt, time.UTC, "p:US.j1", 1000, 512); rerr != nil || !ok {
		t.Fatalf("migrated RecordUsage = %v, %v", ok, rerr)
	}

	rows, err := db.UsageRange(ctx, UsageDay(testAt, time.UTC), UsageDay(testAt, time.UTC))
	if err != nil || len(rows) != 1 || rows[0].SlotMs != 1000 {
		t.Fatalf("migrated UsageRange = %+v, %v", rows, err)
	}
}

func TestUserUsagePersistenceUpdatesAndSyncState(t *testing.T) {
	ctx := context.Background()
	db, path := openTest(t)

	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	yesterday := now.AddDate(0, 0, -1)
	tooOld := now.AddDate(0, 0, -(UserUsageJobRetentionDays + 2))
	wm := now.Add(-5 * time.Minute)
	cold := now
	trunc := true

	// Initial cold load: one done job yesterday, one running job today, one too-old job ignored.
	err := db.SaveUserUsage(ctx, "proj-a", now, time.UTC, []UserUsageJob{
		{JobID: "j-old", Created: tooOld, SlotMs: 999, BytesBilled: 999, Done: true},
		{JobID: "j-yest", Created: yesterday, SlotMs: 3_600_000, BytesBilled: 10 << 20, Done: true},
		{JobID: "j-run", Created: now.Add(-10 * time.Minute), SlotMs: 1_000_000, BytesBilled: 0, Done: false},
	}, UserUsageSyncUpdate{Watermark: &wm, ColdLoadedAt: &cold, Truncated: &trunc})
	if err != nil {
		t.Fatal(err)
	}

	// Separate project stays isolated.
	if err = db.SaveUserUsage(ctx, "proj-b", now, time.UTC, []UserUsageJob{
		{JobID: "j-b", Created: now, SlotMs: 500_000, BytesBilled: 1 << 20, Done: true},
	}, UserUsageSyncUpdate{}); err != nil {
		t.Fatal(err)
	}

	st, err := db.UserUsageSyncState(ctx, "proj-a")
	if err != nil {
		t.Fatal(err)
	}

	if !st.Watermark.Equal(wm) || !st.ColdLoadedAt.Equal(cold) || !st.Truncated || !st.OldestPending.Equal(now.Add(-10*time.Minute)) {
		t.Fatalf("sync state = %+v", st)
	}

	// Running job finishes with updated slot time and bytes, and j-yest moves across UTC midnight.
	wm2 := now
	notTrunc := false
	err = db.SaveUserUsage(ctx, "proj-a", now, time.UTC, []UserUsageJob{
		{JobID: "j-run", Created: now.Add(-10 * time.Minute), SlotMs: 2_500_000, BytesBilled: 20 << 20, Done: true},
		{JobID: "j-yest", Created: now.Add(-1 * time.Minute), SlotMs: 3_600_000, BytesBilled: 10 << 20, Done: true},
	}, UserUsageSyncUpdate{Watermark: &wm2, Truncated: &notTrunc})
	if err != nil {
		t.Fatal(err)
	}

	if err = db.Close(); err != nil {
		t.Fatal(err)
	}

	db2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()

	st2, err := db2.UserUsageSyncState(ctx, "proj-a")
	if err != nil {
		t.Fatal(err)
	}

	if !st2.Watermark.Equal(wm2) || !st2.ColdLoadedAt.Equal(cold) || st2.Truncated || !st2.OldestPending.IsZero() {
		t.Fatalf("sync state after update = %+v", st2)
	}

	rows, err := db2.UserUsageRange(ctx, "proj-a", UsageDay(tooOld, time.UTC), UsageDay(now, time.UTC))
	if err != nil {
		t.Fatal(err)
	}

	// Yesterday's bucket became empty and was removed; today holds j-run + j-yest without double-counting.
	if len(rows) != 1 || rows[0].Day != UsageDay(now, time.UTC) || rows[0].Jobs != 2 || rows[0].SlotMs != 6_100_000 || rows[0].BytesBilled != 30<<20 {
		t.Fatalf("proj-a rows = %+v", rows)
	}

	rowsB, err := db2.UserUsageRange(ctx, "proj-b", UsageDay(tooOld, time.UTC), UsageDay(now, time.UTC))
	if err != nil {
		t.Fatal(err)
	}

	if len(rowsB) != 1 || rowsB[0].SlotMs != 500_000 {
		t.Fatalf("proj-b rows = %+v", rowsB)
	}
}

func TestUserUsageMigration(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "pre-user-usage.db")

	old, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}

	prev := migrationIndex(t, "CREATE TABLE user_daily_usage")
	for _, stmt := range schema[:prev] {
		if _, err = old.ExecContext(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}

	if _, err = old.ExecContext(ctx, fmt.Sprintf(`PRAGMA user_version = %d`, prev)); err != nil {
		t.Fatal(err)
	}

	// Negative control: pre-migration DB has no user_daily_usage table.
	oldDB := &DB{db: old}
	if _, err = oldDB.UserUsageRange(ctx, "p", "2026-12-01", "2026-12-08"); err == nil || !strings.Contains(err.Error(), "no such table") {
		t.Fatalf("old schema: %v", err)
	}

	_ = old.Close()

	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	if err = db.SaveUserUsage(ctx, "p", testAt, time.UTC, []UserUsageJob{
		{JobID: "j1", Created: testAt, SlotMs: 1200, BytesBilled: 1024, Done: true},
	}, UserUsageSyncUpdate{}); err != nil {
		t.Fatalf("migrated SaveUserUsage: %v", err)
	}

	rows, err := db.UserUsageRange(ctx, "p", UsageDay(testAt, time.UTC), UsageDay(testAt, time.UTC))
	if err != nil || len(rows) != 1 || rows[0].SlotMs != 1200 {
		t.Fatalf("migrated UserUsageRange = %+v, %v", rows, err)
	}
}

func TestRekeyUserUsageDays(t *testing.T) {
	ctx := context.Background()
	db, _ := openTest(t)
	brt := time.FixedZone("BRT", -3*3600)

	// 01:00 UTC on Dec 8 is 22:00 on Dec 7 in BRT; 12:00 UTC is Dec 8 in both.
	evening := time.Date(2026, 12, 8, 1, 0, 0, 0, time.UTC)
	noon := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)

	for _, project := range []string{"p", "q"} {
		if err := db.SaveUserUsage(ctx, project, noon, time.UTC, []UserUsageJob{
			{JobID: "evening", Created: evening, SlotMs: 1000, BytesBilled: 10, Done: true},
			{JobID: "noon", Created: noon, SlotMs: 2000, BytesBilled: 20, Done: true},
		}, UserUsageSyncUpdate{}); err != nil {
			t.Fatal(err)
		}
	}

	// Control: keys already in the zone move nothing.
	if moved, err := db.RekeyUserUsageDays(ctx, time.UTC); err != nil || moved != 0 {
		t.Fatalf("rekey to UTC = %d, %v; want 0", moved, err)
	}

	moved, err := db.RekeyUserUsageDays(ctx, brt)
	if err != nil || moved != 2 {
		t.Fatalf("rekey to BRT = %d, %v; want 2 (one job per project)", moved, err)
	}

	for _, project := range []string{"p", "q"} {
		rows, err := db.UserUsageRange(ctx, project, "2026-12-01", "2026-12-31")
		if err != nil {
			t.Fatal(err)
		}

		want := []DailyUsage{
			{Day: "2026-12-07", SlotMs: 1000, Jobs: 1, BytesBilled: 10},
			{Day: "2026-12-08", SlotMs: 2000, Jobs: 1, BytesBilled: 20},
		}
		if fmt.Sprint(rows) != fmt.Sprint(want) {
			t.Errorf("%s rows = %+v, want %+v", project, rows, want)
		}
	}

	if moved, err := db.RekeyUserUsageDays(ctx, brt); err != nil || moved != 0 {
		t.Fatalf("second rekey = %d, %v; want 0", moved, err)
	}
}
