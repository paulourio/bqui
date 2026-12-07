//go:build darwin

package smoke

import (
	"slices"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/ui"
)

// lateListings is how many child listings keep a cancelled statement
// RUNNING after its script ended (fake LateChildListings): under the
// tree's bound on unsettled listings, so the tree settles.
const lateListings = 3

// scriptStages are scriptDoc's statements' stage counts in the fake.
var scriptStages = []string{"2", "3", "4", "5"}

// scriptLiveResult captures listings shaped like BigQuery's (live checks
// of 2026-12-06).
type scriptLiveResult struct {
	precond

	Err string
	// Plans in the listing: stage cells filled without reading the
	// statements' jobs (control: a listing without plans reads them).
	PlanStages, NoPlanStages []string
	PlanGets, NoPlanGets     int
	// A statement still listed RUNNING after its script was cancelled.
	LateSymbols    []string
	SettledSymbols []string
}

// listingStages waits for the listing's stage cells to read want, and
// reads them.
func listingStages(s *ui.Shell, want []string) []string {
	n := len(want)
	l := s.Listing()
	stages := func() []string {
		var out []string
		for i := range n {
			out = append(out, l.Plan.CellText(i, "stages").Text)
		}

		return out
	}

	var out []string

	waitMain(loadTimeout, func() bool { // the check compares the cells it returns
		out = stages()

		return l.Shown() && l.Plan.Rows() == n && slices.Equal(out, want)
	})

	return out
}

// scriptLiveFlow runs scriptDoc with plans in the child listing (the
// default), then without, then cancels a script whose statement the
// listing reports RUNNING a few listings after the script ended.
func scriptLiveFlow(s *ui.Shell) scriptLiveResult {
	var r scriptLiveResult

	if Fake == nil {
		r.Err = "no fake backend"

		return r
	}

	defer Fake.SetScriptListing(false, 0)

	listing := func(withoutPlans bool) ([]string, int) {
		Fake.SetScriptListing(withoutPlans, 0)

		before := Fake.ChildGets()
		run := runQuery(s, scriptDoc)
		if run == nil {
			return nil, 0
		}

		// The end pick opens statement 4: one read of its job.
		r.wait("scriptLiveFlow: s.JobList().Picked() == 3", func() bool { return s.JobList().Picked() == 3 })
		pickNode(s, -1)
		stages := listingStages(s, scriptStages)

		return stages, Fake.ChildGets() - before
	}

	onMain(func() { s.SelectTab(ui.TabPlan) })
	r.PlanStages, r.PlanGets = listing(false)
	r.NoPlanStages, r.NoPlanGets = listing(true)

	// Stop during the hold; the cancelled statement reads RUNNING in the
	// next listings, then cancelled.
	Fake.SetScriptListing(false, lateListings)
	Fake.ProgressHold = make(chan struct{})

	defer func() { Fake.ProgressHold = nil }()

	var run *app.Run

	onMain(func() {
		s.SelectTab(ui.TabResults)
		s.RunSQL(scriptDoc)
		run = s.Results.Current()
	})
	r.wait("scriptLiveFlow: len(s.JobList().Rows()) == 2", func() bool { return len(s.JobList().Rows()) == 2 })
	onMain(s.Stop)
	r.wait("scriptLiveFlow: run.Snapshot().State == app.RunCancelled", func() bool { return run.Snapshot().State == app.RunCancelled })
	onMain(func() { r.LateSymbols = treeSymbols(s) })
	r.wait("scriptLiveFlow: sy := treeSymbols(s); return len(sy) == 2 && sy[1] == \"slash.circle\"", func() bool { sy := treeSymbols(s); return len(sy) == 2 && sy[1] == "slash.circle" })
	onMain(func() { r.SettledSymbols = treeSymbols(s) })
	time.Sleep(settleDelay)

	return r
}

func scriptLiveChecks(rep *Report, r scriptLiveResult) {
	r.checkPreconditions(rep, "script-live")

	want := scriptStages
	rep.check("script-live-plans", r.Err == "" && slices.Equal(r.PlanStages, want) && r.PlanGets <= 1 &&
		slices.Equal(r.NoPlanStages, want) && r.NoPlanGets >= 3,
		"plans listed: stages %q with %d job reads; without plans: %q with %d reads %s",
		r.PlanStages, r.PlanGets, r.NoPlanStages, r.NoPlanGets, r.Err)
	rep.check("script-live-late", slices.Equal(r.SettledSymbols, []string{"slash.circle", "slash.circle"}),
		"cancelled with %d late listings: at the stop %q, then %q", lateListings, r.LateSymbols, r.SettledSymbols)
}
