//go:build darwin

package ui

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"fmt"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/objc"

	"github.com/paulourio/bqui/internal/results"
)

// serverRows is more than testLocal, the local sort's limit in these
// tests: the default (500,000) would make the fake encode that many rows.
const serverRows = 60_000

var testLocal = results.SortLimits{Rows: 50_000, KeyBytes: 64 << 20}

// testSorter is the server tier over a fake runner; it counts the sort
// jobs it starts.
type testSorter struct {
	rn    *app.Runner
	limit int64

	mu      sync.Mutex
	started []*app.Run
}

func (ts *testSorter) ProbeTable(ctx context.Context, ref bq.TableRef) (app.TableProbe, error) {
	return ts.rn.ProbeTable(ctx, ref)
}

func (ts *testSorter) ResortBase() (app.ResortRequest, error) {
	return app.ResortRequest{Project: app.FakeProject, MaxBytesBilled: ts.limit}, nil
}

func (ts *testSorter) PrepareResort(ctx context.Context, req app.ResortRequest) (bq.QueryRequest, error) {
	return ts.rn.PrepareResort(ctx, req)
}

func (ts *testSorter) StartResort(_ *app.Run, q bq.QueryRequest) *app.Run {
	run := ts.rn.Start(q)

	ts.mu.Lock()
	ts.started = append(ts.started, run)
	ts.mu.Unlock()

	return run
}

func (ts *testSorter) jobs() int {
	ts.mu.Lock()
	defer ts.mu.Unlock()

	return len(ts.started)
}

// serverPane runs a 60,000-row query whose result table the fake keeps,
// in a pane with the server tier; the runner's updates reach the pane.
func serverPane(t *testing.T) (*ResultsPane, *testSorter, *app.FakeBackend, *app.Run) {
	t.Helper()

	fs, err := app.NewFakeStorage(t.TempDir(), serverRows, 5_000)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = fs.Close() })

	be := &app.FakeBackend{StorageResults: true}

	var p *ResultsPane

	rn := app.NewRunner(app.RunnerOptions{
		Backend: be, Metadata: be, Storage: fs.Opener(), Post: objc.Main, SpillDir: t.TempDir(),
		OnUpdate: func(r *app.Run) {
			if p != nil {
				p.Update(r)
			}
		},
	})
	ts := &testSorter{rn: rn}

	var (
		win objc.ID
		run *app.Run
	)

	onMain(t, func() {
		p = newResultsPane(objc.Main)
		p.Server, p.sortLimits = ts, testLocal
		p.Notify = func(msg string) { t.Logf("notify: %s", msg) }
		win = appkit.NewWindow("ui-sortserver", appkit.MakeRect(0, 0, 1200, 900))
		appkit.AddFilling(objc.Msg(win, "contentView"), p.View, 0)

		run = rn.Start(bq.QueryRequest{SQL: "SELECT * FROM orders_storage LIMIT 60000", Project: app.FakeProject, RequireJob: true})
		p.Show(run)
	})

	t.Cleanup(func() {
		onMain(t, func() { p.Reset(); objc.Msg(win, "close") })
	})

	if !waitSorted(t, func() bool { return p.snap.State == app.RunDone && p.sort.probe.known }) {
		t.Fatalf("the query never finished with its table probed: %v %+v", p.snap.State, p.sort.probe)
	}

	return p, ts, be, run
}

// waitSorted checks cond on the main thread until it holds, for at most 30 s.
func waitSorted(t *testing.T, cond func() bool) bool {
	t.Helper()

	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		ok := false
		onMain(t, func() { ok = cond() })

		if ok {
			return true
		}
	}

	return false
}

// firstID is the first table line's order_id, without digit grouping.
func firstID(p *ResultsPane, col int) string {
	return strings.NewReplacer(",", "", " ", "").Replace(p.src.FitText(0, colKey(col)).Text)
}

