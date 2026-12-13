//go:build darwin

package ui

import (
	"context"
	"log/slog"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/objc"
)

// editorRun is the run the editor asked for (at most one: Results.Show
// cancels the previous run). It places a failed run's error in the
// document and marks the SQL it ran in the page.
type editorRun struct {
	id      int
	shownID int           // promoted derived run ID currently displayed (0: id itself)
	doc     string        // Workspace.DocKey() at start
	sql     string        // what was sent (dropped once the error is placed)
	origin  app.RunOrigin // where sql starts in the document
	text    string        // the document the run was taken from, for its directives (dropped once the run starts)
	texts   []string      // its texts a sort edit may meet: sql, then its edits' results (sortedit_darwin.go)
	// steps are the edits that made each of texts from sql (a script's
	// statements are found in them through these).
	steps      map[string]app.EditSteps
	indent     string // the blanks before sql on its first line
	placed     bool   // origin is known to be right
	defProject string
	defDataset string
	err        *app.RunError // computed once, on failure
	finished   bool
	cleared    bool // the page dropped the mark (an edit touched the run's lines)
}

func (m *editorRun) ownsRun(id int) bool {
	return m != nil && (m.id == id || (m.shownID != 0 && m.shownID == id))
}

// runFromEditor runs what the editor resolved (selection, statement at the
// cursor, or whole script) and marks it in the page.
func (s *Shell) runFromEditor(req RunRequest) {
	if req.Doc != "" && req.Doc != s.Workspace.DocKey() {
		return
	}

	mark := &editorRun{doc: s.Workspace.DocKey(), origin: req.Origin, placed: req.Placed, text: req.Text}

	run := s.startRun(req.SQL, mark, s.Workspace.DocPath())
	if run == nil {
		return
	}

	mark.indent = lineIndent(req.Text, mark.origin)

	// The document text the run was requested from becomes a snapshot if
	// the run succeeds. It is keyed by the requesting document: if another
	// query opened while the statement was resolved, NoteRunText drops it.
	s.Workspace.NoteRunText(run.Snapshot().ID, req.Doc, req.Text)

	if !mark.placed {
		return
	}

	s.Editor.StartRunMark(mark.id, req.Version, req.Range, req.Highlight)
}

// startRun runs sql in the billing project and shows its results; mark,
// if set, becomes the editor run. The configuration and workbook label
// are those of the query file at path (applyConfigOf). It returns nil
// when nothing ran.
func (s *Shell) startRun(sql string, mark *editorRun, path string) *app.Run {
	openDoc := mark != nil || path == "" || path == s.Workspace.DocPath()

	return s.startRunFor(sql, mark, path, openDoc)
}

func (s *Shell) startRunFor(sql string, mark *editorRun, path string, openDoc bool) *app.Run {
	var origin app.RunOrigin
	if mark != nil {
		origin = mark.origin
	}

	sql, origin = app.TrimRun(sql, origin)
	if sql == "" {
		s.status("Nothing to run.")

		return nil
	}

	if s.settings.BillingProject == "" {
		s.status("Choose a billing project in the status bar first.")

		return nil
	}

	if s.tooManyRunning() {
		return nil
	}

	// Always create a job (like the console): without one BigQuery returns
	// no query plan, and the run has no job ID for history.
	req := bq.QueryRequest{SQL: sql, Project: s.settings.BillingProject, MaxInlineRows: firstPageRows, RequireJob: true}
	app.ApplyPreferences(s.settings.Prefs, &req)

	var scope app.ConfigScope
	if mark != nil {
		scope = app.ConfigScope{Doc: mark.text, Origin: origin}
		mark.text = ""
	}

	if err := s.applyConfigOf(&req, path, scope); err != nil {
		s.problem(configProblem(err))

		return nil
	}

	// Running a draft from the editor makes it a query first, so the run
	// is recorded under its file.
	if mark != nil && !s.keepDraft("") {
		return nil
	}

	var fileID string
	if openDoc {
		s.Workspace.Prepare(&req)
		fileID = s.Workspace.FileID()
	} else if path != "" {
		ctx, cancel := context.WithTimeout(context.Background(), runsTimeout)
		fileID = s.Workspace.FileIDForPath(ctx, path)
		cancel()

		if fileID != "" {
			s.Workspace.Sidecars().Bind(fileID, path)
		}
	}

	run := s.Runner.Start(req)
	if openDoc {
		s.acknowledgeCostRun()
	}

	if fileID != "" {
		if s.runFiles == nil {
			s.runFiles = map[int]string{}
		}

		s.runFiles[run.Snapshot().ID] = fileID
	}

	s.queryStarted(run.Snapshot().ID, path)

	if mark != nil {
		s.clearEditorRun()

		mark.id, mark.sql, mark.origin, mark.defProject = run.Snapshot().ID, sql, origin, req.Project
		if d := req.DefaultDataset; d != nil {
			mark.defDataset = d.Project + "." + d.Dataset
		}

		s.editorRun = mark
	}

	kept := s.runFocus() // before showRun hides the grids that may hold it
	s.showRun(run)
	s.focusAfterRun(kept)
	s.noteResultsFile(run, fileID)

	return run
}

