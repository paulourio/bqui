//go:build darwin

package ui

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"slices"

	"github.com/paulourio/bqui/internal/app"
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
// window's query (File ▸ New Window, ⌘N). At MaxWindows it opens nothing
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

	workbook := ""
	if q, ok := from.Workspace.CurrentQuery(); ok {
		workbook = q.Workbook
	}

	id := newWindowID()

	ws, err := from.Workspace.Sibling(id, workbook)
	if err != nil {
		from.status("✕ New window: " + err.Error())

		return nil
	}

	s, err := a.newWindow(ws, id)
	if err != nil {
		from.status("✕ New window: " + err.Error())

		return nil
	}

	// Cascade from the window it came from: with the zero point the old
	// window stays put and returns where the next one goes.
	next := objc.Send[appkit.Point](from.Window, "cascadeTopLeftFromPoint:", appkit.Point{})
	objc.Send[appkit.Point](s.Window, "cascadeTopLeftFromPoint:", next)
	s.recordFrame()

	return s
}

// removeWindow forgets a closed window; the last main window, if it was
// that one, becomes another window.
func (a *App) removeWindow(s *Shell) {
	a.windows = slices.DeleteFunc(a.windows, func(w *Shell) bool { return w == s })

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
	if s.exportCancel != nil {
		return true
	}

	r := s.Results.Current()

	return r != nil && r.Snapshot().State == app.RunRunning
}

// shouldClose answers windowShouldClose:. A busy window asks first. The
// close then waits for the editor's last reports (as quitting does) and
// runs again, decided. The last window closes at once: closing it quits,
// and the quit path saves the window as it is.
func (s *Shell) shouldClose() bool {
	if s.closing {
		return true
	}

	if len(s.windows) <= 1 {
		// The last window quits the app and closes Settings: unsaved
		// TOML edits ask first, and Cancel keeps the window.
		return s.settingsResolved(func() { objc.Msg(s.Window, "performClose:", objc.Nil) })
	}

	if s.busy() && appkit.Confirm("Stop the running query and close the window?",
		"The query or export in this window stops. Its query text is saved.",
		"Stop and Close", "Cancel") != appkit.AlertFirst {
		return false
	}

	s.closing = true
	s.afterEditorReports(func() {
		s.main(func() { objc.Msg(s.Window, "performClose:", objc.Nil) })
	})

	return false
}

// willClose answers windowWillClose:. A window that is not the last one is
// closed for good (Close); the last one stays as it is for the quit.
func (s *Shell) willClose() {
	if !s.closing {
		// The last editor window: its results windows, Help and Settings
		// go first, so no window is left and the app quits as before.
		s.closeResultsWindows()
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

	if s.exportCancel != nil {
		s.exportCancel()
		s.exportCancel = nil
	}

	s.closePanes()
	s.closeParked()
	s.Inspector.preview.Reset()

	if err := s.Workspace.Flush(); err != nil {
		s.warn("saving the closed window's query: " + err.Error())
	}

	_ = s.Workspace.Forget()
	s.State.RemoveWindow(s.id)
	s.closeCompose()
	s.usageBar.close()
	s.healthBar.close()
	s.Workbooks.closeTables()
	_ = s.Editor.Close()
	s.Explorer.Model.Close()
	s.removeWindow(s)
	s.refreshAllHealth()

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
