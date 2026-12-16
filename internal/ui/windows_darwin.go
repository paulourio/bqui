//go:build darwin

package ui

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
)

// MaxWindows is how many windows bqui keeps open at once.
const MaxWindows = 8

// atMaxWindows is the status line at the window cap.
var atMaxWindows = fmt.Sprintf("bqui keeps at most %d windows open. Close one to open another.", MaxWindows)

// newWindowID names a window in the saved layout and its tabs row.
func newWindowID() string {
	var b [4]byte
	_, _ = rand.Read(b[:])

	return "w-" + hex.EncodeToString(b[:])
}

// NewWindow opens a window holding a new query in the workbook of the main
// window's query (File ▸ New Window, ⇧⌘N). At MaxWindows it opens nothing
// and says why.
func (a *App) NewWindow() *Shell {
	from := a.Main()
	if from == nil {
		return nil
	}

	if len(a.windows) >= MaxWindows {
		from.status(atMaxWindows)

		return nil
	}

	// The new query goes into the workbook of the open query or draft; a
	// draft's placeholder workbook is created for it (the draft then sits
	// in it, still a draft).
	if err := from.Workspace.EnsureDraftWorkbook(time.Now()); err != nil {
		from.fail("New window", err)

		return nil
	}

	workbook := from.Workspace.Workbook()

	id := newWindowID()
	lib := from.Workspace.Library()

	ws, err := from.Workspace.Sibling(id, workbook)
	if err != nil {
		from.fail("New window", err)

		return nil
	}

	a.retainLibrary(lib)
	s, err := a.newWindow(ws, id)
	if err != nil {
		a.releaseLibrary(lib)
		from.fail("New window", err)

		return nil
	}

	// Cascade from the window it came from: with the zero point the old
	// window stays put and returns where the next one goes.
	next := objc.Send[appkit.Point](from.Window, "cascadeTopLeftFromPoint:", appkit.Point{})
	objc.Send[appkit.Point](s.Window, "cascadeTopLeftFromPoint:", next)
	if !from.trimTrailing {
		s.trimTrailing = false
		s.Workspace.SetTrimTrailingWhitespace(false)
		s.Editor.SetOptions(map[string]any{"bquiTrimTrailingWhitespace": false})
	}
	s.recordFrame()
	s.libraryEdited(nil)

	return s
}

// removeWindow forgets a closed window; the last main window, if it was
// that one, becomes another window.
func (a *App) removeWindow(s *Shell) {
	a.windows = slices.DeleteFunc(a.windows, func(w *Shell) bool { return w == s })

	if len(a.windows) == 0 {
		a.StopProjectList() // nothing is left to show it
		a.StopUserUsage()
	}

	if a.last == s {
		a.last = nil
		if len(a.windows) > 0 {
			a.last = a.windows[len(a.windows)-1]
		}
	}

	// The main menu must not stay bound to the closed window, even when a
	// results window becomes main and no editor window does.
	if a.menuShell == s {
		a.menuShell = nil
		a.RebuildMenus()
	}
}

// busy reports work that closing the window would stop: a run in progress
// or an export.
func (s *Shell) busy() bool {
	if s.exportCancel != nil || s.runningQueries() > 0 {
		return true
	}

	return s.Results != nil && (s.Results.DerivePending() || (s.Results.sort.job != nil && runGoing(s.Results.sort.job)) || s.Results.sort.cancel != nil)
}

