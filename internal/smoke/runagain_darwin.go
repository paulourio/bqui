package smoke

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/store"
	"github.com/paulourio/bqui/internal/ui"
)

// Run Again fixtures: the open query's text has blank lines around the
// SQL, which Run trims, so the job's SQL matches it only after trimming.
const (
	runAgainOpenText  = "\nSELECT 'again_open' AS a\n\n"
	runAgainLibText   = "SELECT 'again_lib' AS b"
	runAgainOtherText = "SELECT 'again_other' AS c"
	runAgainSeedJob   = "job_seed_007"
	runAgainWorkbook  = "smoke run again"
)

// runAgainCase is what one press of the inspector's Run Again did.
type runAgainCase struct {
	Ran        bool   // a new run started and finished
	Open       string // the open query afterwards ("workbook/name")
	Runs       int    // the open query's runs afterwards
	Workbooks  int    // workbooks afterwards
	SQL        string // the new run's SQL
	Title      string
	Body       string // the open query file's SQL
	Status     string
	WantOpen   string
	WantRuns   int
	WbsBefore  int
	WantSQL    string
	ButtonTip  string
	ButtonOn   bool
	ButtonTint string
}

type runAgainResult struct {
	OpenCase, Library, New, Reuse runAgainCase
	// Blocked: while a query runs.
	BlockedOn                 bool
	BlockedTint, BlockedTip   string
	BlockedBy                 int
	BlockedSameRun, Cancelled bool
	Header                    []string
	Hover                     string
	AXButton                  bool     // VoiceOver names the button "Run Again"
	AXScopes                  []string // History's scope names as VoiceOver reads them
	Err                       string
}

// runAgainFlow presses the inspector's Run Again for jobs whose SQL is in
// the open query, in another library query, and in no query (twice), then
// checks the guard while a query runs. It reopens the query that was open
// before.
func runAgainFlow(s *ui.Shell) runAgainResult {
	var (
		r    runAgainResult
		orig string
	)

	onMain(func() { orig = s.Workspace.Tab().File })
	defer onMain(func() {
		if orig != "" {
			s.OpenLibraryQuery(orig)
		}
	})

	lib := s.Workspace.Library()
	if lib == nil {
		r.Err = "no library"

		return r
	}

	wb, err := lib.CreateWorkbook(runAgainWorkbook, time.Now())
	if err != nil {
		r.Err = err.Error()

		return r
	}

	queries := make([]store.Query, 3)
	for i, text := range []string{runAgainOpenText, runAgainLibText, runAgainOtherText} {
		if queries[i], err = lib.CreateQuery(wb.Name, text); err != nil {
			r.Err = err.Error()

			return r
		}
	}

	openQ, libQ, otherQ := queries[0], queries[1], queries[2]
	wbs := func() int { return len(lib.MustWorkbooks()) }

	// 1. The open query matches (after trimming).
	openJob, ok := runInQuery(s, openQ.Path)
	if !ok {
		r.Err = "first run of the open query failed"

		return r
	}

	r.OpenCase = pressRunAgain(s, openJob, runAgainCase{
		WantOpen: wb.Name + "/" + openQ.Name, WantRuns: 2, WbsBefore: wbs(), WantSQL: strings.TrimSpace(runAgainOpenText),
	})

	// 2. Another library query matches: it is opened and run.
	libJob, ok := runInQuery(s, libQ.Path)
	if !ok {
		r.Err = "first run of the library query failed"

		return r
	}

	onMain(func() { s.OpenLibraryQuery(otherQ.Path) })

	r.Library = pressRunAgain(s, libJob, runAgainCase{
		WantOpen: wb.Name + "/" + libQ.Name, WantRuns: 2, WbsBefore: wbs(), WantSQL: runAgainLibText,
	})

	// 3. No query matches: a new workbook holds the job's SQL; pressing
	// again finds and reuses it.
	seed := bq.JobRef{Project: app.FakeProject, Location: "US", JobID: runAgainSeedJob}
	newWb := app.RunAgainWorkbookName(runAgainSeedJob)
	r.New = pressRunAgain(s, seed, runAgainCase{WantOpen: newWb + "/Untitled-1", WantRuns: 1, WbsBefore: wbs()})
	// From another query, so the library search finds the new one.
	onMain(func() { s.OpenLibraryQuery(otherQ.Path) })

	r.Reuse = pressRunAgain(s, seed, runAgainCase{WantOpen: newWb + "/Untitled-1", WantRuns: 2, WbsBefore: wbs()})

	// The header with Run Again shown and enabled.
	onMain(func() {
		r.Header = headerProblems(s, "job")
		r.Hover = hoverProblem([]objc.ID{s.Inspector.RunAgainButton()})
		r.AXButton = appkit.AXTree(s.Inspector.View).Find(func(n *appkit.AXNode) bool {
			return n.Role == "AXButton" && (n.Label == runAgainButton || n.Title == runAgainButton)
		}) != nil
		r.AXScopes = historyScopeNames(s)
	})

	runAgainBlocked(s, seed, &r)

	return r
}