// TestResultsSortServer: a result over the local limit sorts on the
// server. The probe enables the sort items; ▼ shows the job's grid while
// the pane's run, its status bytes and export stay the query's; the
// server's order closes the job and shows the query's grid again.
func TestResultsSortServer(t *testing.T) {
	p, ts, _, run := serverPane(t)

	var id int

	onMain(t, func() {
		id = p.ColumnIndex("order_id")

		if tier := p.sortTier(id); tier.Kind != app.TierServer {
			t.Errorf("tier %+v, want the server's", tier)
		}

		if titles := strings.Join(p.HeaderMenuTitles(id), "\n"); strings.Contains(titles, "[Sort Descending]") {
			t.Errorf("sort items disabled:\n%s", titles)
		}

		p.requestSort(results.SortBy(id, true))

		if s := p.StatusText(); !strings.Contains(s, "sorting by order_id ▼ on the server…") {
			t.Errorf("status while sorting %q", s)
		}
	})

	shown := func(want results.SortKey) func() bool {
		return func() bool {
			key, pending := p.SortState()

			return key == want && !pending
		}
	}

	if !waitSorted(t, shown(results.SortBy(id, true))) {
		t.Fatalf("the server sort never showed: %s", sortDebug(t, p))
	}

	onMain(t, func() {
		if got := firstID(p, id); got != "60000" {
			t.Errorf("first order_id %q, want 60000", got)
		}

		if p.Current() != run || p.sort.base == nil || p.grid == p.sort.base {
			t.Error("the pane's run or grid is not the query's base")
		}

		if s := p.StatusText(); !strings.Contains(s, "sorted by order_id ▼ on the server") {
			t.Errorf("status %q", s)
		}

		if p.SortIndicator(id) != appkit.SortDescending {
			t.Errorf("indicator %d", p.SortIndicator(id))
		}

		// The job's grid pages like any other: a first window only.
		if rows, more := p.LoadedRows(); rows >= serverRows || !more {
			t.Errorf("sorted grid: %d rows, more %v", rows, more)
		}

		p.requestSort(results.ServerOrder)

		if p.sort.job != nil || p.sort.base != nil || p.grid != run.Snapshot().Grid {
			t.Error("server order kept the sort job")
		}

		if got := firstID(p, id); got != "1" {
			t.Errorf("server order: first order_id %q", got)
		}
	})

	if n := ts.jobs(); n != 1 {
		t.Errorf("%d sort jobs, want 1", n)
	}
}

// TestResultsSortServerOneJob: a second sort replaces the first job, and
// a new run closes the job; the closed jobs end.
func TestResultsSortServerOneJob(t *testing.T) {
	p, ts, _, _ := serverPane(t)

	var id int

	onMain(t, func() {
		id = p.ColumnIndex("order_id")
		p.requestSort(results.SortBy(id, true))
	})

	if !waitSorted(t, func() bool { k, w := p.SortState(); return k.On && !w }) {
		t.Fatalf("first sort never showed: %s", sortDebug(t, p))
	}

	var first *app.Run

	onMain(t, func() {
		first = p.sort.job
		p.requestSort(results.SortBy(id, false))
	})

	if !waitSorted(t, func() bool { k, w := p.SortState(); return k == results.SortBy(id, false) && !w }) {
		t.Fatal("second sort never showed")
	}

	select {
	case <-first.Done():
	case <-time.After(10 * time.Second):
		t.Error("the replaced sort job never ended")
	}

	if n := ts.jobs(); n != 2 {
		t.Errorf("%d sort jobs, want 2", n)
	}

	var second *app.Run

	onMain(t, func() {
		if got := firstID(p, id); got != "1" {
			t.Errorf("▲ first order_id %q", got)
		}

		second = p.sort.job
		p.Reset()

		if p.sort.job != nil {
			t.Error("Reset kept the sort job")
		}
	})

	select {
	case <-second.Done():
	case <-time.After(10 * time.Second):
		t.Error("the sort job outlived Reset")
	}
}

