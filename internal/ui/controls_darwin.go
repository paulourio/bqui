//go:build darwin

package ui

import (
	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
)

// syncControls recomputes which commands are enabled (app.ControlsFor) and,
// when that changed, revalidates the toolbar. Menu items validate when they
// open. Call it after anything ControlsFor reads changes: the run shown in
// Results, an export starting or ending, the editor's syntax state, or the
// job document. Main thread only.
func (s *Shell) syncControls() {
	if s.Results == nil || s.Workspace == nil {
		return // still building the shell
	}

	in := app.ControlInputs{Exporting: s.exportCancel != nil, SyntaxError: s.syntaxError}
	if snap, ok := s.Results.Snapshot(); ok {
		in.Run = &snap
	}

	_, in.JobDoc = s.Workspace.JobDoc()

	c := app.ControlsFor(in)
	if s.controlsSynced && c == s.controls {
		return
	}

	s.controls, s.controlsSynced = c, true

	if s.Window != 0 {
		appkit.ValidateToolbar(s.Window)
	}
}

// Controls returns the cached command states (smoke checks).
func (s *Shell) Controls() app.Controls { return s.controls }

// BlockedRuns counts run requests ignored while a run was active (smoke
// checks).
func (s *Shell) BlockedRuns() int { return s.blockedRuns }

// runBlocked reports whether a run request must be ignored because a query
// is running, and says so in the status line. Requests that do not go
// through a validated menu item (the editor's ⌘↩, context menus) check it.
func (s *Shell) runBlocked() bool {
	if s.syncControls(); s.controls.Run {
		return false
	}

	s.blockedRuns++
	s.Results.Hint(runBlockedHint)

	return true
}

// onSyntax receives the editor's syntax state.
func (s *Shell) onSyntax(hasError bool) {
	s.syntaxError = hasError
	s.syncControls()
}

func (s *Shell) runEnabled() bool    { return s.controls.Run }
func (s *Shell) stopEnabled() bool   { return s.controls.Stop }
func (s *Shell) formatEnabled() bool { return s.controls.Format }