const runAgainButton = "Run Again"

// historyScopeNames returns the names VoiceOver reads for History's scope
// segments (the tab is shown while it reads them).
func historyScopeNames(s *ui.Shell) []string {
	tab := s.Tabs().Selected()
	defer s.SelectTab(tab)

	s.SelectTab(ui.TabHistory)

	var (
		names []string
		walk  func(n *appkit.AXNode)
	)

	walk = func(n *appkit.AXNode) {
		if n.Subrole == "AXSegment" {
			names = append(names, n.Label+n.Title)
		}

		for _, c := range n.Children {
			walk(c)
		}
	}

	walk(appkit.AXTree(s.History.View))

	return names
}

// runInQuery opens a library query, runs its text and returns the job.
func runInQuery(s *ui.Shell, path string) (bq.JobRef, bool) {
	onMain(func() { s.OpenLibraryQuery(path) })

	run := waitRun(s, func() { s.RunSQL(s.Workspace.Tab().SQL) })
	if run == nil || run.Snapshot().Job == nil {
		return bq.JobRef{}, false
	}

	if !waitRuns(s, 1) {
		return bq.JobRef{}, false
	}

	return *run.Snapshot().Job, true
}

// waitRuns waits until the open query has n runs recorded (read off the
// main thread).
func waitRuns(s *ui.Shell, n int) bool {
	for deadline := time.Now().Add(loadTimeout); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if openRuns(s) >= n {
			return true
		}
	}

	return false
}

func openRuns(s *ui.Shell) int {
	ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
	defer cancel()

	runs, _, _ := s.Workspace.FileRuns(ctx, "")

	return len(runs)
}

// pressRunAgain shows ref in the inspector, clicks Run Again once it is
// enabled and records what happened.
func pressRunAgain(s *ui.Shell, ref bq.JobRef, c runAgainCase) runAgainCase {
	var before *app.Run

	onMain(func() { s.Inspector.ShowJob(ref) })
	waitMain(loadTimeout, func() bool {
		return objc.Send[bool](s.Inspector.RunAgainButton(), "isEnabled")
	})
	onMain(func() {
		b := s.Inspector.RunAgainButton()
		c.ButtonOn, c.ButtonTint = objc.Send[bool](b, "isEnabled"), appkit.IconTint(b)
		c.ButtonTip = objc.GoString(objc.Msg(b, "toolTip"))
		before = s.Results.Current()
		objc.Msg(b, "performClick:", objc.Nil)
	})

	var run *app.Run

	waitMain(loadTimeout, func() bool {
		run = s.Results.Current()

		return run != nil && run != before
	})

	if run != nil && run != before {
		select {
		case <-run.Done():
			c.Ran = true
		case <-time.After(loadTimeout):
		}
	}

	if c.Ran {
		waitRuns(s, c.WantRuns)
	}

	c.Runs = openRuns(s)
	c.Workbooks = len(s.Workspace.Library().MustWorkbooks())

	onMain(func() {
		if run != nil {
			c.SQL = run.Snapshot().SQL
		}

		if q, ok := s.Workspace.CurrentQuery(); ok {
			c.Open = q.Workbook + "/" + q.Name
		}

		c.Title, c.Status = s.Workspace.Title(), s.Status()
	})

	if q, ok := s.Workspace.CurrentQuery(); ok {
		_, c.Body, _ = store.ReadQuery(q.Path)
	}

	return c
}

