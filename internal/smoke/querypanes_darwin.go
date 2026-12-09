//go:build darwin

package smoke

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/ui"
)

// queryPanesResult captures the bottom panes following the open query: A
// runs and leaves JSON selected, B (never run) opens empty on Lineage, A
// comes back with its run and tab, and, once nothing is parked (as after
// a relaunch), A loads its fresh last run by itself on Results. A run of
// B's recorded 13 hours ago is only offered, and Show Results loads it.
type queryPanesResult struct {
	BEmpty, BOnLineage, BNoOffer bool
	ARestored, AOnJSON           bool
	AutoRows                     int64 // rows A's past run showed with no click
	AutoOnResults, AutoNoOffer   bool
	AutoJob                      bool   // that run reads A's job, not a new query
	Offer                        string // the past-run link's title
	OfferRows                    int64  // rows of the run Show Results opened
	Err                          string
}

func queryPanesFlow(s *ui.Shell) queryPanesResult {
	var (
		r      queryPanesResult
		pathA  string
		pathB  string
		runA   *app.Run
		failed = func(format string, args ...any) queryPanesResult {
			r.Err = fmt.Sprintf(format, args...)

			return r
		}
	)

	onMain(func() {
		s.NewWorkbook()

		a, ok := s.Workspace.CurrentQuery()
		if !ok {
			return
		}

		s.NewQueryIn(a.Workbook)

		b, _ := s.Workspace.CurrentQuery()
		pathA, pathB = a.Path, b.Path
		s.OpenLibraryQuery(pathA)
	})

	if pathA == "" || pathB == "" || pathA == pathB {
		return failed("could not make two queries (%q, %q)", pathA, pathB)
	}

	runA = waitRun(s, func() { s.RunSQL("SELECT order_id FROM orders LIMIT 100") })
	if runA == nil {
		return failed("A's run did not start")
	}

	onMain(func() {
		s.SelectTab(ui.TabJSON)
		s.OpenLibraryQuery(pathB)
		r.BEmpty = s.Results.Current() == nil && !objc.Send[bool](s.Results.EmptyView(), "isHidden")
		r.BOnLineage = s.SelectedTab() == ui.TabLineage
	})

	// B never ran: no offer appears (give the lookup time to answer).
	waitMain(loadTimeout/4, func() bool { return !objc.Send[bool](s.Results.PastRunView(), "isHidden") })
	onMain(func() { r.BNoOffer = objc.Send[bool](s.Results.PastRunView(), "isHidden") })

	onMain(func() {
		s.OpenLibraryQuery(pathA)
		r.ARestored = s.Results.Current() == runA
		r.AOnJSON = s.SelectedTab() == ui.TabJSON

		// As after a relaunch: nothing parked, A's last run is recorded.
		s.OpenLibraryQuery(pathB)
		s.DropParkedRuns()
		s.OpenLibraryQuery(pathA)
	})

	// A's run is fresh and the current account's: it loads by itself.
	var auto *app.Run

	waitMain(loadTimeout, func() bool {
		auto = s.Results.Current()

		return auto != nil && !runGoingSnap(auto.Snapshot())
	})

	if auto == nil {
		return failed("A's fresh last run did not load by itself")
	}

	onMain(func() {
		snap := auto.Snapshot()
		r.AutoRows = gridRowsOf(snap)
		r.AutoOnResults = s.SelectedTab() == ui.TabResults
		r.AutoNoOffer = objc.Send[bool](s.Results.PastRunView(), "isHidden")
		want := runA.Snapshot().Job
		r.AutoJob = snap.Kind == app.RunKindJob && snap.Job != nil && want != nil && snap.Job.JobID == want.JobID
	})

	// B gets a run of A's job recorded 13 hours ago: too old to load by
	// itself, so B offers it.
	var idB string

	onMain(func() {
		s.OpenLibraryQuery(pathB)
		idB = s.Workspace.FileID()

		old := runA.Snapshot()
		old.Started = time.Now().Add(-13 * time.Hour)
		s.Workspace.Finished(old, "", idB)
	})

	if idB == "" {
		return failed("B has no file ID")
	}

	recorded := waitMain(loadTimeout, func() bool {
		runs, _, _ := s.Workspace.FileRuns(context.Background(), "")

		return len(runs) > 0
	})
	if !recorded {
		return failed("B's old run was not recorded")
	}

	onMain(func() {
		s.OpenLibraryQuery(pathA) // A's past run is parked: no lookup
		s.OpenLibraryQuery(pathB)
	})

	link := s.Results.PastRunView()
	if !waitMain(loadTimeout, func() bool { return !objc.Send[bool](link, "isHidden") }) {
		return failed("B's empty panes offered no past run")
	}

	var before *app.Run

	onMain(func() {
		r.Offer = objc.GoString(objc.Msg(link, "title"))
		before = s.Results.Current()
		objc.Msg(link, "performClick:", objc.Nil)
	})

	var opened *app.Run

	waitMain(loadTimeout, func() bool {
		opened = s.Results.Current()

		return opened != nil && opened != before && !runGoingSnap(opened.Snapshot())
	})

	if opened != nil {
		r.OfferRows = gridRowsOf(opened.Snapshot())
	}

	return r
}

func runGoingSnap(snap app.RunSnapshot) bool {
	return snap.State == app.RunRunning || snap.State == app.RunFetching
}

func gridRowsOf(snap app.RunSnapshot) int64 {
	if snap.Grid == nil {
		return 0
	}

	n, _, _ := snap.Grid.Size()

	return n
}

func queryPanesChecks(rep *Report, r queryPanesResult) {
	rep.check("query-panes-flow", r.Err == "", "%s", r.Err)
	rep.check("query-panes-new-empty", r.BEmpty && r.BOnLineage,
		"a never-run query shows empty panes on Lineage (empty %v, on Lineage %v)", r.BEmpty, r.BOnLineage)
	rep.check("query-panes-new-no-offer", r.BNoOffer, "a never-run query offers no past run")
	rep.check("query-panes-restored", r.ARestored && r.AOnJSON,
		"opening A again shows its run (%v) on its JSON tab (%v)", r.ARestored, r.AOnJSON)
	rep.check("query-panes-auto-open", r.AutoRows == 100 && r.AutoOnResults && r.AutoNoOffer && r.AutoJob,
		"A's fresh last run loads by itself: %d rows (want 100), on Results %v, link hidden %v, its job %v",
		r.AutoRows, r.AutoOnResults, r.AutoNoOffer, r.AutoJob)
	rep.check("query-panes-offer", strings.HasPrefix(r.Offer, "Last run ") && strings.HasSuffix(r.Offer, "100 rows — Show Results"),
		"B's empty panes offer its 13-hour-old run: %q", r.Offer)
	rep.check("query-panes-offer-opens", r.OfferRows == 100, "Show Results loaded %d rows, want 100", r.OfferRows)
}