// shouldClose answers windowShouldClose:. A busy window asks first. The
// close then waits for the editor's last reports (as quitting does),
// saves the query, and runs again, decided (closing). The last window
// quits the app instead (lastWindowClose); the quit path saves the window
// as it is.
//
// The steps, for whoever adds another check here: closePending answers
// false to a second close while the reports and the save are under way;
// closing is set only once the query is saved, right before the second
// performClose:, which this function then answers true.
func (s *Shell) shouldClose() bool {
	switch {
	case s.closing:
		return true
	case s.closePending:
		return false
	case len(s.windows) <= 1:
		return s.lastWindowClose()
	}

	if s.busy() && appkit.Confirm("Stop the running query and close the window?",
		"The query or export in this window stops. Its query text is saved.",
		"Stop and Close", "Cancel") != appkit.AlertFirst {
		return false
	}

	s.closePending = true
	s.afterEditorReports(func() {
		s.main(func() {
			s.closePending = false

			if len(s.windows) <= 1 {
				objc.Msg(s.Window, "performClose:", objc.Nil)

				return
			}

			// A query that cannot be saved keeps its window open, with
			// the error, as a document does: closing would lose the text.
			// A file that only Save writes asks first.
			if !s.Workspace.Autosaves() {
				if !s.confirmLeave() || s.closed { // the question's modal loop may have closed it
					return
				}
			} else if !s.saveOrConfirmAutosave() {
				return
			}

			s.closing = true
			objc.Msg(s.Window, "performClose:", objc.Nil)
		})
	})

	return false
}

// lastWindowClose answers a close of the last editor window, which quits
// the app, at once. A window still running a query or an export first
// asks whether to stop them and quit (askStopQuit), as ⌘Q does; Cancel
// keeps the window, and the quit then asks nothing more about them. A
// query that cannot be saved keeps the window open,
// with the error, and nothing else is asked; then unsaved Settings TOML
// edits ask, and Cancel keeps the window (Save closes it once the file is
// written). A file that only Save writes first collects the editor's
// last reports and asks Save / Cancel / Don't Save; the answer closes
// the window again (fileAsked) or keeps it.
func (s *Shell) lastWindowClose() bool {
	if !s.fileAsked && !s.quitStops.asked && s.busy() {
		if !s.askStopQuit() {
			return false
		}

		s.quitStops.asked = true
	}

	// Even a clean unlinked buffer may have keystrokes waiting in the page.
	unlinked := (s.Workspace.Library() != nil || s.Workspace.DB() != nil) && s.Workspace.Tab().File == ""
	if (unlinked || s.asksBeforeLeaving()) && !s.fileAsked {
		s.closePending = true
		s.afterEditorReports(func() {
			s.main(func() {
				s.closePending = false

				if !s.confirmLeave() || s.closed { // the question's modal loop may have closed it
					s.quitStops.asked = false

					return
				}

				s.fileAsked = true
				objc.Msg(s.Window, "performClose:", objc.Nil)
			})
		})

		return false
	}

	s.fileAsked = false

	if !s.saveOrConfirmAutosave() {
		s.quitStops.asked = false

		return false
	}

	if !s.settingsResolved(func() { objc.Msg(s.Window, "performClose:", objc.Nil) }) {
		s.quitStops.asked = false

		return false
	}

	// The window closes: declined edits go, so the tab row keeps the
	// file's text for the next launch.
	s.revertDeclined()

	return true
}

func (s *Shell) saveOrConfirmAutosave() bool {
	if !s.Workspace.Autosaves() || !s.Workspace.Unsaved() {
		return true
	}

	err := s.Workspace.AutosaveNow()
	if err == nil {
		return true
	}

	if !s.Workspace.Autosaves() {
		s.updateTitle()

		return s.confirmLeave() && !s.closed
	}

	_, name := s.Workspace.Heading()
	s.fail("Could not save "+name, err)

	return false
}

// revertDeclined drops the open file's edits when the user chose Don't
// Save for exactly this text (confirmFileChanges), for a window going
// away.
func (s *Shell) revertDeclined() {
	if s.Workspace.Dirty() && s.declined == (declinedEdits{doc: s.Workspace.DocKey(), text: s.Workspace.Tab().SQL}) {
		if s.Workspace.Tab().File == "" {
			s.Workspace.New()
		} else {
			s.Workspace.RevertToFile()
		}
		s.declined = declinedEdits{}
	}
}

