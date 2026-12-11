package app

import (
	"context"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/store"
)

type fakeUsageJobs struct {
	mu      sync.Mutex
	byProj  map[string][]*bigquery.JobListJobs
	filters []bq.JobFilter
	err     error
}

func (f *fakeUsageJobs) ListJobs(_ context.Context, filter bq.JobFilter) (*bq.JobPage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.filters = append(f.filters, filter)
	if f.err != nil {
		return nil, f.err
	}

	var matched []*bigquery.JobListJobs
	for _, j := range f.byProj[filter.Project] {
		if !filter.MinCreation.IsZero() && j.Statistics != nil && j.Statistics.CreationTime > 0 {
			if time.UnixMilli(j.Statistics.CreationTime).Before(filter.MinCreation) {
				continue
			}
		}

		matched = append(matched, j)
	}

	start := 0
	if filter.PageToken != "" {
		_, _ = fmt.Sscanf(filter.PageToken, "%d", &start)
	}

	limit := filter.Limit
	if limit <= 0 {
		limit = 100
	}

	end := min(start+limit, len(matched))
	page := &bq.JobPage{Jobs: matched[min(start, end):end]}
	if end < len(matched) {
		page.NextPageToken = strconv.Itoa(end)
	}

	return page, nil
}

func (f *fakeUsageJobs) GetJob(context.Context, bq.JobRef) (*bigquery.Job, error) {
	return nil, errors.New("unused")
}

func (f *fakeUsageJobs) CancelJob(context.Context, bq.JobRef) error {
	return errors.New("unused")
}

func (f *fakeUsageJobs) setJobs(project string, jobs []*bigquery.JobListJobs) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.byProj == nil {
		f.byProj = make(map[string][]*bigquery.JobListJobs)
	}

	f.byProj[project] = jobs
}

func (f *fakeUsageJobs) setErr(err error) {
	f.mu.Lock()
	f.err = err
	f.mu.Unlock()
}

func (f *fakeUsageJobs) recordedFilters() []bq.JobFilter {
	f.mu.Lock()
	defer f.mu.Unlock()

	out := make([]bq.JobFilter, len(f.filters))
	copy(out, f.filters)

	return out
}

func mkListedJob(project, id, state string, created time.Time, slotMs, bytesBilled int64) *bigquery.JobListJobs {
	return &bigquery.JobListJobs{
		Id:           project + ":US." + id,
		JobReference: &bigquery.JobReference{ProjectId: project, JobId: id, Location: "US"},
		State:        state,
		Statistics: &bigquery.JobStatistics{
			CreationTime: created.UTC().UnixMilli(),
			TotalSlotMs:  slotMs,
			Query:        &bigquery.JobStatistics2{TotalBytesBilled: bytesBilled},
		},
	}
}

func waitUntil(t *testing.T, desc string, cond func() bool) {
	t.Helper()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}

		time.Sleep(10 * time.Millisecond)
	}

	t.Fatalf("timed out waiting for %s", desc)
}