// runFocus returns the window's first responder when a run keeps the
// focus there: in the editor, or inside the shown Results, JSON or Chart
// tab. It returns Nil otherwise.
func (s *Shell) runFocus() objc.ID {
	fr := objc.Msg(s.Window, "firstResponder")
	if fr == objc.Nil || !objc.Send[bool](fr, "isKindOfClass:", objc.Cls("NSView")) ||
		objc.Send[bool](fr, "isHiddenOrHasHiddenAncestor") {
		return objc.Nil
	}

	for _, v := range []objc.ID{s.Editor.Web.View, s.tabDeck.views[TabResults], s.tabDeck.views[TabJSON], s.tabDeck.views[TabChart]} {
		if objc.Send[bool](fr, "isDescendantOf:", v) {
			return fr
		}
	}

	return objc.Nil
}

// focusAfterRun shows the run in the bottom tab it belongs in and gives
// the keyboard focus back to kept (runFocus before the run was shown).
// The Results, JSON and Chart tabs stay regardless of kept; any other tab
// gives way to Results. When kept is Nil the focus goes to the Results or
// JSON grid on those tabs, and stays unchanged on Chart (its canvas does
// not accept first responder). A new run hides the Results and JSON grids
// until rows arrive, and AppKit then moves the focus they held to the next
// key view, so kept is given it again even when it was there before. On
// macOS 27 a hidden grid keeps the focus and shows the rows when they
// come. macOS 26 moves the focus off the hidden grid at once, to the next
// key view (a status bar button when keyboard navigation is on), so the
// grid is held and restoreHeldFocus gives the focus back once it shows.
func (s *Shell) focusAfterRun(kept objc.ID) {
	tab := s.SelectedTab()
	if tab != TabResults && tab != TabJSON && tab != TabChart {
		s.SelectTab(TabResults)
		tab = TabResults
	}

	if kept == objc.Nil {
		switch tab {
		case TabResults:
			kept = s.Results.Table.View
		case TabJSON:
			kept = s.JSON.Table.View
		case TabChart:
			s.holdFocus(objc.Nil)

			return
		}
	}

	defer s.holdFocus(kept)

	if objc.Msg(s.Window, "firstResponder") != kept {
		if s.Editor != nil && s.Editor.isViewOrDescendant(kept) {
			s.Editor.AllowFocus()
		}

		objc.Msg(s.Window, "makeFirstResponder:", kept)
	}
}

// holdFocus notes kept, the view focusAfterRun focused, when it is a
// hidden Results or JSON grid, for restoreHeldFocus. macOS 26 may have
// refused it the focus, so the hold does not depend on where the focus
// is. Any other view clears the hold.
func (s *Shell) holdFocus(kept objc.ID) {
	s.heldFocus, s.heldFocusRun = objc.Nil, nil

	if (kept == s.Results.Table.View || kept == s.JSON.Table.View) && objc.Send[bool](kept, "isHiddenOrHasHiddenAncestor") {
		s.heldFocus, s.heldFocusRun = kept, s.Results.Current()
	}
}