// willClose answers windowWillClose:. A window that is not the last one is
// closed for good (Close); the last one stays as it is for the quit.
func (s *Shell) willClose() {
	s.closePicker()
	if !s.closing {
		// The last editor window: its Compose questions, lineage and
		// results windows, Help and Settings go first, so no window is
		// left and the app quits as before. The quit (StopCompose) ends a
		// Compose turn the questions window was waiting on.
		s.closeComposeWindow()
		s.lineage.closeWindow()
		s.closeResultsWindows()
		s.closeInspectorWindows()
		s.closeAppWindows()

		return
	}

	s.Close()
}

// Close releases what the window holds beyond its views: it stops its run
// and export and frees their results and spill files, saves its query and
// drops its tabs row and layout entry, stops its bqls server and explorer
// loads, and leaves the App. Main thread; for a window closed for good.
func (s *Shell) Close() {
	if s.closed {
		return
	}

	s.closed = true
	s.vim.close()

	s.closePicker()
	s.closeComposeWindow()
	s.lineage.closeWindow()

	if s.exportCancel != nil {
		s.exportSeq++
		s.exportCancel()
		s.exportCancel = nil
	}

	s.stopRunAgain()
	s.pick.drop(nil)
	s.closePanes()
	s.closeParked()
	s.queryRunsStopped()
	s.Inspector.preview.Reset()
	s.Inspector.Close()
	for _, c := range s.themeColors {
		if c != objc.Nil {
			objc.Release(c)
		}
	}
	s.themeColors = nil
	s.commands = nil
	s.stopGhost()
	s.composeBar = nil

	// shouldClose saved the query, or asked about a file only Save
	// writes. A late edit that cannot be saved now can only show in
	// another window; the tab row goes with the window, so its error is
	// only logged.
	var saveErr error
	if s.Workspace.Autosaves() && s.Workspace.Unsaved() {
		saveErr = s.Workspace.AutosaveNow()
	}

	if err := s.Workspace.Flush(); err != nil {
		slog.Default().Warn("saving a closed window's tab", "err", err)
	}

	s.Workspace.SetOnWrite(nil)
	s.Workspace.Stop()
	closedLib := s.Workspace.Library()

	_ = s.Workspace.Forget()
	s.State.RemoveWindow(s.id)
	s.forgetLineageFrame()
	s.closeCompose()
	s.usageBar.close()
	s.healthBar.close()
	if s.History != nil {
		s.History.close()
	}

	for _, h := range s.searchHelps {
		h.release()
	}

	s.searchHelps = nil
	s.Workbooks.closeTables()
	if s.unified != nil {
		s.unified.Close()
	}
	_ = s.Editor.Close()
	s.Explorer.Model.Close()
	s.removeWindow(s)
	s.releaseLibrary(closedLib)
	s.refreshWindowTitles()
	s.refreshAllHealth()

	if saveErr != nil {
		slog.Default().Warn("saving a closed window's query", "err", saveErr)

		if next := s.last; next != nil {
			next.fail("Could not save the closed window's query", saveErr)
		}
	}

	// Once AppKit is done closing the window, its views and toolbar go,
	// then the window object as soon as AppKit lets it go.
	w := s.Window
	objc.Main(func() { // app-wide: after the window
		appkit.DetachContent(w)
		objc.Release(w)
	})
}

// main runs fn on the main thread unless the window has closed by then.
// Every window-scoped callback goes through it, so nothing touches a
// closed window's views once Close has let them go.
func (s *Shell) main(fn func()) {
	if s == nil {
		objc.Main(fn) // no window: panes built on their own in tests

		return
	}

	objc.Main(func() { // the guard
		if !s.closed {
			fn()
		}
	})
}

// orMain is post, or objc.Main for a pane built without a window (tests).
func orMain(post func(func())) func(func()) {
	if post != nil {
		return post
	}

	return func(fn func()) {
		objc.Main(fn) // no window: panes built on their own in tests
	}
}

// orDrop is notify, or a func that drops messages (panes built without a
// window, in tests).
func orDrop(notify func(string)) func(string) {
	if notify != nil {
		return notify
	}

	return func(string) {}
}

// Closed reports whether the window was closed for good (smoke checks).
func (s *Shell) Closed() bool { return s.closed }
