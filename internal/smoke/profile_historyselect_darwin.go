//go:build darwin

package smoke

import (
	"fmt"
	"strings"
	"time"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/ui"
)

// historySelectJobs is how many jobs of the fake user the
// history-select phase adds: several pages of My jobs.
const historySelectJobs = 160

// historySelectPicks are the rows selected, as fractions of the loaded
// list: near the top to near the end.
var historySelectPicks = []float64{0.02, 0.25, 0.5, 0.75, 0.97}

// historySelectPhase selects jobs in History's My jobs, as clicks do,
// first with one page loaded, then after scrolling has loaded every page
// (bug 02: with 100+ jobs loaded, each click on a job stalls). Each
// selection shows the job in the inspector; the op is the longest
// main-thread stall from the selection until the job shows and settles.
func historySelectPhase(s *ui.Shell, ph *phaseRun) ([]time.Duration, string) {
	adder, ok := s.JobsBackend().(interface{ AddJob(*bigquery.Job) })
	if !ok {
		ph.fail("the jobs backend cannot add jobs")

		return nil, ""
	}

	for i := range historySelectJobs {
		j := jobDetailsJob(fmt.Sprintf("bqjob_r%016x_00000190_1", i), jobDetailsSQL(2<<10+i*40, true, false), 3+i%5)
		j.UserEmail = historySQLUser
		adder.AddJob(j)
	}

	onMain(func() {
		s.SelectTab(ui.TabHistory)
		s.History.SetScope(ui.HistoryScopeMine)
		s.History.Reload()
	})

	if !waitMain(loadTimeout, func() bool { return len(s.History.Rows()) > 0 && !s.History.Model.Loading() }) {
		ph.fail("History did not load")

		return nil, ""
	}

	var (
		ops   []time.Duration
		notes []string
	)

	measure := func(label string) {
		var n int

		onMain(func() { n = len(s.History.Rows()) })

		worst := time.Duration(0)

		for _, f := range historySelectPicks {
			row := min(n-1, int(f*float64(n)))
			stall := historySelectRow(s, ph, row)
			ops = append(ops, stall)
			worst = max(worst, stall)
			ph.timing(fmt.Sprintf("select_%s_row%d", label, row), stall)
		}

		ph.count("rows_"+label, int64(n))
		notes = append(notes, fmt.Sprintf("%s (%d rows) worst %v", label, n, worst.Round(time.Millisecond)))
	}

	measure("page1")

	// Scroll to the end until no page is left, as the user does.
	for range 20 {
		var more bool

		onMain(func() {
			tv := s.History.Table.View
			objc.Msg(tv, "scrollRowToVisible:", int64(len(s.History.Rows())-1))
			objc.Msg(s.Window, "displayIfNeeded")
			more = s.History.Model.HasMore()
		})

		if !more {
			break
		}

		waitMain(loadTimeout, func() bool { return !s.History.Model.Loading() })
		time.Sleep(100 * time.Millisecond)
	}

	measure("all")

	return ops, strings.Join(notes, "; ")
}

// historySelectRow scrolls to row, selects it and returns the longest
// main-thread stall until the inspector shows its job and settles.
func historySelectRow(s *ui.Shell, ph *phaseRun, row int) time.Duration {
	onMain(func() { objc.Msg(s.History.Table.View, "scrollRowToVisible:", int64(row)) })
	time.Sleep(jobDetailsSettle)

	lag := startLag()

	var id string

	onMain(func() {
		id = s.History.Rows()[row].Ref.JobID
		s.History.Table.SelectRows(row, row)
	})

	if !waitMain(loadTimeout, func() bool { return s.Inspector.Current().Name == id && s.Inspector.JobLoaded() }) {
		ph.fail("row %d: job %s did not show", row, id)
	}

	time.Sleep(jobDetailsSettle)
	onMain(func() {})

	return lag.finish().Max
}
