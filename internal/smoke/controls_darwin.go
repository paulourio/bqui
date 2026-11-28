//go:build darwin

package smoke

import (
	"strconv"
	"strings"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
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
		mOn, mFound := appkit.MenuItemEnabled(s.App, "Query", menuTitle)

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
	BlockedStatus                         string // the status line saying so
	SameRun                               bool   // and the run kept going
	StopStatus                            string
	SyntaxErrors                          int
	Err                                   string
}

// launchControls reads the command states before anything ran.
func launchControls(s *ui.Shell, r *controlsResult) {
	onMain(func() { r.Idle = commandStates(s) })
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
		r.BlockedStatus = s.Status()
		s.Stop()
	})

	if !waitMain(loadTimeout, func() bool { return strings.HasPrefix(s.Status(), "Cancelled") }) {
		blocked = "run not cancelled"
	}

	onMain(func() {
		r.StopStatus = s.Status()
		r.Stopped = commandStates(s)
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
	rep.check("controls-run-blocked-status", strings.Contains(r.BlockedStatus, "Stop it first"), "status %q", r.BlockedStatus)

	stopped := r.Stopped["stop"].is(false) && r.Stopped["run"].is(true) && strings.HasPrefix(r.StopStatus, "Cancelled")
	rep.check("controls-stop-stopped", stopped, "after Stop (%q): %+v %s", r.StopStatus, r.Stopped, r.Err)

	syntax := r.SyntaxErrors > 0 && r.Syntax["format"].is(false) && r.Fixed["format"].is(true) && r.Err == ""
	rep.check("controls-format-syntax", syntax, "%d syntax errors: %+v; fixed: %+v %s",
		r.SyntaxErrors, r.Syntax["format"], r.Fixed["format"], r.Err)
}
