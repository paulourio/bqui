//go:build darwin

package smoke

import (
	"slices"
	"strconv"
	"strings"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/ui"
)

// commandState is one command's enabled state in the toolbar and in the
// Query menu ("-" when the item is missing).
type commandState struct{ Toolbar, Menu string }

func (c commandState) is(on bool) bool {
	want := strconv.FormatBool(on)

	return c.Toolbar == want && c.Menu == want
}

func enabledText(on, found bool) string {
	if !found {
		return "-"
	}

	return strconv.FormatBool(on)
}

// commandStates reads Run, Run Statement at Cursor, Stop and Format (main
// thread). Run Statement at Cursor has no toolbar button; it reports the
// Run button's state there.
func commandStates(s *ui.Shell) map[string]commandState {
	read := func(toolbarID, menuTitle string) commandState {
		tOn, tFound := appkit.ToolbarItemEnabled(s.Window, toolbarID)
		mOn, mFound := appkit.MenuItemEnabled(s.NSApp, "Query", menuTitle)

		return commandState{Toolbar: enabledText(tOn, tFound), Menu: enabledText(mOn, mFound)}
	}

	return map[string]commandState{
		"run":    read("run", "Run"),
		"cursor": read("run", "Run Statement at Cursor"),
		"stop":   read("stop", "Stop"),
		"format": read("format", "Format"),
	}
}

// controlsResult captures the command states around a run and a syntax
// error.
type controlsResult struct {
	Idle, Running, Stopped, Syntax, Fixed map[string]commandState
	Blocked                               bool   // ⌘↩ during the run was ignored
	BlockedStatus                         string // the status bar saying so
	BlockedRunStatus                      string // the results status meanwhile
	BlockedAfterStop                      string // the status bar once the run was cancelled
	// Reopening results is not a query: Run stays enabled while it loads.
	Reopening    map[string]commandState
	SameRun      bool // and the run kept going
	StopStatus   string
	SyntaxErrors int
	Err          string

	// Job tabs (Execution details, Execution graph, Job information)
	// enabled at launch, after the cancelled query, after a run that ended
	// without a job, after reopening a job without a query plan and after
	// a finished query; the tab selected after the jobless and planless
	// runs; the stages the cancelled query reported.
	IdleTabs, CancelledTabs, JoblessTabs, PlanlessTabs, JobTabs []bool
	JoblessSelected, PlanlessSelected, CancelledStages          int
	GraphBefore                                                 bool // the graph tab was shown before the planless job
}

// jobTabsEnabled reads the job tabs' enabled state (main thread).
func jobTabsEnabled(s *ui.Shell) []bool {
	return []bool{s.Tabs().Enabled(ui.TabPlan), s.Tabs().Enabled(ui.TabGraph), s.Tabs().Enabled(ui.TabJob)}
}

func all(v []bool, want bool) bool {
	for _, b := range v {
		if b != want {
			return false
		}
	}

	return len(v) > 0
}

// launchControls reads the command states before anything ran.
func launchControls(s *ui.Shell, r *controlsResult) {
	onMain(func() {
		r.Idle = commandStates(s)
		r.IdleTabs = jobTabsEnabled(s)
	})
}