// runAgainBlocked checks that Run Again is disabled and ignored while a
// query runs.
func runAgainBlocked(s *ui.Shell, ref bq.JobRef, r *runAgainResult) {
	var (
		run    *app.Run
		before int
	)

	// Runs.RunAgain needs a listed run to act on.
	waitMain(loadTimeout, func() bool { return len(s.Runs.Runs()) > 0 })
	onMain(func() {
		s.RunSQL("SELECT order_id FROM orders LIMIT 10")
		run = s.Results.Current()

		before = s.BlockedRuns()
		s.RunJobAgain(ref, "SELECT 1")
		s.Runs.RunAgain(0)
		r.BlockedBy = s.BlockedRuns() - before
		r.BlockedSameRun = s.Results.Current() == run

		b := s.Inspector.RunAgainButton()
		r.BlockedOn, r.BlockedTint = objc.Send[bool](b, "isEnabled"), appkit.IconTint(b)
		r.BlockedTip = objc.GoString(objc.Msg(b, "toolTip"))
		s.Stop()
	})

	r.Cancelled = waitMain(loadTimeout, func() bool { return strings.HasPrefix(s.Status(), "Cancelled") })
}

func runAgainChecks(rep *Report, r runAgainResult) {
	caseOK := func(c runAgainCase, workbooksAdded int) bool {
		return c.Ran && c.ButtonOn && c.ButtonTip == "Run Again" && c.ButtonTint == "rest" &&
			c.Open == c.WantOpen && c.Runs == c.WantRuns && c.Workbooks == c.WbsBefore+workbooksAdded &&
			(c.WantSQL == "" || c.SQL == c.WantSQL)
	}
	detail := func(c runAgainCase) string {
		return fmt.Sprintf("ran %v (SQL %q); open %q (want %q), %d runs (want %d), %d workbooks (before %d); button %v %q %s; status %q %s",
			c.Ran, c.SQL, c.Open, c.WantOpen, c.Runs, c.WantRuns, c.Workbooks, c.WbsBefore, c.ButtonOn, c.ButtonTip, c.ButtonTint, c.Status, r.Err)
	}

	rep.check("run-again-open", r.Err == "" && caseOK(r.OpenCase, 0), "%s", detail(r.OpenCase))
	rep.check("run-again-library", r.Err == "" && caseOK(r.Library, 0), "%s", detail(r.Library))

	seedSQL := strings.TrimSpace(r.New.Body)
	rep.check("run-again-new", r.Err == "" && caseOK(r.New, 1) && strings.HasPrefix(seedSQL, "SELECT user_id") &&
		r.New.SQL == seedSQL && r.New.Title == app.RunAgainWorkbookName(runAgainSeedJob)+" / Untitled-1",
		"%s; title %q; body %q", detail(r.New), r.New.Title, r.New.Body)
	rep.check("run-again-reuse", r.Err == "" && caseOK(r.Reuse, 0), "%s", detail(r.Reuse))
	rep.check("run-again-blocked", !r.BlockedOn && r.BlockedTint == "disabled" && strings.Contains(r.BlockedTip, "running") &&
		r.BlockedBy == 2 && r.BlockedSameRun && r.Cancelled,
		"button enabled %v, tint %s, tip %q; blocked %d of 2, same run %v, cancelled %v",
		r.BlockedOn, r.BlockedTint, r.BlockedTip, r.BlockedBy, r.BlockedSameRun, r.Cancelled)
	rep.check("run-again-header", len(r.Header) == 0 && r.Hover == "", "%s %s", strings.Join(r.Header, "; "), r.Hover)
	rep.check("run-again-accessibility", r.AXButton && len(r.AXScopes) == 3 && strings.HasPrefix(r.AXScopes[0], "Runs") &&
		r.AXScopes[1] == "My jobs" && r.AXScopes[2] == "Project jobs",
		"Run Again button named %v; History scopes %q", r.AXButton, r.AXScopes)
}
