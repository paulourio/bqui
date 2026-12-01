//go:build darwin

package ui

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/store"
)

// stubJobs is the fake jobs backend counting jobs.get calls. With hold
// set, each call waits for hold to close or for its context, and records
// how its context ended; failNext fails the next call.
type stubJobs struct {
	*app.FakeBackend

	gets     atomic.Int32
	failNext atomic.Bool
	hold     chan struct{}

	mu    sync.Mutex
	ended map[string]error // job ID → ctx.Err() when its call returned
}

func (b *stubJobs) GetJob(ctx context.Context, ref bq.JobRef) (*bigquery.Job, error) {
	b.gets.Add(1)

	if b.failNext.CompareAndSwap(true, false) {
		return nil, errors.New("stub: jobs.get failed")
	}

	if b.hold != nil {
		select {
		case <-b.hold:
		case <-ctx.Done():
		}
	}

	b.mu.Lock()
	b.ended[ref.JobID] = ctx.Err()
	b.mu.Unlock()

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	return b.FakeBackend.GetJob(ctx, ref)
}

// endedWith returns how the call for id ended and whether it has.
func (b *stubJobs) endedWith(id string) (error, bool) { //nolint:revive // test helper: the error is data
	b.mu.Lock()
	defer b.mu.Unlock()

	err, ok := b.ended[id]

	return err, ok
}

// jobsShell is a shell whose inspector loads jobs from a stubJobs.
func jobsShell(t *testing.T, hold chan struct{}) (*Shell, *stubJobs) {
	t.Helper()

	fake := &app.FakeBackend{}
	jobs := &stubJobs{FakeBackend: fake, hold: hold, ended: map[string]error{}}

	var (
		s   *Shell
		err error
	)

	dir := t.TempDir()

	onMain(t, func() {
		s, err = NewShell(Options{
			Deterministic: true,
			Backend:       fake,
			Queries:       fake,
			Jobs:          jobs,
			SpillDir:      dir,
			Settings:      &store.Settings{BillingProject: "bqui-test"},
		})
	})

	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { onMain(t, func() { objc.Msg(s.Window, "close") }) })

	return s, jobs
}

func seedRef(n string) bq.JobRef {
	return bq.JobRef{Project: app.FakeProject, Location: "US", JobID: "job_seed_" + n}
}

// A newer job in the inspector cancels the previous job's fetch; only
// the newer one shows.
func TestShowJobCancelsSuperseded(t *testing.T) {
	hold := make(chan struct{})
	s, jobs := jobsShell(t, hold)
	p := s.Inspector
	a, b := seedRef("001"), seedRef("002")

	onMain(t, func() {
		p.ShowJob(a)
		p.ShowJob(b)
	})

	deadline := time.Now().Add(5 * time.Second)

	for {
		if err, ok := jobs.endedWith(a.JobID); ok {
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("the superseded fetch ended with %v, want context.Canceled", err)
			}

			break
		}

		if time.Now().After(deadline) {
			t.Fatal("the superseded fetch was not cancelled")
		}

		time.Sleep(10 * time.Millisecond)
	}

	if _, ok := jobs.endedWith(b.JobID); ok {
		t.Fatal("the newer fetch ended before its hold was released")
	}

	close(hold)
	waitJob(t, p)

	onMain(t, func() {
		if p.current.Name != b.JobID || p.job == nil || p.job.err != nil {
			t.Errorf("shows %q (job %+v), want %s loaded", p.current.Name, p.job, b.JobID)
		}
	})
}

// Control: a fetch that nothing supersedes is not cancelled.
func TestShowJobNotCancelledAlone(t *testing.T) {
	hold := make(chan struct{})
	s, jobs := jobsShell(t, hold)
	p := s.Inspector
	a := seedRef("001")

	onMain(t, func() { p.ShowJob(a) })
	time.Sleep(300 * time.Millisecond)

	if err, ok := jobs.endedWith(a.JobID); ok {
		t.Fatalf("the only fetch ended (%v) before its hold was released", err)
	}

	close(hold)
	waitJob(t, p)

	if err, _ := jobs.endedWith(a.JobID); err != nil {
		t.Errorf("the only fetch ended with %v", err)
	}

	onMain(t, func() {
		if p.current.Name != a.JobID || p.job == nil || p.job.err != nil {
			t.Errorf("shows %q (job %+v), want %s loaded", p.current.Name, p.job, a.JobID)
		}
	})
}

// historyJobs shows the History tab's My jobs scope and waits for at
// least two jobs.
func historyJobs(t *testing.T, s *Shell) {
	t.Helper()

	onMain(t, func() {
		s.SelectTab(TabHistory)
		s.History.SetScope(HistoryScopeMine)
	})
	waitMain(t, "the job history", func() bool { return len(s.History.rows()) >= 2 })
	onMain(t, func() { layoutContent(s) })
}

