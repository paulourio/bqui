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

// A search with no match pages on only while the History tab shows, and
// stops at a failed page: one failing call, not a loop.
func TestHistorySearchPagingBounds(t *testing.T) {
	s, jobs := newFlakyJobsShell(t)
	p := s.History

	onMain(t, func() {
		s.SelectTab(TabHistory)
		p.SetScope(HistoryScopeProject) // 120 jobs in pages of 50
	})
	settleHistory(t, p)

	// Hidden tab: the search waits.
	before := jobs.calls.Load()

	onMain(t, func() {
		s.SelectTab(TabResults)
		p.SetFilter("zzz-no-such-job")
	})
	settleHistory(t, p)

	if n := jobs.calls.Load() - before; n != 0 {
		t.Errorf("a search on the hidden History tab made %d calls, want 0", n)
	}

	// Shown again, with page 2 failing: one call, then it stops.
	jobs.fail.Store(true)

	onMain(t, func() { s.SelectTab(TabHistory) })
	settleHistory(t, p)
	settleHistory(t, p)

	var text string

	onMain(t, func() { text, _ = p.NoteText() })

	if n := jobs.calls.Load() - before; n != 1 || text != "Could not list jobs: no such host" {
		t.Errorf("search over a failing page: %d calls (want 1), note %q", n, text)
	}

	// Control: once pages load again, Refresh pages the search through.
	jobs.fail.Store(false)
	onMain(t, p.Reload)
	waitMain(t, "the search to page through", func() bool { return !p.Model.HasMore() && !p.Model.Loading() })

	var all int

	onMain(t, func() { all = len(p.Model.Rows()) })

	if all != 120 {
		t.Errorf("after Refresh the search loaded %d jobs, want 120", all)
	}
}
