//go:build darwin

package smoke

import (
	"fmt"
	"strings"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/ui"
)

// queryPanesResult captures the bottom panes following the open query: A
// runs and leaves JSON selected, B (never run) opens empty on Results, A
// comes back with its run and tab, and, once nothing is parked (as after
// a relaunch), A's empty panes offer its last run, which Show Results
// loads again.
type queryPanesResult struct {
	BEmpty, BOnResults, BNoOffer bool
	ARestored, AOnJSON           bool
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
		r.BOnResults = s.Tabs().Selected() == ui.TabResults
	})

	// B never ran: no offer appears (give the lookup time to answer).
	waitMain(loadTimeout/4, func() bool { return !objc.Send[bool](s.Results.PastRunView(), "isHidden") })
	onMain(func() { r.BNoOffer = objc.Send[bool](s.Results.PastRunView(), "isHidden") })

	onMain(func() {
		s.OpenLibraryQuery(pathA)
		r.ARestored = s.Results.Current() == runA
		r.AOnJSON = s.Tabs().Selected() == ui.TabJSON

		// As after a relaunch: nothing parked, A's last run is recorded.
		s.OpenLibraryQuery(pathB)
		s.DropParkedRuns()
		s.OpenLibraryQuery(pathA)
	})

	link := s.Results.PastRunView()
	if !waitMain(loadTimeout, func() bool { return !objc.Send[bool](link, "isHidden") }) {
		return failed("A's empty panes offered no past run")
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
	rep.check("query-panes-new-empty", r.BEmpty && r.BOnResults,
		"a never-run query shows empty panes on Results (empty %v, on Results %v)", r.BEmpty, r.BOnResults)
	rep.check("query-panes-new-no-offer", r.BNoOffer, "a never-run query offers no past run")
	rep.check("query-panes-restored", r.ARestored && r.AOnJSON,
		"opening A again shows its run (%v) on its JSON tab (%v)", r.ARestored, r.AOnJSON)
	rep.check("query-panes-offer", strings.HasPrefix(r.Offer, "Last run ") && strings.HasSuffix(r.Offer, "100 rows — Show Results"),
		"A's empty panes offer its last run: %q", r.Offer)
	rep.check("query-panes-offer-opens", r.OfferRows == 100, "Show Results loaded %d rows, want 100", r.OfferRows)
}
