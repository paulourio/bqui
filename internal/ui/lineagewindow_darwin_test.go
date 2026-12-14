//go:build darwin

package ui

import (
	"math"
	"testing"

	"github.com/paulourio/bqui/internal/appkit"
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
// main last (Run, Save and Format stay allowed and go to it), each editor
// window's lineage window keeps its own frame, and View's zoom commands,
// run from the menu, step the lineage canvas.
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

		// Window 1's lineage window in front: key and main.
		frontOverride = l1
		defer func() { frontOverride = objc.Nil }()

		if w1.Main() != w1 {
			t.Error("with window 1's lineage window in front, Main is not window 1")
		}

		for _, id := range []string{"bqui.run", "bqui.save", "bqui.format"} {
			if !w1.commandAllowed(id) || w1.secondaryTarget(id) != nil {
				t.Errorf("%s with the lineage window in front: allowed %v, routed to %v; want it allowed and left to window 1",
					id, w1.commandAllowed(id), w1.secondaryTarget(id))
			}
		}

		lw := w1.lineage.win
		if w1.secondaryTarget("bqui.zoomIn") != lw || w2.secondaryTarget("bqui.zoomIn") != nil {
			t.Error("Zoom In does not route to window 1's lineage window alone")
		}

		n1 := objc.GoString(objc.Msg(l1, "frameAutosaveName"))
		n2 := objc.GoString(objc.Msg(l2, "frameAutosaveName"))

		if n1 == n2 || n1 != w1.lineageAutosaveName() || n2 != w2.lineageAutosaveName() {
			t.Errorf("lineage frame autosave names %q and %q; want one per editor window", n1, n2)
		}

		mag := func() float64 { return objc.Send[float64](lw.pane.Scroll, "magnification") }
		menu := func(id string) {
			if it, ok := w1.commands[id]; ok && it.Run != nil {
				it.Run()
			} else {
				t.Errorf("window 1 has no %s command", id)
			}
		}
		enabled := func(id string) bool { it := w1.commands[id]; return it.Enabled != nil && it.Enabled() }

		menu("bqui.actualSize")

		if enabled("bqui.actualSize") || !enabled("bqui.zoomIn") {
			t.Errorf("at actual size: Actual Size enabled %v, Zoom In enabled %v", enabled("bqui.actualSize"), enabled("bqui.zoomIn"))
		}

		menu("bqui.zoomIn")

		if m := mag(); m < lineageZoomStep-0.01 || m > lineageZoomStep+0.01 || !enabled("bqui.actualSize") {
			t.Errorf("after View > Zoom In: magnification %v, want %v", m, lineageZoomStep)
		}

		for range 20 {
			menu("bqui.zoomOut")
		}

		if m := mag(); m < lineageMinZoom-0.01 || m > lineageMinZoom+0.01 || enabled("bqui.zoomOut") {
			t.Errorf("after many Zoom Outs: magnification %v, Zoom Out enabled %v; want %v and disabled", m, enabled("bqui.zoomOut"), lineageMinZoom)
		}

		menu("bqui.actualSize")

		if m := mag(); m < 0.99 || m > 1.01 {
			t.Errorf("after View > Actual Size: magnification %v, want 1", m)
		}
	})
}

// lineageWideSQL joins enough tables that its graph overflows a small
// lineage window both ways.
var lineageWideSQL = []string{
	"CREATE TABLE p.d.out AS SELECT 1 AS x FROM p.d.t01 JOIN p.d.t02 ON TRUE JOIN p.d.t03 ON TRUE JOIN p.d.t04 ON TRUE " +
		"JOIN p.d.t05 ON TRUE JOIN p.d.t06 ON TRUE JOIN p.d.t07 ON TRUE JOIN p.d.t08 ON TRUE JOIN p.d.t09 ON TRUE " +
		"JOIN p.d.t10 ON TRUE JOIN p.d.t11 ON TRUE JOIN p.d.t12 ON TRUE;",
	"CREATE TABLE p.d.out2 AS SELECT x FROM p.d.out;",
	"CREATE TABLE p.d.out3 AS SELECT x FROM p.d.out2;",
}

