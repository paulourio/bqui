//go:build darwin

package smoke

import (
	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/ui"
)

// jobReclickScope is what one jobs list (History's My jobs or Runs) did
// on clicks of its selected row.
type jobReclickScope struct {
	Job          string // row 0's job ID
	OtherTitle   string // the inspector after showing the users table
	AgainTitle   string // after a click on row 0 again
	AgainDetails int64
	GenBefore    uint64 // the inspector's generation before a click on the shown job
	GenAfter     uint64
	ControlOther string // the inspector after showing the table again
	ControlTitle string // after a click on row 0 once deselected (the selection path)
	Err          string
}

type jobReclickResult struct {
	History, Runs jobReclickScope
}

// jobReclickFlow clicks the selected job again in History's My jobs and
// in Runs, as a user would, after the inspector showed a table. It
// restores the bottom tab, the History scope and the first responder.
func jobReclickFlow(s *ui.Shell) jobReclickResult {
	var (
		r     jobReclickResult
		focus objc.ID
		tab   int
		scope int
	)

	onMain(func() {
		focus = objc.Msg(s.Window, "firstResponder")
		tab, scope = s.Tabs().Selected(), s.History.Scope()
		s.SelectTab(ui.TabHistory)
	})

	defer onMain(func() {
		s.History.SetScope(scope)
		s.SelectTab(tab)
		objc.Msg(s.Window, "makeFirstResponder:", focus)
	})

	onMain(func() { s.History.SetScope(ui.HistoryScopeMine) })
	waitMain(loadTimeout, func() bool { return len(s.History.Rows()) > 0 && !s.History.Model.Loading() })

	r.History = reclickScope(s, s.History.Table, "job", func(i int) string {
		if rows := s.History.Rows(); i < len(rows) {
			return rows[i].Ref.JobID
		}

		return ""
	})

	// Earlier flows ran the open query, so it has runs.
	onMain(func() { s.History.SetScope(ui.HistoryScopeRuns) })
	waitMain(loadTimeout, func() bool { return len(s.Runs.Runs()) > 0 })

	r.Runs = reclickScope(s, s.Runs.Table, "started", func(i int) string {
		if runs := s.Runs.Runs(); i < len(runs) {
			return runs[i].JobID
		}

		return ""
	})

	return r
}

// reclickScope selects row 0, shows a table, clicks row 0 again, clicks
// it once more while the inspector shows its job; as the control, it
// shows the table again and clicks row 0 once deselected, which shows
// the job through the selection.
func reclickScope(s *ui.Shell, t *appkit.Table, col string, jobID func(int) string) jobReclickScope {
	var r jobReclickScope

	title := func() string { return s.Inspector.Current().Name }
	other := app.ObjectInfo{Kind: app.KindTable, Project: app.FakeProject, Dataset: "analytics", Name: "users"}

	onMain(func() { r.Job = jobID(0) })

	if r.Job == "" {
		r.Err = "no job listed"

		return r
	}

	shows := func(id string) func() bool {
		return func() bool { return title() == id && s.Inspector.JobLoaded() }
	}

	onMain(func() { t.SelectRows(0, 0) })

	if !waitMain(loadTimeout, shows(r.Job)) {
		r.Err = "selecting row 0 did not show its job"

		return r
	}

	onMain(func() { s.Inspector.Show(other) })
	waitMain(loadTimeout, func() bool { return title() == other.Name })
	onMain(func() { r.OtherTitle = title() })

	onMain(func() { appkit.ClickRow(t, 0, col, 1, 0) })
	waitMain(loadTimeout, shows(r.Job))
	onMain(func() { r.AgainTitle, r.AgainDetails = title(), s.Inspector.DetailRows() })

	onMain(func() {
		r.GenBefore = s.Inspector.Generation()
		appkit.ClickRow(t, 0, col, 1, 0)
	})
	pumpMainLoop() // the re-click runs on a later turn
	onMain(func() { r.GenAfter = s.Inspector.Generation() })

	onMain(func() { s.Inspector.Show(other) })
	waitMain(loadTimeout, func() bool { return title() == other.Name })
	onMain(func() {
		r.ControlOther = title()
		objc.Msg(t.View, "deselectAll:", objc.Nil)
		appkit.ClickRow(t, 0, col, 1, 0)
	})
	waitMain(loadTimeout, shows(r.Job))
	onMain(func() { r.ControlTitle = title() })

	return r
}

func jobReclickChecks(rep *Report, r jobReclickResult) {
	for _, sc := range []struct {
		name string
		r    jobReclickScope
	}{{"history", r.History}, {"runs", r.Runs}} {
		if sc.r.Err != "" {
			rep.check(sc.name+"-reclick-inspects", false, "%s", sc.r.Err)

			continue
		}

		rep.check(sc.name+"-reclick-inspects", sc.r.OtherTitle == "users" && sc.r.AgainTitle == sc.r.Job && sc.r.AgainDetails > 3,
			"other: %q; again: %q with %d detail rows, want %q", sc.r.OtherTitle, sc.r.AgainTitle, sc.r.AgainDetails, sc.r.Job)
		rep.check(sc.name+"-reclick-shown-noop", sc.r.GenBefore != 0 && sc.r.GenAfter == sc.r.GenBefore,
			"generation %d → %d on a click on the shown job", sc.r.GenBefore, sc.r.GenAfter)
		rep.check(sc.name+"-reclick-control", sc.r.ControlOther == "users" && sc.r.ControlTitle == sc.r.Job,
			"other: %q; click on the deselected row: %q, want %q", sc.r.ControlOther, sc.r.ControlTitle, sc.r.Job)
	}
}
