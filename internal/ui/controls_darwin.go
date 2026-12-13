//go:build darwin

package ui

import (
	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
)

// controlsNow derives the command states from the shown run.
func (s *Shell) controlsNow() app.Controls {
	in := app.ControlInputs{
		Exporting: s.exportCancel != nil, Deriving: s.Results.DerivePending(), SyntaxError: s.syntaxError,
	}
	if snap, ok := s.Results.Snapshot(); ok {
		in.Run = &snap
	}

	_, in.Draft = s.Workspace.Draft()
	in.Locked = s.lockShown.Locked

	c := app.ControlsFor(in)

	// A script whose statement shows still runs: Run waits for it, Stop
	// stops it.
	if s.pick != nil && s.pick.heldGoing() {
		c.Run, c.Stop = false, true
	}

	return c
}

// syncControls recomputes which commands are enabled (app.ControlsFor) and,
// when that changed, revalidates the toolbar. Menu items validate when they
// open. Call it after anything ControlsFor reads changes: the run shown in
// Results, an export starting or ending, the editor's syntax state, or the
// job document. Main thread only.
func (s *Shell) syncControls() {
	if s.Results == nil || s.Workspace == nil {
		return // still building the shell
	}

	c := s.controlsNow()
	if s.controlsSynced && c == s.controls {
		return
	}

	tabsChanged := !s.controlsSynced || c.JobPlan != s.controls.JobPlan || c.JobInfo != s.controls.JobInfo
	s.controls, s.controlsSynced = c, true

	if s.Inspector != nil {
		s.Inspector.syncRunAgain()
	}

	if c.Run && s.Bar != nil && s.keys.hint != "" {
		s.Bar.Retract(s.keys.hint) // the run it was about has ended
		s.keys.hint = ""
	}

	if s.Window != 0 {
		appkit.ValidateToolbar(s.Window)
	}

	if tabsChanged && s.tabs != nil {
		for _, i := range []int{TabPlan, TabGraph, TabJob} {
			if seg := segOf(s.tabOrder, i); seg >= 0 {
				s.tabs.SetEnabled(seg, s.tabEnabled(i))
			}
		}

		if !s.tabEnabled(s.SelectedTab()) {
			s.SelectTab(TabResults)
		}
	}
}

// tabEnabled reports whether bottom tab i has something to show: the job
// tabs need a job (see app.Controls).
func (s *Shell) tabEnabled(i int) bool {
	switch i {
	case TabPlan, TabGraph:
		return s.controls.JobPlan
	case TabJob:
		return s.controls.JobInfo
	case TabLineage:
		return s.lineageOn
	}

	return true
}

// Controls returns the cached command states (smoke checks).
func (s *Shell) Controls() app.Controls { return s.controls }

// BlockedRuns counts run requests ignored while a run was active (smoke
// checks).
func (s *Shell) BlockedRuns() int { return s.blockedRuns }

// runBlocked reports whether a run request must be ignored because a query
// is running, and says so in the status bar. Requests that do not go
// through a validated menu item (the editor's ⌘↩, context menus) check it.
func (s *Shell) runBlocked() bool {
	if s.syncControls(); s.controls.Run {
		return false
	}

	s.blockedRuns++
	s.keys.hint = s.runBlockedHint()
	s.status(s.keys.hint)

	return true
}

// onSyntax receives the editor's syntax state.
func (s *Shell) onSyntax(hasError bool) {
	s.syntaxError = hasError
	s.syncControls()

	if s.Workbooks != nil {
		s.Workbooks.reloadTables() // the syntax note; nothing is fetched
	}
}

func (s *Shell) runEnabled() bool    { return s.controls.Run }
func (s *Shell) stopEnabled() bool   { return s.controls.Stop }
func (s *Shell) formatEnabled() bool { return s.controls.Format }

// editEnabled enables commands that change the editor text (app.Controls
// Edit): off while the open file is locked.
func (s *Shell) editEnabled() bool { return s.controls.Edit }