// Zoom In and Zoom Out in a lineage window keep the centre of what shows
// where it is, on a graph larger than the window: the canvas magnifies
// around that centre, not around its origin.
func TestLineageWindowZoomKeepsVisibleCentre(t *testing.T) {
	s := newReleaseShell(t)

	var lw *lineageWindow

	onMain(t, func() {
		s.SelectTab(TabResults)
		s.OpenLineageWindow()
		lw = s.lineage.win
	})

	if lw == nil {
		t.Fatal("no lineage window")
	}

	applyLineage(t, s, lineageWideSQL)

	p := lw.pane
	waitMain(t, "the window's graph", func() bool { return p.Layout() != nil })

	centre := func() appkit.Point {
		r := objc.Send[appkit.Rect](p.Scroll, "documentVisibleRect")

		return appkit.Point{X: r.Origin.X + r.Size.Width/2, Y: r.Origin.Y + r.Size.Height/2}
	}

	onMain(t, func() {
		objc.Msg(lw.window, "setContentSize:", appkit.Size{Width: 240, Height: 160})
		objc.Msg(objc.Msg(lw.window, "contentView"), "layoutSubtreeIfNeeded")
		lw.runCommand("bqui.actualSize")
		lw.runCommand("bqui.zoomIn")

		vis := objc.Send[appkit.Rect](p.Scroll, "documentVisibleRect")
		doc := objc.Send[appkit.Rect](p.Canvas, "bounds")

		if doc.Size.Width < vis.Size.Width*1.5 || doc.Size.Height < vis.Size.Height*1.5 {
			t.Errorf("the graph (%v) does not overflow the window (%v): the test checks nothing", doc.Size, vis.Size)

			return
		}

		// Away from every edge, so a zoom either way has room around it.
		appkit.ScrollDocumentTo(p.Scroll, appkit.Point{
			X: doc.Origin.X + (doc.Size.Width-vis.Size.Width)/2,
			Y: doc.Origin.Y + (doc.Size.Height-vis.Size.Height)/2,
		})

		for _, id := range []string{"bqui.zoomIn", "bqui.zoomOut"} {
			before := centre()
			lw.runCommand(id)

			if after := centre(); math.Abs(after.X-before.X) > 1 || math.Abs(after.Y-before.Y) > 1 {
				t.Errorf("%s moved the visible centre from %v to %v; want it kept", id, before, after)
			}
		}
	})
}

// On a graph smaller than the window, whose canvas fitCanvas offsets to
// centre it, Zoom In and Zoom Out leave the view inside the canvas's
// scroll range: the zoom centre is taken in the clip view's coordinates,
// not the offset canvas's, and the clip view is kept inside the refit
// canvas.
func TestLineageWindowZoomKeepsSmallGraphInView(t *testing.T) {
	s := newReleaseShell(t)

	var lw *lineageWindow

	onMain(t, func() {
		s.SelectTab(TabResults)
		s.OpenLineageWindow()
		lw = s.lineage.win
	})

	if lw == nil {
		t.Fatal("no lineage window")
	}

	applyLineage(t, s, lineageTestSQL)

	p := lw.pane
	waitMain(t, "the window's graph", func() bool { return p.Layout() != nil })

	onMain(t, func() {
		lw.runCommand("bqui.actualSize")

		if b := objc.Send[appkit.Rect](p.Canvas, "bounds"); b.Origin.X == 0 && b.Origin.Y == 0 {
			t.Errorf("canvas bounds %v: the graph fills the view, so the test checks no offset", b)

			return
		}

		// The scroll view's top inset (the title bar over a full-size
		// content view) lets the clip view start above the canvas by
		// that inset, in canvas points.
		type insets struct{ Top, Left, Bottom, Right float64 }

		top := objc.Send[insets](p.Scroll, "contentInsets").Top

		for _, id := range []string{"bqui.zoomIn", "bqui.zoomIn", "bqui.zoomOut", "bqui.zoomOut", "bqui.zoomOut"} {
			lw.runCommand(id)

			mag := objc.Send[float64](p.Scroll, "magnification")
			vis := objc.Send[appkit.Rect](p.Scroll, "documentVisibleRect")
			doc := objc.Send[appkit.Rect](p.Canvas, "bounds")

			minX, maxX := doc.Origin.X, doc.Origin.X+max(0, doc.Size.Width-vis.Size.Width)
			minY, maxY := doc.Origin.Y-top/mag, doc.Origin.Y+max(0, doc.Size.Height-vis.Size.Height)

			if vis.Origin.X < minX-1 || vis.Origin.X > maxX+1 || vis.Origin.Y < minY-1 || vis.Origin.Y > maxY+1 {
				t.Errorf("after %s (magnification %v) the view shows %v, off the canvas %v: origin outside x %v…%v, y %v…%v",
					id, mag, vis, doc, minX, maxX, minY, maxY)
			}
		}
	})
}
