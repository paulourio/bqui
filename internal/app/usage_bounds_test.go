package app

import (
	"bytes"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/store"
)

// lockedLog collects log lines from several goroutines.
type lockedLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *lockedLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	return l.buf.Write(p)
}

func (l *lockedLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()

	return l.buf.String()
}

func openUsageDB(t *testing.T) *store.DB {
	t.Helper()

	db, err := store.Open(filepath.Join(t.TempDir(), "bqui.db"))
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = db.Close() })

	return db
}

// Both usage write queues hold at most maxUsageWrites writes: one more is
// dropped with a warning naming the limit, while exactly maxUsageWrites
// queue without one. The writers hold the lock that the drain needs, so
// nothing drains while the queue fills.
func TestUsageWritesBound(t *testing.T) {
	t.Run("tracker", func(t *testing.T) {
		var logs lockedLog

		tr := NewUsageTracker(openUsageDB(t), slog.New(slog.NewTextHandler(&logs, nil)))

		tr.mu.Lock()
		for i := range maxUsageWrites {
			tr.enqueueLocked(usageWrite{at: time.Now(), jobKey: fmt.Sprintf("p:US.j%d", i), slotMs: 1})
		}

		atBound, warned := len(tr.queue), strings.Contains(logs.String(), "write queue full")
		tr.enqueueLocked(usageWrite{at: time.Now(), jobKey: "p:US.over", slotMs: 1})
		overBound := len(tr.queue)
		tr.mu.Unlock()

		if atBound != maxUsageWrites || warned {
			t.Errorf("at the bound: %d queued, warned %v; want %d, no warning", atBound, warned, maxUsageWrites)
		}

		if overBound != maxUsageWrites || !strings.Contains(logs.String(), fmt.Sprintf("limit=%d", maxUsageWrites)) {
			t.Errorf("over the bound: %d queued, log %q; want %d and a warning naming the limit", overBound, logs.String(), maxUsageWrites)
		}

		if !tr.Wait(10 * time.Second) {
			t.Fatal("the queue did not drain")
		}
	})

	t.Run("user usage", func(t *testing.T) {
		var logs lockedLog

		u := NewUserUsage(UserUsageOptions{DB: openUsageDB(t), Project: "p", Log: slog.New(slog.NewTextHandler(&logs, nil))})
		t.Cleanup(u.Close)

		job := func(id string) localUserUsageWrite {
			return localUserUsageWrite{project: "p", now: time.Now(), job: store.UserUsageJob{JobID: id, Created: time.Now(), Done: true, SlotMs: 1}}
		}

		u.mu.Lock()
		for i := range maxUsageWrites {
			u.enqueueLocalLocked(job(fmt.Sprintf("j%d", i)))
		}

		atBound, warned := len(u.localQueue), strings.Contains(logs.String(), "write queue full")
		u.enqueueLocalLocked(job("over"))
		overBound := len(u.localQueue)
		u.mu.Unlock()

		if atBound != maxUsageWrites || warned {
			t.Errorf("at the bound: %d queued, warned %v; want %d, no warning", atBound, warned, maxUsageWrites)
		}

		if overBound != maxUsageWrites || !strings.Contains(logs.String(), fmt.Sprintf("limit=%d", maxUsageWrites)) {
			t.Errorf("over the bound: %d queued, log %q; want %d and a warning naming the limit", overBound, logs.String(), maxUsageWrites)
		}

		if !u.WaitLocal(10 * time.Second) {
			t.Fatal("the queue did not drain")
		}
	})
}

// Both dedup sets remember at most maxSeenUsageJobs jobs, forgetting the
// oldest first; exactly maxSeenUsageJobs are all remembered.
func TestSeenUsageJobsBound(t *testing.T) {
	check := func(t *testing.T, remember func(string), seen func(string) bool, size func() int) {
		t.Helper()

		for i := range maxSeenUsageJobs {
			remember(fmt.Sprintf("j%d", i))
		}

		if size() != maxSeenUsageJobs || !seen("j0") {
			t.Fatalf("at the bound: %d remembered (first kept: %v), want %d with the first", size(), seen("j0"), maxSeenUsageJobs)
		}

		remember("over")

		if size() != maxSeenUsageJobs || seen("j0") || !seen("j1") || !seen("over") {
			t.Fatalf("over the bound: %d remembered, first %v, second %v, new %v; want %d without only the first",
				size(), seen("j0"), seen("j1"), seen("over"), maxSeenUsageJobs)
		}
	}

	t.Run("tracker", func(t *testing.T) {
		tr := NewUsageTracker(nil, nil)

		check(t, tr.rememberLocked,
			func(k string) bool { _, ok := tr.seen[k]; return ok },
			func() int { return max(len(tr.seen), len(tr.seenOrd)) })
	})

	t.Run("user usage", func(t *testing.T) {
		u := NewUserUsage(UserUsageOptions{Project: "p"})

		check(t, u.rememberLocalLocked,
			func(k string) bool { _, ok := u.localSeen[k]; return ok },
			func() int { return max(len(u.localSeen), len(u.localSeenOrd)) })
	})
}

