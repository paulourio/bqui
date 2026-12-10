//go:build darwin

package ui

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/store"
)

func runAgainView(t *testing.T, p *InspectorPane) (shown, enabled bool, tip string) {
	t.Helper()

	onMain(t, func() {
		b := p.RunAgainButton()
		shown = !objc.Send[bool](b, "isHidden") && !objc.Send[bool](p.actions, "isHidden")
		enabled = objc.Send[bool](b, "isEnabled")
		tip = objc.GoString(objc.Msg(b, "toolTip"))
	})

	return shown, enabled, tip
}

// waitJob waits until the inspector finished loading the job it shows.
func waitJob(t *testing.T, p *InspectorPane) {
	t.Helper()

	for deadline := time.Now().Add(10 * time.Second); ; {
		var loading bool

		onMain(t, func() { loading = p.job != nil && errors.Is(p.job.err, errJobLoading) })

		if !loading {
			return
		}

		if time.Now().After(deadline) {
			t.Fatal("job never loaded")
		}

		time.Sleep(10 * time.Millisecond)
	}
}

// Run Again shows for a job only, and is enabled when the job has SQL and
// no query runs; the tooltip says why it is not.
func TestInspectorRunAgainButton(t *testing.T) {
	s := newReleaseShell(t)
	p := s.Inspector
	ref := bq.JobRef{Project: app.FakeProject, Location: "US", JobID: "job_seed_007"}

	onMain(t, func() { p.ShowJob(ref) })
	waitJob(t, p)

	if shown, enabled, tip := runAgainView(t, p); !shown || !enabled || tip != "Run Again" {
		t.Errorf("loaded job: shown %v, enabled %v, tip %q", shown, enabled, tip)
	}

	onMain(t, func() { p.Show(app.ObjectInfo{Kind: app.KindProject, Project: "p"}) })

	if shown, _, _ := runAgainView(t, p); shown {
		t.Error("Run Again shown for a project")
	}

	onMain(t, func() { p.ShowJob(bq.JobRef{Project: app.FakeProject, Location: "US", JobID: "job_missing"}) })
	waitJob(t, p)

	if shown, enabled, tip := runAgainView(t, p); !shown || enabled || !strings.Contains(tip, "did not load") {
		t.Errorf("missing job: shown %v, enabled %v, tip %q", shown, enabled, tip)
	}

	onMain(t, func() {
		p.ShowJob(ref)
		p.jobLoaded(&bigquery.Job{Configuration: &bigquery.JobConfiguration{JobType: "LOAD"}}, nil)
		p.gen++ // drop the real load
	})

	if _, enabled, tip := runAgainView(t, p); enabled || !strings.Contains(tip, "no SQL") {
		t.Errorf("load job: enabled %v, tip %q", enabled, tip)
	}
}

// While a query runs, Run Again is disabled and ignored, as Run is. The
// fake holds the query until the test ends, so "running" never depends on
// how fast the machine is.
func TestRunJobAgainIsBlockedWhileRunning(t *testing.T) {
	hold := make(chan struct{})
	defer close(hold)

	s := newSlowShell(t)
	s.opts.Queries.(*app.FakeBackend).QueryHold = hold
	p := s.Inspector
	ref := bq.JobRef{Project: app.FakeProject, Location: "US", JobID: "job_x"}

	var (
		before, after int
		active, now   *app.Run
	)

	onMain(t, func() {
		p.ShowJob(ref)
		p.gen++ // keep the job as set below
		p.job.sql, p.job.err = "SELECT 1", nil
		p.syncRunAgain()
	})

	if _, enabled, _ := runAgainView(t, p); !enabled {
		t.Fatal("control: Run Again disabled with no query running")
	}

	onMain(t, func() {
		s.RunSQL("SELECT order_id FROM orders LIMIT 10")
		active = s.Results.Current()
	})

	_, enabled, tip := runAgainView(t, p)

	onMain(t, func() {
		before = s.BlockedRuns()
		p.RunAgain()
		s.RunJobAgain(ref, "SELECT 1")
		after, now = s.BlockedRuns(), s.Results.Current()
		s.Stop()
	})

	if enabled || !strings.Contains(tip, "running") {
		t.Errorf("during a run: enabled %v, tip %q", enabled, tip)
	}

	if after != before+2 || now != active {
		t.Errorf("Run Again during a run: blocked %d → %d (want +2), same run %v", before, after, now == active)
	}
}