func TestUserUsageColdLoadIncrementalRefreshAndDedup(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "user-usage.db")

	db, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	prior := now.AddDate(0, 0, -5)

	dryRun := mkListedJob("proj-a", "j-dry", "DONE", now, 9_999_999, 0)
	dryRun.Configuration = &bigquery.JobConfiguration{DryRun: true}

	child := mkListedJob("proj-a", "j-child", "DONE", now, 9_999_999, 0)
	child.Statistics.ParentJobId = "j-today"

	running := mkListedJob("proj-a", "j-run", "RUNNING", now.Add(-30*time.Minute), 1_000_000, 0)

	jobs := &fakeUsageJobs{}
	jobs.setJobs("proj-a", []*bigquery.JobListJobs{
		mkListedJob("proj-a", "j-today", "DONE", now.Add(-5*time.Minute), 3_600_000, 10<<20),
		running,
		dryRun,
		child,
		mkListedJob("proj-a", "j-prior", "DONE", prior, 7_200_000, 20<<20),
	})

	var clockMu sync.Mutex
	curNow := now
	clock := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()

		return curNow
	}

	u := NewUserUsage(UserUsageOptions{
		DB:       db,
		Jobs:     jobs,
		Project:  "proj-a",
		Pricing:  DefaultPricing(),
		Interval: time.Hour,
	})
	u.now = clock
	u.zone = time.UTC
	u.Start()

	waitUntil(t, "initial cold load", func() bool {
		s := u.Summary()

		return !s.Loading && !s.SyncedAt.IsZero()
	})

	sum := u.Summary()
	if sum.Scope != UsageScopeAll || sum.Project != "proj-a" {
		t.Fatalf("scope/project = %v / %q", sum.Scope, sum.Project)
	}

	// Today: j-today (3.6M) + j-run (1.0M) = 4.6M ms (dryRun and child excluded).
	if sum.TodayJobs != 2 || sum.TodaySlotMs != 4_600_000 {
		t.Fatalf("after cold load today = %d jobs, %d ms; want 2, 4600000", sum.TodayJobs, sum.TodaySlotMs)
	}

	// 30-day total includes j-prior (7.2M) + today (4.6M) = 11.8M ms.
	if sum.Total30Jobs != 3 || sum.Total30SlotMs != 11_800_000 || sum.Truncated {
		t.Fatalf("after cold load 30d = %d jobs, %d ms, trunc=%v", sum.Total30Jobs, sum.Total30SlotMs, sum.Truncated)
	}

	// Verify UsageJobFields was sent and cold load asked for the 30-day window.
	flts := jobs.recordedFilters()
	if len(flts) != 1 || flts[0].AllUsers || flts[0].Fields != bq.UsageJobFields {
		t.Fatalf("cold load filter = %+v", flts)
	}

	wantWindow := time.Date(2026, 11, 9, 0, 0, 0, 0, time.UTC)
	if !flts[0].MinCreation.Equal(wantWindow) {
		t.Errorf("cold load MinCreation = %v, want %v", flts[0].MinCreation, wantWindow)
	}

	// Local bqui query finishes -> immediately reflected before any API refresh.
	if !u.RecordLocal(RunSnapshot{
		ID:      1,
		Kind:    RunKindQuery,
		SQL:     "SELECT 1",
		State:   RunDone,
		Started: now.Add(1 * time.Minute),
		Job:     &bq.JobRef{Project: "proj-a", Location: "US", JobID: "j-local"},
		SlotMs:  1_800_000,
		Result:  &bq.QueryResult{BytesBilled: 5 << 20},
	}) {
		t.Fatal("RecordLocal returned false")
	}

	if got := u.Summary(); got.TodayJobs != 3 || got.TodaySlotMs != 6_400_000 {
		t.Fatalf("after RecordLocal today = %d jobs, %d ms; want 3, 6400000", got.TodayJobs, got.TodaySlotMs)
	}

	u.Close()
	_ = db.Close()

	// Reopen DB on a new tracker: cached past days load immediately, and the
	// next sync is incremental (MinCreation pulled back to cover j-run, NOT 30d).
	db2, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()

	clockMu.Lock()
	curNow = now.Add(10 * time.Minute)
	clockMu.Unlock()

	jobs2 := &fakeUsageJobs{}
	jobs2.setJobs("proj-a", []*bigquery.JobListJobs{
		mkListedJob("proj-a", "j-local", "DONE", now.Add(1*time.Minute), 1_800_000, 5<<20),
		mkListedJob("proj-a", "j-run", "DONE", now.Add(-30*time.Minute), 2_600_000, 15<<20),
		mkListedJob("proj-a", "j-today", "DONE", now.Add(-5*time.Minute), 3_600_000, 10<<20),
		mkListedJob("proj-a", "j-prior", "DONE", prior, 7_200_000, 20<<20),
	})

	u2 := NewUserUsage(UserUsageOptions{
		DB:       db2,
		Jobs:     jobs2,
		Project:  "proj-a",
		Pricing:  DefaultPricing(),
		Interval: time.Hour,
	})
	u2.now = clock
	u2.zone = time.UTC

	// Before Start(), cached data from SQLite is already available.
	if cached := u2.Summary(); cached.Total30Jobs != 4 || cached.Total30SlotMs != 13_600_000 {
		t.Fatalf("pre-start cached summary = %d jobs, %d ms; want 4, 13600000", cached.Total30Jobs, cached.Total30SlotMs)
	}

	u2.Start()
	defer u2.Close()

	waitUntil(t, "incremental refresh", func() bool {
		return len(jobs2.recordedFilters()) >= 1 && !u2.Summary().Loading && u2.Summary().TodaySlotMs == 8_000_000
	})

	// Incremental MinCreation covers j-run (now - 30m), NOT 30 days ago.
	incFilters := jobs2.recordedFilters()
	if !incFilters[0].MinCreation.Equal(now.Add(-30 * time.Minute)) {
		t.Errorf("incremental MinCreation = %v, want %v (oldest pending job)", incFilters[0].MinCreation, now.Add(-30*time.Minute))
	}

	// Today: j-today (3.6M) + j-run updated (2.6M) + j-local deduped (1.8M) = 8.0M ms; prior day (7.2M) preserved!
	got := u2.Summary()
	if got.TodayJobs != 3 || got.TodaySlotMs != 8_000_000 || got.Total30Jobs != 4 || got.Total30SlotMs != 15_200_000 {
		t.Fatalf("after incremental refresh = today(%d, %d) 30d(%d, %d)", got.TodayJobs, got.TodaySlotMs, got.Total30Jobs, got.Total30SlotMs)
	}

	if math.Abs(got.Total30Cost-DefaultPricing().Cost(15_200_000)) > 1e-9 {
		t.Errorf("30d cost = %v", got.Total30Cost)
	}
}