// restoreHeldFocus gives the held grid the focus back once r, the run that
// held it, shows the grid, if AppKit moved the focus meanwhile: to no view,
// the window or a button, where macOS 26 puts it. A focus the user moved
// elsewhere (the editor, a field, another list) stays. The hold ends when
// the grid shows, when r fails or is cancelled, or on another run.
func (s *Shell) restoreHeldFocus(r *app.Run) {
	held := s.heldFocus
	if held == objc.Nil || r != s.heldFocusRun {
		return
	}

	if objc.Send[bool](held, "isHiddenOrHasHiddenAncestor") {
		// A finished run's grid may show in a later update, so only a
		// failed or cancelled run, which shows none, ends the hold.
		if st := r.Snapshot().State; st == app.RunFailed || st == app.RunCancelled {
			s.heldFocus, s.heldFocusRun = objc.Nil, nil
		}

		return
	}

	s.heldFocus, s.heldFocusRun = objc.Nil, nil

	// The update that shows the grid also hides the status bar's run
	// button, and macOS 26 then moves the focus once more: decide on the
	// next main-loop turn, after the update settles.
	s.main(func() {
		if objc.Send[bool](held, "isHiddenOrHasHiddenAncestor") {
			return
		}

		fr := objc.Msg(s.Window, "firstResponder")
		if fr == held {
			return
		}

		if fr == objc.Nil || fr == s.Window || objc.Send[bool](fr, "isKindOfClass:", objc.Cls("NSButton")) {
			if !objc.Send[bool](s.Window, "makeFirstResponder:", held) {
				slog.Debug("run focus: the grid refused the focus")
			}
		}
	})
}

// dropOtherRun forgets the editor run when the results show another run
// (a preview, Run Again, a workbook run).
func (s *Shell) dropOtherRun(r *app.Run) {
	if m := s.editorRun; m != nil && !m.ownsRun(r.Snapshot().ID) {
		s.clearEditorRun()
	}
}

// explainRun explains a failed run for the results banner; the editor
// run's problem is placed in the document (and says where, when the
// position differs from the server's).
func (s *Shell) explainRun(snap app.RunSnapshot) app.Problem {
	if e := s.editorRunError(snap); e != nil {
		return e.Problem
	}

	return app.Explain(snap.Err)
}

// editorRunError places the editor run's error, once. The work is bounded
// (DocPos is linear in the position; the reference search stops at 256 KiB
// and 16 candidates), so it runs on the main thread, once per failed run.
func (s *Shell) editorRunError(snap app.RunSnapshot) *app.RunError {
	m := s.editorRun
	if m == nil || m.id != snap.ID || snap.Err == nil {
		return nil
	}

	if m.err == nil {
		e := app.RunError{Problem: app.Explain(snap.Err)}
		if m.placed {
			e = app.PlaceRunError(e.Problem, m.sql, m.origin, m.defProject, m.defDataset)
		}

		m.err, m.sql = &e, ""
	}

	return m.err
}

// finishEditorRun ends the page's mark when the editor run finishes and
// shows a placed error under the editor.
func (s *Shell) finishEditorRun(snap app.RunSnapshot) {
	m := s.editorRun
	if m == nil || m.id != snap.ID || m.finished {
		return
	}

	outcome := ""

	switch snap.State {
	case app.RunDone:
		outcome = "ok"
	case app.RunFailed:
		outcome = "failed"
	case app.RunCancelled:
		outcome = "cancelled"
	case app.RunRunning, app.RunFetching:
		return
	}

	m.finished = true

	if m.doc != s.Workspace.DocKey() {
		s.clearEditorRun()

		return
	}

	if m.placed {
		s.Editor.EndRunMark(m.id, outcome, s.editorRunError(snap))
	}

	s.renderEditorNote()
}

// onRunMarkCleared hears that the page dropped run id's marks.
func (s *Shell) onRunMarkCleared(id int) {
	if m := s.editorRun; m != nil && m.id == id {
		m.cleared = true
		s.renderEditorNote()
	}
}

// onRunMarkPlaced moves the run error to where the page underlines it now
// (edits above the run shifted it), so the note's link and the results
// banner's "in the editor" hint follow.
func (s *Shell) onRunMarkPlaced(id int, at app.RunError) {
	if m := s.editorRun; m != nil && m.id == id && m.err.Placed() && at.Line > 0 {
		m.err.MoveTo(at)
		s.renderEditorNote()
		s.Results.RefreshFailure(id)
	}
}