// TestResultsSortServerRefused: over the byte limit no job runs and the
// message names the limit; a declined cost question runs none either;
// an expired table disables the items with the reason.
func TestResultsSortServerRefused(t *testing.T) {
	p, ts, be, _ := serverPane(t)

	var (
		id    int
		notes []string
		asked int64
	)

	onMain(t, func() {
		id = p.ColumnIndex("order_id")
		p.Notify = func(s string) { notes = append(notes, s) }

		ts.limit = 1
		p.requestSort(results.SortBy(id, true))
	})

	if !waitSorted(t, func() bool { _, w := p.SortState(); return !w }) {
		t.Fatal("the refused sort never ended")
	}

	onMain(t, func() {
		if len(notes) != 1 || !strings.Contains(notes[0], "over the limit") {
			t.Errorf("byte limit notes %q", notes)
		}

		ts.limit = 0
		be.DryRunBytes = 2 << 30
		p.SetSortConfirm(func(b int64) bool { asked = b; return false })
		p.requestSort(results.SortBy(id, true))
	})

	if !waitSorted(t, func() bool { _, w := p.SortState(); return !w }) {
		t.Fatal("the declined sort never ended")
	}

	onMain(t, func() {
		if key, _ := p.SortState(); asked != 2<<30 || key.On || ts.jobs() != 0 {
			t.Errorf("declined: asked %d, order %+v, jobs %d", asked, key, ts.jobs())
		}

		be.ExpireTable(p.snap.ResultTable.Table)
		be.DryRunBytes = 0
		p.SetSortConfirm(nil)
		p.requestSort(results.SortBy(id, true))
	})

	if !waitSorted(t, func() bool { _, w := p.SortState(); return !w }) {
		t.Fatal("the expired sort never ended")
	}

	onMain(t, func() {
		if last := notes[len(notes)-1]; last != app.ReasonExpired {
			t.Errorf("expired note %q", last)
		}

		if titles := strings.Join(p.HeaderMenuTitles(id), "\n"); !strings.Contains(titles, "[Sort Descending]") ||
			!strings.Contains(titles, app.ReasonExpired) {
			t.Errorf("menu after expiry:\n%s", titles)
		}
	})
}

// TestResultsSortNoServer: a pane without the server tier (the preview's)
// keeps a large result's sort items disabled with the local limit.
func TestResultsSortNoServer(t *testing.T) {
	p, _, _, _ := serverPane(t)

	onMain(t, func() {
		p.Server = nil
		id := p.ColumnIndex("order_id")

		if titles := strings.Join(p.HeaderMenuTitles(id), "\n"); !strings.Contains(titles, app.ReasonNoTable) {
			t.Errorf("menu without the server tier:\n%s", titles)
		}
	})
}

// sortDebug describes the pane's sort state for a failure message.
func sortDebug(t *testing.T, p *ResultsPane) string {
	t.Helper()

	var out string

	onMain(t, func() {
		st := p.sort
		out = fmt.Sprintf("key %+v want %+v waiting %v server %v cancel %v job %v base %v job state %v err %v grid %v status %q",
			st.key, st.want, st.waiting, st.server, st.cancel != nil, st.job != nil, st.base != nil,
			st.jobSnap.State, st.jobSnap.Err, st.jobSnap.Grid != nil, p.StatusText())
	})

	return out
}

// A window is busy while a server sort job runs, and not once that job is
// done, though the pane keeps the job.
func TestBusyClearsAfterServerSortCompletes(t *testing.T) {
	s, _, _ := newLibraryShell(t, "SELECT 1")
	defer onMain(t, s.Close)

	hold := make(chan struct{})
	defer close(hold)

	var doneRun *app.Run
	onMain(t, func() {
		doneRun = s.Runner.OpenJob(bq.JobRef{Project: "p", Location: "US", JobID: "sort_done"})
		s.Results.sort.job = doneRun
	})
	waitDone(t, doneRun)
	onMain(t, func() {
		if s.busy() {
			t.Errorf("expected busy() == false once server-sort job reached RunDone, got true (state=%v)", doneRun.Snapshot().State)
		}
		doneRun.Release()
		s.Results.sort.job = nil
	})

	holdBackend := &app.FakeBackend{QueryHold: hold}
	holdRunner := app.NewRunner(app.RunnerOptions{
		Backend: holdBackend, Metadata: holdBackend, Jobs: holdBackend, Post: s.main, SpillDir: t.TempDir(),
	})
	var heldSort *app.Run
	onMain(t, func() {
		heldSort = holdRunner.Start(bq.QueryRequest{SQL: "SELECT 1", Project: app.FakeProject})
		s.Results.sort.job = heldSort
		if !s.busy() {
			t.Error("expected busy() == true while server-sort job is running")
		}
		heldSort.Cancel()
	})
	waitDone(t, heldSort)
	onMain(t, func() {
		if s.busy() {
			t.Error("expected busy() == false after server-sort job stopped")
		}
		s.Results.sort.job = nil
	})
}