func TestUserUsageColdLoadCapAndControl(t *testing.T) {
	oldPage, oldCold := userUsagePageSize, maxUserUsageColdPages
	userUsagePageSize, maxUserUsageColdPages = 2, 2
	t.Cleanup(func() {
		userUsagePageSize, maxUserUsageColdPages = oldPage, oldCold
	})

	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)

	makeN := func(n int) []*bigquery.JobListJobs {
		out := make([]*bigquery.JobListJobs, n)
		for i := range n {
			out[i] = mkListedJob("p", fmt.Sprintf("j%d", i), "DONE", now.Add(-time.Duration(i)*time.Minute), 1000, 0)
		}

		return out
	}

	// Control: exactly at cap (4 jobs = 2 pages of 2, no NextPageToken) -> Truncated == false.
	jobsUnder := &fakeUsageJobs{}
	jobsUnder.setJobs("p", makeN(4))

	uUnder := NewUserUsage(UserUsageOptions{Jobs: jobsUnder, Project: "p", Interval: time.Hour})
	uUnder.now = func() time.Time { return now }
	uUnder.zone = time.UTC
	uUnder.Start()
	waitUntil(t, "control sync", func() bool { return !uUnder.Summary().Loading && !uUnder.Summary().SyncedAt.IsZero() })

	if s := uUnder.Summary(); s.Truncated || s.TodayJobs != 4 {
		t.Fatalf("under cap = trunc:%v jobs:%d, want false, 4", s.Truncated, s.TodayJobs)
	}

	uUnder.Close()

	// Over cap: 5 jobs -> stops after 2 pages (4 jobs) and marks Truncated == true.
	jobsOver := &fakeUsageJobs{}
	jobsOver.setJobs("p", makeN(5))

	uOver := NewUserUsage(UserUsageOptions{Jobs: jobsOver, Project: "p", Interval: time.Hour})
	uOver.now = func() time.Time { return now }
	uOver.zone = time.UTC
	uOver.Start()
	waitUntil(t, "over-cap sync", func() bool { return !uOver.Summary().Loading && !uOver.Summary().SyncedAt.IsZero() })

	if s := uOver.Summary(); !s.Truncated || s.TodayJobs != 4 || !strings.Contains(s.SyncStatus(), "Capped at 4 newest jobs") {
		t.Fatalf("over cap = trunc:%v jobs:%d status:%q", s.Truncated, s.TodayJobs, s.SyncStatus())
	}

	uOver.Close()
}