// newLibraryShell builds a Shell over a library holding one workbook with
// the given query texts, and returns the queries.
func newLibraryShell(t *testing.T, texts ...string) (*Shell, *store.Library, []store.Query) {
	t.Helper()

	return newLibraryShellWith(t, nil, texts...)
}

// newLibraryShellWith is newLibraryShell with set, when not nil, changing
// the Shell's options before it is built.
func newLibraryShellWith(t *testing.T, set func(*Options), texts ...string) (*Shell, *store.Library, []store.Query) {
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

	qs := make([]store.Query, len(texts))
	for i, text := range texts {
		if qs[i], err = lib.CreateQuery(wb.Name, text); err != nil {
			t.Fatal(err)
		}
	}

	db, err := store.Open(filepath.Join(tmp, "bqui.db"))
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = db.Close() })

	w, err := app.OpenWorkspace(app.WorkspaceOptions{DB: db, Library: lib, Delay: time.Hour})
	if err != nil {
		t.Fatal(err)
	}

	fake := &app.FakeBackend{}

	var s *Shell

	onMain(t, func() {
		var serr error

		opts := Options{
			Deterministic: true, Backend: fake, Queries: fake, Jobs: fake, Workspace: w,
			SpillDir: t.TempDir(), Settings: &store.Settings{BillingProject: "bqui-test"},
		}
		if set != nil {
			set(&opts)
		}

		s, serr = NewShell(opts)
		if serr != nil {
			t.Fatal(serr)
		}

		s.OpenLibraryQuery(qs[0].Path)
	})

	return s, lib, qs
}

func openQuery(t *testing.T, s *Shell) string {
	t.Helper()

	var path string

	onMain(t, func() {
		q, _ := s.Workspace.CurrentQuery()
		path = q.Path
	})

	return path
}

// Opening another query while Run Again searches the library stops it:
// it does not switch away from what the user opened, nor create a query.
func TestRunAgainStopsWhenAnotherQueryOpens(t *testing.T) {
	s, lib, qs := newLibraryShell(t, "SELECT 'a'", "SELECT 'b'")
	ref := bq.JobRef{Project: app.FakeProject, Location: "US", JobID: "job_elsewhere"}
	before := len(lib.MustWorkbooks())

	// The search's result is posted to the main thread, so it cannot land
	// before this closure returns.
	onMain(t, func() {
		s.runAgain.gen++
		s.placeRunAgain(s.runAgain.gen, s.Workspace.DocKey(), ref, "SELECT 'job'")
		s.OpenLibraryQuery(qs[1].Path)
	})

	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		var searching bool

		onMain(t, func() { searching = s.runAgain.cancel != nil })

		if !searching {
			break
		}
	}

	onMain(t, func() {}) // let a posted result land

	if got := openQuery(t, s); got != qs[1].Path || len(lib.MustWorkbooks()) != before {
		t.Errorf("open %q (want %q), %d workbooks (want %d)", got, qs[1].Path, len(lib.MustWorkbooks()), before)
	}
}

// A search result naming the open query does not run its edited text in
// place of the job's SQL: Run Again makes a query with the job's SQL.
func TestRunAgainRechecksAnOpenMatch(t *testing.T) {
	s, lib, qs := newLibraryShell(t, "SELECT 'job'")
	ref := bq.JobRef{Project: app.FakeProject, Location: "US", JobID: "job_open"}

	onMain(t, func() {
		s.Workspace.Edited("SELECT 'edited'", 0, 0)
		s.runFoundAgain(ref, "SELECT 'job'", store.FindResult{Found: true, Query: qs[0]}, nil)
	})

	want := filepath.Join(lib.Root, app.RunAgainWorkbookName(ref.JobID), "Untitled-1.sql")
	if got := openQuery(t, s); got != want {
		t.Errorf("open %q, want the new query %q", got, want)
	}
}
