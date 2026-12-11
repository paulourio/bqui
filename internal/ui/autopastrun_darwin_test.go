//go:build darwin

package ui

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/store"
)

// pastRunShell is a Shell over the fake backend with a library workbook of
// n queries and a run history in db.
type pastRunShell struct {
	s       *Shell
	db      *store.DB
	fake    *app.FakeBackend
	queries []store.Query
}

func newPastRunShell(t *testing.T, n int) pastRunShell {
	t.Helper()

	tmp := t.TempDir()

	lib, err := store.OpenLibrary(filepath.Join(tmp, "libraries"), store.DefaultLibrary)
	if err != nil {
		t.Fatal(err)
	}

	wb, err := lib.CreateWorkbook("wb", time.Now())
	if err != nil {
		t.Fatal(err)
	}

	p := pastRunShell{queries: make([]store.Query, n)}

	for i := range p.queries {
		if p.queries[i], err = lib.CreateQuery(wb.Name, "SELECT order_id FROM orders LIMIT 100"); err != nil {
			t.Fatal(err)
		}
	}

	if p.db, err = store.Open(filepath.Join(tmp, "bqui.db")); err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = p.db.Close() })

	w, err := app.OpenWorkspace(app.WorkspaceOptions{DB: p.db, Library: lib, Delay: time.Hour})
	if err != nil {
		t.Fatal(err)
	}

	fake := &app.FakeBackend{}
	p.fake = fake

	onMain(t, func() {
		var serr error

		p.s, serr = NewShell(Options{
			Deterministic: true, Backend: fake, Queries: fake, Jobs: fake, Workspace: w,
			SpillDir: t.TempDir(), Settings: &store.Settings{BillingProject: app.FakeProject},
		})
		if serr != nil {
			t.Fatal(serr)
		}
	})

	t.Cleanup(func() { onMain(t, func() { p.s.Results.Reset() }) })

	return p
}

// open opens query i and returns its file ID.
func (p pastRunShell) open(t *testing.T, i int) (fileID string) {
	t.Helper()
	onMain(t, func() {
		p.s.OpenLibraryQuery(p.queries[i].Path)
		fileID = p.s.Workspace.FileID()
	})

	if fileID == "" {
		t.Fatalf("query %d has no file ID", i)
	}

	return fileID
}

// record adds a run of fileID to the history, ended ago with the job ID
// and account given, and returns it.
func (p pastRunShell) record(t *testing.T, fileID, jobID, user string, ago time.Duration) store.Run {
	t.Helper()

	r := store.Run{
		Started: time.Now().Add(-ago - time.Second), Elapsed: time.Second, Project: app.FakeProject, JobID: jobID,
		Location: "US", SQL: "SELECT order_id FROM orders LIMIT 100", State: "done", Rows: 100, FileID: fileID, User: user,
	}
	if err := p.db.RecordRun(context.Background(), r); err != nil {
		t.Fatal(err)
	}

	return r
}

// offerOf is the link's title for r.
func offerOf(r store.Run) string {
	note, _ := app.PastRunNote(r)

	return note + " — Show Results"
}

func rowsOf(snap app.RunSnapshot) int64 {
	if snap.Grid == nil {
		return 0
	}

	n, _, _ := snap.Grid.Size()

	return n
}

// pastView is what the empty Results pane shows of a past run.
type pastView struct {
	run     *app.Run
	tab     int
	offer   string // the link's title, "" while hidden
	focused bool   // the Results grid holds the keyboard focus
}

func (p pastRunShell) view(t *testing.T) (v pastView) {
	t.Helper()
	onMain(t, func() {
		v.run, v.tab = p.s.Results.Current(), p.s.SelectedTab()
		if link := p.s.Results.PastRunView(); !objc.Send[bool](link, "isHidden") {
			v.offer = objc.GoString(objc.Msg(link, "title"))
		}

		v.focused = objc.Msg(p.s.Window, "firstResponder") == p.s.Results.Table.View
	})

	return v
}

// settle waits until the open query's past-run lookup answered: a run
// shows, or the offer does.
func (p pastRunShell) settle(t *testing.T) pastView {
	t.Helper()

	var v pastView

	waitFor(5*time.Second, func() bool { v = p.view(t); return v.run != nil || v.offer != "" })

	if v.run != nil {
		waitDone(t, v.run)
		v = p.view(t)
	}

	return v
}