// clearEditorRun forgets the editor run and removes its marks (another
// run, another document, a rename).
func (s *Shell) clearEditorRun() {
	s.sortEdits.bindID, s.sortEdits.bindDoc = 0, ""

	if s.editorRun == nil {
		return
	}

	s.editorRun = nil
	s.Editor.ClearRunMark()
	s.renderEditorNote()
}

// renderEditorNote shows bqpls' local errors and a placed run error in the
// bar under the editor, or hides it, and syncs the Diagnostics tab.
func (s *Shell) renderEditorNote() {
	run := s.currentEditorRunError()

	var cost app.DocCost
	if s.costMatchesOpenDoc() {
		cost = s.lastCost
	}

	title, errs, more, ok := app.EditorNote(cost, run)
	if ok {
		links := s.noteLinks(errs)
		if more != "" {
			links = append(links, appkit.BannerLink{
				Label: "Show all in Diags",
				Text:  "(" + more + ")",
				Run:   func() { s.ShowBottomTab(TabDiags) },
			})
		}

		s.SQLErrors.ShowNoteLinks(title, links, "")
	} else {
		s.SQLErrors.Hide()
	}

	appkit.SetHidden(s.sqlErrorBar, !ok)
	s.refreshDiagnostics()
}

// noteLinks lists errors as links ("Line 2, column 1") that move the
// editor's cursor there, each followed by its message.
func (s *Shell) noteLinks(errs []app.CostError) []appkit.BannerLink {
	links := make([]appkit.BannerLink, len(errs))

	for i, e := range errs {
		label := e.Where()
		if label == "" {
			label = "Error"
		}

		links[i] = appkit.BannerLink{Label: label, Text: e.Message, Run: func() { s.Editor.GoTo(max(e.Line, 1), max(e.Column, 1)) }}
	}

	return links
}

// EditorRunError is the editor run's placed error shown under the editor,
// or nil (smoke checks).
func (s *Shell) EditorRunError() *app.RunError {
	if m := s.editorRun; m != nil && m.finished && !m.cleared && m.err.Placed() {
		return m.err
	}

	return nil
}

// editCommand runs Edit ▸ Undo or Redo. In the main window with the
// editor focused it goes to Monaco (AppKit's undo: would reach WebKit's
// undo manager, which does not hold Monaco's history). Another key window
// (Settings, a prompt) gets undo: down its responder chain, as before. With
// no key window (the offscreen smoke) the main window's chain is used.
func (s *Shell) editCommand(cmd string) {
	key := objc.Msg(s.NSApp, "keyWindow")

	switch {
	case key != objc.Nil && key != s.Window:
		objc.Msg(s.NSApp, "sendAction:to:from:", objc.Sel(cmd+":"), objc.Nil, objc.Nil)
	case s.EditorFocused():
		s.Editor.Edit(cmd)
	default:
		if fr := objc.Msg(s.Window, "firstResponder"); fr != objc.Nil {
			objc.Msg(fr, "tryToPerform:with:", objc.Sel(cmd+":"), objc.Nil)
		}
	}
}

// SearchField is the explorer's filter field (smoke checks).
func (p *ExplorerPane) SearchField() objc.ID { return p.search }

// isOpenQuery reports whether path is the library query in the editor.
// Opening it again would save and reload it: the reload resets the cursor
// and, as the saved text differs (a final newline), wipes Monaco's undo.
func (s *Shell) isOpenQuery(path string) bool {
	q, ok := s.Workspace.CurrentQuery()

	return ok && q.Path == path
}

// PreferencesField is the Settings window's text field i (0: location,
// 1: dataset), once shown (smoke checks).
func (s *Shell) PreferencesField(i int) objc.ID {
	if s.prefs == nil || i < 0 || i >= len(s.prefs.fields) {
		return objc.Nil
	}

	return s.prefs.fields[i]
}

// configProblem explains a .bqlang/config.toml that could not be read:
// the run, the inspector and the user settings show it alike.
func configProblem(err error) app.Problem {
	return app.Problem{Title: configProblemTitle, Detail: err.Error(), Warning: true}
}

const configProblemTitle = "Could not apply the bqlang settings"
