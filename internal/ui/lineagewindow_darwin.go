//go:build darwin

package ui

import (
	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
)

// lineageAutosavePrefix starts the frame autosave name of a lineage
// window; the owner window's ID ends it, so each editor window's lineage
// window keeps its own frame.
const lineageAutosavePrefix = "bqui.lineage"

// lineageZoomStep is the magnification factor of one View ▸ Zoom In or
// Zoom Out step on the lineage canvas.
const lineageZoomStep = 1.25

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
	vim    *vimController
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
	objc.Msg(w.window, "setFrameAutosaveName:", objc.String(c.s.lineageAutosaveName()))

	w.pane = newLineagePane(c, true)
	content := objc.Msg(w.window, "contentView")
	appkit.SetIdentifier(content, "lineage-window")
	appkit.AddFilling(content, w.pane.View, 0)
	appkit.SetWindowCloseHandlers(w.window, appkit.WindowCloseHandlers{WillClose: w.closed})
	w.vim = newStandaloneVimController(w.window, lineageVimHost{w})
	w.vim.setLeader(c.s.vimCfg.Leader)
	w.vim.setEnabled(c.s.vimCfg.Navigation, c.s.vimCfg.HintChars)
	appkit.SetKeyEquivalentHandler(w.window, w.handleKey)

	c.win = w
	c.sync()
	objc.Msg(w.window, "makeKeyAndOrderFront:", objc.Nil)
	objc.Msg(w.window, "makeFirstResponder:", w.pane.Canvas)
}

// lineageAutosaveName is the frame autosave name of s's lineage window.
func (s *Shell) lineageAutosaveName() string {
	return lineageAutosavePrefix + s.opts.AutosaveSuffix + "." + s.id
}

// forgetLineageFrame drops the lineage window's saved frame: s closed for
// good, and no later window has its ID.
func (s *Shell) forgetLineageFrame() {
	appkit.RemoveDefault(appkit.WindowAutosaveKey(s.lineageAutosaveName()))
}

// keyLineageWindow is s's lineage window when it is the key window.
func (s *Shell) keyLineageWindow() *lineageWindow {
	if !s.ownsLineageWindow(s.frontWindow("keyWindow")) {
		return nil
	}

	return s.lineage.win
}

// ownsLineageWindow reports whether win is s's lineage window.
func (s *Shell) ownsLineageWindow(win objc.ID) bool {
	return win != objc.Nil && s.lineage != nil && s.lineage.win != nil && s.lineage.win.window == win
}

// runCommand runs View ▸ Zoom In, Zoom Out, Actual Size, and Vim Hints on
// the canvas while the lineage window is key; its editor window runs the
// rest. The canvas magnifies around the centre of what shows, and the canvas
// size and the minimap follow, as Zoom to Fit does.
func (w *lineageWindow) runCommand(id string) {
	if id == "bqui.vimHints" {
		w.ShowVimHints()

		return
	}

	p := w.pane
	mag := objc.Send[float64](p.Scroll, "magnification")

	switch id {
	case "bqui.zoomIn":
		mag *= lineageZoomStep
	case "bqui.zoomOut":
		mag /= lineageZoomStep
	case "bqui.actualSize":
		mag = 1
	default:
		return
	}

	// The centre in the clip view's coordinates, as centeredAtPoint:
	// takes it: they differ from the canvas's own (documentVisibleRect)
	// by the bounds origin fitCanvas gives a graph smaller than the view.
	r := objc.Send[appkit.Rect](objc.Msg(p.Scroll, "contentView"), "bounds")
	centre := appkit.Point{X: r.Origin.X + r.Size.Width/2, Y: r.Origin.Y + r.Size.Height/2}

	objc.Msg(p.Scroll, "setMagnification:centeredAtPoint:", min(max(mag, lineageMinZoom), lineageMaxZoom), centre)
	p.fit()
	// The refit canvas can be smaller than before: keep the clip view
	// inside it.
	appkit.ScrollDocumentTo(p.Scroll, objc.Send[appkit.Rect](p.Scroll, "documentVisibleRect").Origin)
	p.minimap.update()
}

// commandEnabled reports whether a zoom or Vim Hints command would act on
// the canvas.
func (w *lineageWindow) commandEnabled(id string) bool {
	if id == "bqui.vimHints" {
		return w != nil && w.ctl != nil && w.ctl.s != nil && w.ctl.s.vimCfg.Navigation && windowCanShowHints(w.window)
	}

	const eps = 1e-6

	mag := objc.Send[float64](w.pane.Scroll, "magnification")

	switch id {
	case "bqui.zoomIn":
		return mag < lineageMaxZoom-eps
	case "bqui.zoomOut":
		return mag > lineageMinZoom+eps
	case "bqui.actualSize":
		return mag < 1-eps || mag > 1+eps
	}

	return false
}

// isZoomCommand reports whether id is one of View's zoom commands.
func isZoomCommand(id string) bool {
	return id == "bqui.zoomIn" || id == "bqui.zoomOut" || id == "bqui.actualSize"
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

	w.vim.close()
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

func (w *lineageWindow) ShowVimHints() {
	if w != nil && w.window != objc.Nil && w.ctl != nil && w.ctl.s != nil && w.vim != nil && w.ctl.s.vimCfg.Navigation && windowCanShowHints(w.window) {
		w.vim.showHints()
	}
}

func (w *lineageWindow) handleKey(ev appkit.KeyEvent) bool {
	if w.ctl == nil || w.ctl.s == nil || !w.ctl.s.vimCfg.Navigation || w.vim == nil {
		return false
	}

	cands := app.KeyCandidates(ev.Chars, ev.Unshifted, app.ModsFromFlags(ev.Flags))
	if len(cands) == 0 || !cands[0].Dispatchable() {
		return false
	}

	_, ctx := focusContext(w.window)
	cmd, editor, ok := w.ctl.s.keys.keymap.Lookup(cands, ctx)
	if !ok || editor || cmd != "bqui.vimHints" {
		return false
	}

	if !ev.Repeat {
		w.ShowVimHints()
	}

	return true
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
