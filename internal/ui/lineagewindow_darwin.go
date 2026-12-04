//go:build darwin

package ui

import (
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
)

// Lineage window size at first open; later opens use the saved frame.
const (
	lineageWinWidth  = 900
	lineageWinHeight = 600
)

// lineageWindow shows its editor window's lineage in a window of its own
// (docs/lineage.md, Interaction): one per editor window, following that
// window's document, with its own view state. It closes with its editor
// window and when lineage is switched off, and is never restored at
// launch.
type lineageWindow struct {
	ctl    *lineageCtl
	window objc.ID
	pane   *LineagePane
}

// openWindow opens the lineage window, or brings it forward.
func (c *lineageCtl) openWindow() {
	if !c.on() {
		return
	}

	if c.win != nil {
		objc.Msg(c.win.window, "makeKeyAndOrderFront:", objc.Nil)

		return
	}

	w := &lineageWindow{ctl: c}
	w.window = appkit.NewWindow(c.windowTitle(), appkit.MakeRect(0, 0, lineageWinWidth, lineageWinHeight))
	objc.Msg(w.window, "center")
	objc.Msg(w.window, "setFrameAutosaveName:", objc.String("bqui.lineage"))

	w.pane = newLineagePane(c, true)
	content := objc.Msg(w.window, "contentView")
	appkit.SetIdentifier(content, "lineage-window")
	appkit.AddFilling(content, w.pane.View, 0)
	appkit.SetWindowCloseHandlers(w.window, appkit.WindowCloseHandlers{WillClose: w.closed})

	c.win = w
	c.sync()
	objc.Msg(w.window, "makeKeyAndOrderFront:", objc.Nil)
}

// windowTitle names the window after its editor window's query.
func (c *lineageCtl) windowTitle() string {
	return "Lineage — " + c.s.Workspace.DocTitle().Title
}

// closeWindow closes the lineage window, if open.
func (c *lineageCtl) closeWindow() {
	if c.win != nil {
		objc.Msg(c.win.window, "close")
	}
}

// closed runs in windowWillClose:: the window's state goes, and its
// views are freed after the window.
func (w *lineageWindow) closed() {
	c := w.ctl
	if c.win != w {
		return
	}

	w.pane.capture(c.winViews.Get(c.doc))
	c.win = nil
	c.sync()

	win := w.window
	w.window = objc.Nil

	objc.Main(func() { // app-wide: after the window
		appkit.DetachContent(win)
		objc.Release(win)
	})
}

// --- Accessors for smoke and VM tests ---------------------------------------

// LineageWindow is the lineage window's pane, nil when it is closed
// (smoke checks).
func (s *Shell) LineageWindow() *LineagePane {
	if s.lineage.win == nil {
		return nil
	}

	return s.lineage.win.pane
}

// LineageWindowID is the lineage window, Nil when it is closed (smoke
// checks).
func (s *Shell) LineageWindowID() objc.ID {
	if s.lineage.win == nil {
		return objc.Nil
	}

	return s.lineage.win.window
}

// OpenLineageWindow presses the tab's window button (smoke checks).
func (s *Shell) OpenLineageWindow() { s.lineage.openWindow() }

// SavedLineageLayout is the direction saved in the window's layout
// (smoke checks).
func (s *Shell) SavedLineageLayout() string { return s.layout.UI().LineageLayout }

// SavedLineageNames is the table name detail saved in the window's
// layout (smoke checks).
func (s *Shell) SavedLineageNames() string { return s.layout.UI().LineageNames }
