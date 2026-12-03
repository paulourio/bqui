//go:build darwin

package ui

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/store"
)

// flakyJobs is the fake backend whose jobs listing fails every page after
// the first (a token is set) while fail is on, counting the calls.
type flakyJobs struct {
	*app.FakeBackend
	fail  atomic.Bool
	calls atomic.Int64
}

func (f *flakyJobs) ListJobs(ctx context.Context, filter bq.JobFilter) (*bq.JobPage, error) {
	f.calls.Add(1)

	if f.fail.Load() && filter.PageToken != "" {
		return nil, errors.New("no such host")
	}

	return f.FakeBackend.ListJobs(ctx, filter)
}

// newFlakyJobsShell is newReleaseShell with jobs listed by a flakyJobs.
func newFlakyJobsShell(t *testing.T) (*Shell, *flakyJobs) {
	t.Helper()

	fake := &app.FakeBackend{}
	jobs := &flakyJobs{FakeBackend: fake}

	var s *Shell

	onMain(t, func() {
		var err error

		s, err = NewShell(Options{
			Deterministic: true,
			Backend:       fake,
			Queries:       fake,
			Jobs:          jobs,
			SpillDir:      t.TempDir(),
			Settings:      &store.Settings{BillingProject: "bqui-test"},
		})
		if err != nil {
			t.Fatal(err)
		}
	})

	return s, jobs
}

// settleHistory lets fetches finish and their replies reach the main thread.
func settleHistory(t *testing.T, p *HistoryPane) {
	t.Helper()
	time.Sleep(200 * time.Millisecond)
	waitMain(t, "History to settle", func() bool { return !p.Model.Loading() })
}

// Drawing the last rows asks for the next page; once that page failed,
// drawing them again does not ask again (Refresh is the retry).
func TestHistoryScrollStopsAtFailedPage(t *testing.T) {
	s, jobs := newFlakyJobsShell(t)
	p := s.History

	jobs.fail.Store(true) // page 1 loads, page 2 fails

	onMain(t, func() {
		s.SelectTab(TabHistory)
		p.SetScope(HistoryScopeProject) // 120 jobs in pages of 50
	})
	settleHistory(t, p)

	for range 5 { // the table redraws its last rows
		onMain(t, func() { historySource{p}.CellText(len(p.rows())-1, "query") })
		settleHistory(t, p)
	}

	// Page 1, then page 2 once, whoever asked first.
	if n := jobs.calls.Load(); n != 2 {
		t.Errorf("drawing the last rows 5 times around a failed page made %d calls, want 2", n)
	}
}