// runsWithJobs lists two runs of seeded jobs in the Runs scope.
func runsWithJobs(t *testing.T, s *Shell) {
	t.Helper()

	onMain(t, func() {
		s.SelectTab(TabHistory)
		s.History.SetScope(HistoryScopeRuns)
		s.Runs.gen++ // drop the scope's own load
		s.Runs.runs = []store.Run{
			{ID: 1, Project: app.FakeProject, JobID: seedRef("001").JobID, Location: "US", SQL: "SELECT 1", State: "done"},
			{ID: 2, Project: app.FakeProject, JobID: seedRef("002").JobID, Location: "US", SQL: "SELECT 2", State: "done"},
		}
		s.Runs.Table.Reload()
		layoutContent(s)
	})
}

func layoutContent(s *Shell) {
	objc.Msg(objc.Msg(s.Window, "contentView"), "layoutSubtreeIfNeeded")
}

// settle lets the main loop run what clicks queued (OnReclick runs on a
// later turn).
func settle(t *testing.T) {
	t.Helper()

	for range 10 {
		onMain(t, func() {})
		time.Sleep(20 * time.Millisecond)
	}
}

// reclickCase drives a jobs list: its table, the column to click, and the
// job ID of row i.
type reclickCase struct {
	table func() *appkit.Table
	col   string
	jobID func(i int) string
}

// checkReclick selects row 0, shows another object, then clicks row 0
// again: one jobs.get per real change, none while the job shows.
func checkReclick(t *testing.T, s *Shell, jobs *stubJobs, c reclickCase) {
	t.Helper()

	p := s.Inspector
	want := c.jobID(0)
	// The job shows, loaded (no SQL to run again is still loaded).
	shows := func() bool {
		return p.current.Name == want && p.job != nil && !errors.Is(p.job.err, errJobLoading) && !errors.Is(p.job.err, errJobFailed)
	}

	onMain(t, func() { c.table().SelectRows(0, 0) })
	waitMain(t, "the selected job", shows)

	if n := jobs.gets.Load(); n != 1 {
		t.Fatalf("selecting the job: %d jobs.get calls, want 1", n)
	}

	onMain(t, func() {
		p.Show(app.ObjectInfo{Kind: app.KindTable, Project: app.FakeProject, Dataset: "analytics", Name: "users"})
	})
	onMain(t, func() { appkit.ClickRow(c.table(), 0, c.col, 1, 0) })
	waitMain(t, "the job after the re-click", shows)

	if n := jobs.gets.Load(); n != 2 {
		t.Fatalf("re-click after another object: %d jobs.get calls, want 2", n)
	}

	var gen uint64

	onMain(t, func() { gen = p.gen })

	for range 6 { // the no-op, then a storm of clicks
		onMain(t, func() { appkit.ClickRow(c.table(), 0, c.col, 1, 0) })
	}

	settle(t) // let queued re-clicks run

	onMain(t, func() {
		if n := jobs.gets.Load(); n != 2 || p.gen != gen {
			t.Errorf("clicks on the shown job: %d jobs.get calls (want 2), gen %d → %d", n, gen, p.gen)
		}
	})
}

func TestHistoryReclickShowsJob(t *testing.T) {
	s, jobs := jobsShell(t, nil)
	historyJobs(t, s)

	checkReclick(t, s, jobs, reclickCase{
		table: func() *appkit.Table { return s.History.Table },
		col:   "job",
		jobID: func(i int) string { return s.History.rows()[i].Ref.JobID },
	})
}

func TestRunsReclickShowsJob(t *testing.T) {
	s, jobs := jobsShell(t, nil)
	runsWithJobs(t, s)

	checkReclick(t, s, jobs, reclickCase{
		table: func() *appkit.Table { return s.Runs.Table },
		col:   "started",
		jobID: func(i int) string { return s.Runs.runs[i].JobID },
	})
}

// A re-click after a failed load fetches the job again.
func TestReclickRetriesFailedJob(t *testing.T) {
	s, jobs := jobsShell(t, nil)
	historyJobs(t, s)
	jobs.failNext.Store(true)

	p := s.Inspector

	onMain(t, func() { s.History.Table.SelectRows(0, 0) })
	waitMain(t, "the failed load", func() bool { return p.job != nil && errors.Is(p.job.err, errJobFailed) })

	onMain(t, func() { appkit.ClickRow(s.History.Table, 0, "job", 1, 0) })
	waitMain(t, "the job after the retry", func() bool {
		return p.job != nil && !errors.Is(p.job.err, errJobLoading) && !errors.Is(p.job.err, errJobFailed)
	})

	if n := jobs.gets.Load(); n != 2 {
		t.Errorf("retry: %d jobs.get calls, want 2", n)
	}
}

// A re-click while the job still loads does nothing.
func TestReclickWhileLoadingNoop(t *testing.T) {
	hold := make(chan struct{})
	defer close(hold)

	s, jobs := jobsShell(t, hold)
	historyJobs(t, s)

	p := s.Inspector

	onMain(t, func() { s.History.Table.SelectRows(0, 0) })
	waitMain(t, "the fetch", func() bool { return jobs.gets.Load() == 1 })
	onMain(t, func() { appkit.ClickRow(s.History.Table, 0, "job", 1, 0) })
	settle(t)

	onMain(t, func() {
		if n := jobs.gets.Load(); n != 1 || p.job == nil || !errors.Is(p.job.err, errJobLoading) {
			t.Errorf("re-click while loading: %d jobs.get calls (want 1), job %+v", n, p.job)
		}
	})
}