// controlsFlow checks that Run is disabled and Stop enabled while a query
// runs, and Format disabled while the editor shows a syntax error.
func controlsFlow(s *ui.Shell, r *controlsResult) {
	var (
		orig, blocked string
		run           *app.Run
		before        int
	)

	onMain(func() {
		orig = s.Workspace.Tab().SQL
		s.RunSQL("SELECT order_id FROM orders LIMIT 10")
		run = s.Results.Current()
		r.Running = commandStates(s)
		before = s.BlockedRuns()
		// The editor's own ⌘↩ binding bypasses the menu.
		s.Editor.RequestRun(false)
	})

	r.Blocked = waitMain(loadTimeout, func() bool { return s.BlockedRuns() > before })
	onMain(func() {
		r.SameRun = s.Results.Current() == run
		r.BlockedStatus = s.Message().Text
		r.BlockedRunStatus = s.Status()
		s.Stop()
	})

	if !waitMain(loadTimeout, func() bool { return strings.HasPrefix(s.Status(), "Cancelled") }) {
		blocked = "run not cancelled"
	}

	onMain(func() {
		r.StopStatus = s.Status()
		r.BlockedAfterStop = s.Message().Text
		r.Stopped = commandStates(s)
		r.CancelledTabs = jobTabsEnabled(s)
		r.CancelledStages = run.Snapshot().Stages
		s.SelectTab(ui.TabPlan)
	})

	// Reopening a missing job's results ends without a job: the job tabs
	// turn off and Results is shown. (The fake backend previews tables
	// with a LIMIT query, which has a job; live previews read through the
	// Storage API without one. app.TestControlsFor covers previews.)
	waitRun(s, func() {
		s.ShowRun(s.Runner.OpenJob(bq.JobRef{Project: app.FakeProject, JobID: "smoke_missing_job"}))
		r.Reopening = commandStates(s)
	})
	onMain(func() {
		r.JoblessTabs = jobTabsEnabled(s)
		r.JoblessSelected = s.Tabs().Selected()
	})
	// A finished job without a query plan (a cache hit; the fake backend's
	// seeded history jobs have none) keeps Job information only.
	waitRun(s, func() { s.RunSQL("SELECT order_id FROM orders LIMIT 10") })
	onMain(func() {
		s.SelectTab(ui.TabGraph)
		r.GraphBefore = s.Tabs().Selected() == ui.TabGraph
	})
	waitRun(s, func() {
		s.ShowRun(s.Runner.OpenJob(bq.JobRef{Project: app.FakeProject, JobID: "job_seed_001", Location: "US"}))
	})
	onMain(func() {
		r.PlanlessTabs = jobTabsEnabled(s)
		r.PlanlessSelected = s.Tabs().Selected()
	})
	// Later checks and screenshots expect a job in the job tabs.
	waitRun(s, func() { s.RunSQL("SELECT order_id FROM orders LIMIT 10") })
	onMain(func() {
		r.JobTabs = jobTabsEnabled(s)
		s.Editor.SetText(sqlErrorsBad)
	})

	if !waitMain(loadTimeout, func() bool { return s.Editor.SyntaxErrors() > 0 }) {
		blocked += "; no syntax error reported"
	}

	onMain(func() {
		r.SyntaxErrors = s.Editor.SyntaxErrors()
		r.Syntax = commandStates(s)
		s.Editor.SetText(sqlErrorsGood)
	})

	if !waitMain(loadTimeout, func() bool { return s.Editor.SyntaxErrors() == 0 && s.Controls().Format }) {
		blocked += "; syntax error not cleared"
	}

	onMain(func() {
		r.Fixed = commandStates(s)
		s.Editor.SetText(orig)
	})

	r.Err = strings.TrimPrefix(blocked, "; ")
}

func controlsChecks(rep *Report, r controlsResult) {
	idle := r.Idle["stop"].is(false) && r.Idle["run"].is(true) && r.Idle["cursor"].is(true)
	rep.check("controls-stop-idle", idle, "at launch: %+v", r.Idle)

	running := r.Running["stop"].is(true) && r.Running["run"].is(false) && r.Running["cursor"].is(false) &&
		r.Blocked && r.SameRun
	rep.check("controls-stop-running", running, "while running: %+v; ⌘↩ ignored %v, same run %v",
		r.Running, r.Blocked, r.SameRun)
	rep.check("controls-run-blocked-status",
		strings.Contains(r.BlockedStatus, "Stop it first") && !strings.Contains(r.BlockedRunStatus, "Stop it first") &&
			!strings.Contains(r.BlockedAfterStop, "Stop it first"),
		"status bar %q, run status %q; status bar once cancelled %q", r.BlockedStatus, r.BlockedRunStatus, r.BlockedAfterStop)
	rep.check("controls-run-reopening", r.Reopening["run"].is(true) && r.Reopening["stop"].is(true),
		"while reopened results load: %+v", r.Reopening)

	stopped := r.Stopped["stop"].is(false) && r.Stopped["run"].is(true) && strings.HasPrefix(r.StopStatus, "Cancelled")
	rep.check("controls-stop-stopped", stopped, "after Stop (%q): %+v %s", r.StopStatus, r.Stopped, r.Err)

	syntax := r.SyntaxErrors > 0 && r.Syntax["format"].is(false) && r.Fixed["format"].is(true) && r.Err == ""
	rep.check("controls-format-syntax", syntax, "%d syntax errors: %+v; fixed: %+v %s",
		r.SyntaxErrors, r.Syntax["format"], r.Fixed["format"], r.Err)

	rep.check("bottom-tabs-no-job", all(r.IdleTabs, false), "job tabs enabled at launch: %v", r.IdleTabs)
	cancelled := []bool{r.CancelledStages > 0, r.CancelledStages > 0, true}
	rep.check("bottom-tabs-jobless", slices.Equal(r.CancelledTabs, cancelled) && all(r.JoblessTabs, false) && r.JoblessSelected == ui.TabResults,
		"enabled after a cancelled query with %d stages %v, after a run without a job %v (selected tab %d)",
		r.CancelledStages, r.CancelledTabs, r.JoblessTabs, r.JoblessSelected)
	rep.check("bottom-tabs-no-plan", slices.Equal(r.PlanlessTabs, []bool{false, false, true}) && r.GraphBefore && r.PlanlessSelected == ui.TabResults,
		"after reopening a job without a query plan, from the graph tab (shown: %v): enabled %v, selected tab %d",
		r.GraphBefore, r.PlanlessTabs, r.PlanlessSelected)
	rep.check("bottom-tabs-job", all(r.JobTabs, true), "job tabs enabled after a query: %v", r.JobTabs)
}