// TestPastRunOpensFresh: opening a query whose latest run is the current
// account's and ended under 12 h ago shows its rows on Results with no
// click and without moving the focus; an older run, another account's, and
// the launch's own query keep the link.
func TestPastRunOpensFresh(t *testing.T) {
	p := newPastRunShell(t, 4)

	// The launch's query: offered, never loaded by itself.
	idA := p.open(t, 0)
	idOld, idOther := p.open(t, 1), p.open(t, 2)
	other := p.record(t, idOther, "job_other", "ana@example.com", time.Hour) // before the current account runs

	p.open(t, 0)

	var runA *app.Run

	onMain(t, func() {
		p.s.RunSQL("SELECT order_id FROM orders LIMIT 100")
		runA = p.s.Results.Current()
	})
	waitDone(t, runA)

	jobA := runA.Snapshot().Job
	if jobA == nil {
		t.Fatal("A's run has no job")
	}

	if !waitFor(5*time.Second, func() bool {
		user, _ := p.s.Workspace.RunUser(context.Background())

		return user == "you@example.com"
	}) {
		t.Fatal("A's run was not recorded with its account")
	}

	old := p.record(t, idOld, jobA.JobID, "you@example.com", 12*time.Hour+time.Minute)

	// Leave A and drop its parked run, as after a relaunch.
	p.open(t, 3)
	onMain(t, func() { p.s.DropParkedRuns() })

	onMain(t, func() { objc.Msg(p.s.Window, "makeFirstResponder:", p.s.Editor.Web.View) })

	if got := p.open(t, 0); got != idA {
		t.Fatalf("A's file ID changed: %q, want %q", got, idA)
	}

	v := p.settle(t)
	if v.run == nil || v.run == runA || v.run.Snapshot().Kind != app.RunKindJob {
		t.Fatalf("opening A showed run %v, want its past job loaded by itself (offer %q)", v.run, v.offer)
	}

	if snap := v.run.Snapshot(); snap.State != app.RunDone || snap.Job == nil || snap.Job.JobID != jobA.JobID || rowsOf(snap) != 100 {
		t.Errorf("A's past run: state %v, job %v, %d rows; want done, %s, 100 rows", snap.State, snap.Job, rowsOf(snap), jobA.JobID)
	}

	if v.tab != TabResults || v.offer != "" || v.focused {
		t.Errorf("A: tab %d (want Results), offer %q (want none), grid focused %v (want the focus kept)", v.tab, v.offer, v.focused)
	}

	for _, c := range []struct {
		name string
		i    int
		run  store.Run
	}{{"12 h 01 m old", 1, old}, {"another account's", 2, other}} {
		p.open(t, c.i)

		v := p.settle(t)
		if v.run != nil || v.offer != offerOf(c.run) {
			t.Errorf("%s run: showed run %v, offer %q; want the link only, %q", c.name, v.run, v.offer, offerOf(c.run))
		}
	}
}

// TestPastRunQuickSwitch: switching on before the lookup answers never
// shows the first query's rows under the next one.
func TestPastRunQuickSwitch(t *testing.T) {
	p := newPastRunShell(t, 3)

	p.open(t, 2) // the launch's query
	idA, idB := p.open(t, 0), p.open(t, 1)
	p.record(t, idA, "job_seed_007", "you@example.com", time.Hour)
	runB := p.record(t, idB, "job_old", "you@example.com", 13*time.Hour)
	p.open(t, 2)

	onMain(t, func() {
		p.s.OpenLibraryQuery(p.queries[0].Path)
		p.s.OpenLibraryQuery(p.queries[1].Path) // before A's lookup answers
	})

	v := p.settle(t)
	time.Sleep(300 * time.Millisecond) // a late answer for A would land by now

	if late := p.view(t); late.run != nil || v.run != nil || late.offer != offerOf(runB) {
		t.Errorf("B after a quick switch: run %v (then %v), offer %q; want B's link only, %q", v.run, late.run, late.offer, offerOf(runB))
	}
}

// TestPastRunFallsBack: a fresh run whose results do not load (the job is
// gone) puts the link back and says why in the status bar.
func TestPastRunFallsBack(t *testing.T) {
	p := newPastRunShell(t, 2)

	p.open(t, 1) // the launch's query
	idA := p.open(t, 0)
	runA := p.record(t, idA, "job_gone", "you@example.com", time.Hour)
	p.open(t, 1)
	p.open(t, 0)

	var v pastView

	if !waitFor(5*time.Second, func() bool { v = p.view(t); return v.run == nil && v.offer != "" && v.tab == TabResults }) {
		t.Fatalf("after a failed load: run %v, offer %q, tab %d; want the link back on Results", v.run, v.offer, v.tab)
	}

	if v.offer != offerOf(runA) {
		t.Errorf("offer %q, want %q", v.offer, offerOf(runA))
	}

	var (
		said   bool
		recent []app.StatusMessage
	)

	onMain(t, func() { recent = p.s.Bar.Recent() })

	for _, m := range recent {
		said = said || strings.Contains(m.Text, "did not load") && strings.Contains(m.Text, "job_gone")
	}

	if !said {
		t.Errorf("status %+v, want why the last run's results did not load", recent)
	}
}
