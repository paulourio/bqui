//go:build darwin

package ui

import (
	"testing"

	"github.com/paulourio/bqui/internal/objc"
)

// The tab's button opens one lineage window; pressing it again keeps
// one; switching lineage off closes it, and so does closing the editor
// window.
func TestLineageWindow(t *testing.T) {
	s := newReleaseShell(t)

	onMain(t, func() {
		s.SelectTab(TabResults) // a new shell opens on Lineage: hide the tab
		s.OpenLineageWindow()
		first := s.LineageWindowID()

		if first == objc.Nil || !s.lineage.visWin || s.LineagePipeline().Request() == nil {
			t.Fatalf("no window (%v) or no request", first)
		}

		s.OpenLineageWindow()

		if s.LineageWindowID() != first {
			t.Error("a second press opened another window")
		}

		if req := s.LineagePipeline().Request(); req.Win == nil || req.Tab != nil {
			t.Errorf("request with the tab hidden: tab %v, window %v", req.Tab != nil, req.Win != nil)
		}

		s.lineageOn = false
		s.setLineageTab(false)

		if s.LineageWindowID() != objc.Nil || s.LineagePipeline().Request() != nil {
			t.Error("switching lineage off left the window or the request")
		}

		s.lineageOn = true
		s.setLineageTab(true)
		s.OpenLineageWindow()

		if s.LineageWindowID() == objc.Nil {
			t.Fatal("no window after switching lineage on")
		}

		s.Close()

		if s.LineageWindowID() != objc.Nil {
			t.Error("closing the editor window left the lineage window")
		}
	})
}

// A lineage window belongs to its editor window: with it in front,
// commands act on that editor window even when another editor window was
// main last, each editor window's lineage window keeps its own frame, and
// View's zoom commands step the lineage canvas.
func TestLineageWindowActsForItsEditorWindow(t *testing.T) {
	w1, _, _ := newLibraryShell(t, "SELECT 1")
	defer onMain(t, w1.Close)

	var w2 *Shell

	defer onMain(t, func() {
		if w2 != nil {
			w2.Close()
		}
	})

	onMain(t, func() {
		w2 = w1.NewWindow()
		if w2 == nil {
			t.Error("NewWindow returned nil")

			return
		}

		for _, s := range []*Shell{w1, w2} {
			if !s.lineageOn {
				s.lineageOn = true
				s.setLineageTab(true)
			}

			s.SelectTab(TabResults)
			s.OpenLineageWindow()
		}

		l1, l2 := w1.LineageWindowID(), w2.LineageWindowID()
		if l1 == objc.Nil || l2 == objc.Nil {
			t.Errorf("lineage windows %v, %v; want two", l1, l2)

			return
		}

		w1.last = w2 // window 2 was main last (tests have no NSApp main window)

		if w1.shellOf(l1) != w1 || w1.shellOf(l2) != w2 || w1.shellOf(w2.Window) != w2 || w1.shellOf(objc.Nil) != nil {
			t.Error("a lineage window does not map to its own editor window")
		}

		if objc.Msg(w1.NSApp, "mainWindow") == l1 && w1.Main() != w1 {
			t.Error("with window 1's lineage window main, Main is not window 1")
		}

		n1 := objc.GoString(objc.Msg(l1, "frameAutosaveName"))
		n2 := objc.GoString(objc.Msg(l2, "frameAutosaveName"))

		if n1 == n2 || n1 != w1.lineageAutosaveName() || n2 != w2.lineageAutosaveName() {
			t.Errorf("lineage frame autosave names %q and %q; want one per editor window", n1, n2)
		}

		lw := w1.lineage.win
		mag := func() float64 { return objc.Send[float64](lw.pane.Scroll, "magnification") }

		lw.runCommand("bqui.actualSize")

		if lw.commandEnabled("bqui.actualSize") || !lw.commandEnabled("bqui.zoomIn") {
			t.Errorf("at actual size: Actual Size enabled %v, Zoom In enabled %v", lw.commandEnabled("bqui.actualSize"), lw.commandEnabled("bqui.zoomIn"))
		}

		lw.runCommand("bqui.zoomIn")

		if m := mag(); m < lineageZoomStep-0.01 || m > lineageZoomStep+0.01 || !lw.commandEnabled("bqui.actualSize") {
			t.Errorf("after Zoom In: magnification %v, want %v", m, lineageZoomStep)
		}

		for range 20 {
			lw.runCommand("bqui.zoomOut")
		}

		if m := mag(); m < lineageMinZoom-0.01 || m > lineageMinZoom+0.01 || lw.commandEnabled("bqui.zoomOut") {
			t.Errorf("after many Zoom Outs: magnification %v, Zoom Out enabled %v; want %v and disabled", m, lw.commandEnabled("bqui.zoomOut"), lineageMinZoom)
		}
	})
}