func TestUserUsagePeriodicRefreshProjectSwitchAndErrors(t *testing.T) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)

	jobs := &fakeUsageJobs{}
	jobs.setJobs("proj-a", []*bigquery.JobListJobs{
		mkListedJob("proj-a", "a1", "DONE", now, 1_000_000, 0),
	})
	jobs.setJobs("proj-b", []*bigquery.JobListJobs{
		mkListedJob("proj-b", "b1", "DONE", now, 5_000_000, 0),
	})

	var changes atomic.Int32
	u := NewUserUsage(UserUsageOptions{
		Jobs:     jobs,
		Project:  "proj-a",
		Interval: 40 * time.Millisecond,
		OnChange: func() { changes.Add(1) },
	})
	u.now = func() time.Time { return now }
	u.zone = time.UTC
	u.Start()
	defer u.Close()

	waitUntil(t, "proj-a loaded", func() bool { return u.Summary().TodaySlotMs == 1_000_000 })

	// Add a new job and let the periodic ticker pick it up automatically.
	jobs.setJobs("proj-a", []*bigquery.JobListJobs{
		mkListedJob("proj-a", "a2", "DONE", now, 2_000_000, 0),
		mkListedJob("proj-a", "a1", "DONE", now, 1_000_000, 0),
	})
	waitUntil(t, "periodic refresh picks up a2", func() bool { return u.Summary().TodaySlotMs == 3_000_000 })

	// Inject error -> SyncError populated, cached data still shown; clear error -> recovers.
	jobs.setErr(errors.New("403 access denied"))
	waitUntil(t, "error surfaced", func() bool { return strings.Contains(u.Summary().SyncError, "403 access denied") })

	if got := u.Summary(); got.TodaySlotMs != 3_000_000 || !strings.Contains(got.ToolTip(), "Sync failed:") {
		t.Fatalf("during error summary = %+v", got)
	}

	jobs.setErr(nil)
	waitUntil(t, "error cleared", func() bool { return u.Summary().SyncError == "" })

	// Switch project -> immediately targets proj-b.
	u.SetProject("proj-b")
	waitUntil(t, "proj-b loaded", func() bool { return u.Summary().Project == "proj-b" && u.Summary().TodaySlotMs == 5_000_000 })
}

// TestUserUsageRekeysUTCDaysToLocal covers the upgrade from UTC day keys: jobs
// cached under UTC days move to local days before the first sync, so Today
// starts at local midnight even while jobs.list is unreachable.
func TestUserUsageRekeysUTCDaysToLocal(t *testing.T) {
	brt := time.FixedZone("BRT", -3*3600)
	now := time.Date(2026, 12, 2, 1, 30, 0, 0, time.UTC) // 22:30 on Dec 1 in BRT
	ctx := context.Background()

	db, err := store.Open(filepath.Join(t.TempDir(), "bqui.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// Saved by an older build, keyed by UTC day.
	if err := db.SaveUserUsage(ctx, "p", now, time.UTC, []store.UserUsageJob{
		{JobID: "morning", Created: time.Date(2026, 12, 1, 13, 0, 0, 0, time.UTC), SlotMs: 1_000, Done: true},
		{JobID: "evening", Created: time.Date(2026, 12, 2, 1, 0, 0, 0, time.UTC), SlotMs: 2_000, Done: true},
	}, store.UserUsageSyncUpdate{}); err != nil {
		t.Fatal(err)
	}

	u := NewUserUsage(UserUsageOptions{DB: db, Project: "p"})
	u.now = func() time.Time { return now }
	u.zone = brt

	// Control: before the rekey the evening job still sits on the UTC day.
	if s := u.Summary(); s.TodayDay != "2026-12-01" || s.TodaySlotMs != 1_000 {
		t.Fatalf("before rekey: today %s %d ms, want 2026-12-01 1000 ms", s.TodayDay, s.TodaySlotMs)
	}

	u.rekeyDays(ctx)

	if s := u.Summary(); s.TodayDay != "2026-12-01" || s.TodaySlotMs != 3_000 || s.TodayJobs != 2 {
		t.Fatalf("after rekey: today %s %d ms %d jobs, want 2026-12-01 3000 ms 2 jobs", s.TodayDay, s.TodaySlotMs, s.TodayJobs)
	}
}

func TestPlanUserUsageSyncWindowStartsAtLocalMidnight(t *testing.T) {
	brt := time.FixedZone("BRT", -3*3600)
	now := time.Date(2026, 12, 8, 1, 0, 0, 0, time.UTC) // 22:00 on Dec 7 in BRT

	for _, tc := range []struct {
		zone *time.Location
		want time.Time
	}{
		{brt, time.Date(2026, 11, 8, 0, 0, 0, 0, brt)},
		{time.UTC, time.Date(2026, 11, 9, 0, 0, 0, 0, time.UTC)},
	} {
		cold, minCreation, _ := planUserUsageSync(now, tc.zone, store.UserUsageSyncState{})
		if !cold || !minCreation.Equal(tc.want) {
			t.Errorf("%s: cold %v, window start %v; want cold from %v", tc.zone, cold, minCreation, tc.want)
		}
	}
}