// An incremental refresh reads at most maxUserUsageRefreshPages pages: jobs
// that fill exactly that many pages are all read without a cap, one more
// job stops the pass at the bound and marks it capped.
func TestUserUsageRefreshPagesBound(t *testing.T) {
	oldPage, oldRefresh := userUsagePageSize, maxUserUsageRefreshPages
	userUsagePageSize, maxUserUsageRefreshPages = 2, 2
	t.Cleanup(func() {
		userUsagePageSize, maxUserUsageRefreshPages = oldPage, oldRefresh
	})

	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	state := store.UserUsageSyncState{Project: "p", ColdLoadedAt: now.Add(-2 * time.Hour), Watermark: now.Add(-time.Hour)}

	cold, minCreation, maxPages := planUserUsageSync(now, time.UTC, state)
	if cold || maxPages != maxUserUsageRefreshPages {
		t.Fatalf("plan = cold %v, %d pages; want an incremental refresh of %d pages", cold, maxPages, maxUserUsageRefreshPages)
	}

	run := func(n int) (hitCap bool, calls int) {
		listed := make([]*bigquery.JobListJobs, n)
		for i := range listed {
			listed[i] = mkListedJob("p", fmt.Sprintf("j%d", i), "DONE", now.Add(-time.Duration(i)*time.Minute), 1000, 0)
		}

		jobs := &fakeUsageJobs{}
		jobs.setJobs("p", listed)

		u := NewUserUsage(UserUsageOptions{Jobs: jobs, Project: "p"})
		u.now = func() time.Time { return now }
		u.zone = time.UTC

		hitCap, ok := u.fetchSyncPages(t.Context(), "p", u.gen, now, false, minCreation, maxPages)
		if !ok {
			t.Fatalf("%d jobs: the pass failed", n)
		}

		return hitCap, len(jobs.recordedFilters())
	}

	at := userUsagePageSize * maxUserUsageRefreshPages

	if hitCap, calls := run(at); hitCap || calls != maxUserUsageRefreshPages {
		t.Errorf("at the bound: capped %v after %d pages, want not capped after %d", hitCap, calls, maxUserUsageRefreshPages)
	}

	if hitCap, calls := run(at + 1); !hitCap || calls != maxUserUsageRefreshPages {
		t.Errorf("over the bound: capped %v after %d pages, want capped after %d", hitCap, calls, maxUserUsageRefreshPages)
	}
}

// Without a database, user usage keeps the jobs of at most
// maxMemUsageProjects projects, never dropping the active one; exactly
// maxMemUsageProjects projects are all kept.
func TestMemUsageProjectsBound(t *testing.T) {
	u := NewUserUsage(UserUsageOptions{Project: "p00"})
	now := time.Now()

	save := func(project string) {
		u.mu.Lock()
		defer u.mu.Unlock()

		u.saveMemLocked(project, now, []store.UserUsageJob{{JobID: "j", Created: now, Done: true, SlotMs: 1}}, store.UserUsageSyncUpdate{})
	}

	for i := range maxMemUsageProjects {
		save(fmt.Sprintf("p%02d", i))
	}

	if len(u.memJobs) != maxMemUsageProjects {
		t.Fatalf("at the bound: %d projects, want %d", len(u.memJobs), maxMemUsageProjects)
	}

	save("new")

	if len(u.memJobs) != maxMemUsageProjects || u.memJobs["new"] == nil || u.memJobs["p00"] == nil {
		t.Fatalf("over the bound: %d projects (new kept %v, active kept %v), want %d with both",
			len(u.memJobs), u.memJobs["new"] != nil, u.memJobs["p00"] != nil, maxMemUsageProjects)
	}
}
