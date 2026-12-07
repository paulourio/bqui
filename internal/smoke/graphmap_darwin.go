//go:build darwin

package smoke

import (
	"math"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/colorscale"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/plan"
	"github.com/paulourio/bqui/internal/ui"
)

// Mouse event types (NSEventTypeLeftMouseDown, NSEventTypeLeftMouseDragged).
const (
	nsLeftMouseDown    = 1
	nsLeftMouseDragged = 6
	// minimapTolerance absorbs the clip view's pixel alignment.
	minimapTolerance = 1.0
	// graphTextContrast is WCAG AA for small text.
	graphTextContrast = colorscale.MaxTextContrast
	// contrastSlack absorbs float rounding: the inks are bisected onto
	// the minimum and can land a few ulps under it.
	contrastSlack = 1e-9
)

type minimapResult struct {
	Nodes int
	// FitShown: the overview at the smallest magnification, where the
	// whole graph fits (the control). ZoomShown at 2×, where it does not.
	FitShown, ZoomShown, ZoomOverflow bool
	Geo                               plan.Minimap
	// Where a click and then a drag in the overview should move the
	// visible area's origin, and where it went.
	ClickWant, ClickGot, DragWant, DragGot plan.Point
	Shot                                   string
	Err                                    string
	// Copy: the whole graph copied as an image, at 2× magnification.
	Copy imageCopy
	// The lowest contrast of a flag or title on its node's fill, over
	// the flagged stages, and where it was found.
	Flagged     int
	MinContrast float64
	MinAt       string
}

// minimapFlow checks the execution graph's overview: hidden while the
// graph fits, shown when it does not, and a click or a drag in it moves
// the view there. It leaves the graph at 100%, scrolled to the top.
func minimapFlow(s *ui.Shell, dir string) minimapResult {
	var r minimapResult

	magnify := func(m float64) {
		objc.Msg(s.Graph.Scroll, "setMagnification:", m)
		layoutWindow(s.Window)
	}

	onMain(func() {
		s.SelectTab(ui.TabGraph)
		layoutWindow(s.Window)
		r.Nodes = s.Graph.Nodes()
	})

	if r.Nodes == 0 {
		r.Err = "no plan in the graph"

		return r
	}

	defer onMain(func() {
		magnify(1)
		objc.Msg(objc.Msg(s.Graph.Scroll, "contentView"), "scrollToPoint:", objc.Point{})
		s.SelectTab(ui.TabResults)
	})

	onMain(func() { nodeContrast(s.Graph, &r) })

	onMain(func() {
		magnify(objc.Send[float64](s.Graph.Scroll, "minMagnification"))
		r.FitShown = s.Graph.MinimapShown()

		magnify(2)
		l := s.Graph.Layout()
		r.ZoomOverflow = plan.Overflows(l.Width, l.Height, s.Graph.VisibleRect())
		r.ZoomShown = s.Graph.MinimapShown()
		r.Geo = s.Graph.Minimap()
	})

	// Click over the last stage, then drag to the first.
	pan := func(typ uint64, id int64) (want, got plan.Point) {
		onMain(func() {
			// The overview's size follows its geometry on a later turn:
			// lay it out first, as a real click comes after a redraw.
			layoutWindow(s.Window)

			l := s.Graph.Layout()
			n := l.Nodes[id]
			at := r.Geo.ToMap(plan.Point{X: n.X + l.NodeW/2, Y: n.Y + l.NodeH/2})
			v := s.Graph.VisibleRect()
			want = r.Geo.PanTo(at, v.W, v.H)

			sendMouse(s.Graph.MinimapView(), typ, objc.Point(at))

			v = s.Graph.VisibleRect()
			got = plan.Point{X: v.X, Y: v.Y}
		})

		return want, got
	}

	r.ClickWant, r.ClickGot = pan(nsLeftMouseDown, int64(r.Nodes-1))
	r.DragWant, r.DragGot = pan(nsLeftMouseDragged, 0)

	var size appkit.Size

	onMain(func() {
		l := s.Graph.Layout()
		size = appkit.Size{Width: l.Width, Height: l.Height}
	})

	r.Copy = copyImageVia(s, dir, "copied-graph.png", s.Graph.Copy, s.Graph.Canvas, s.Graph.Canvas, size)

	onMain(func() {
		if err := capturePane(s.Graph.View, filepath.Join(dir, "pane-graph-minimap.png")); err != nil {
			r.Shot = "✕ " + err.Error()
		} else {
			r.Shot = "pane-graph-minimap.png"
		}
	})

	return r
}

// nodeContrast measures, as the graph draws them in its appearance, the
// flag and title colours of every flagged stage against the node's fill.
// Main thread.
func nodeContrast(g *ui.GraphPane, r *minimapResult) {
	pl := g.Plan()
	r.MinContrast = math.Inf(1)

	appkit.DrawAs(g.Canvas, func() {
		for _, st := range pl.Stages {
			flags := pl.Flags(st)
			if len(flags) == 0 {
				continue
			}

			fill, title, flag, ok := g.NodeInks(st.ID)
			if !ok {
				r.MinContrast, r.MinAt = 0, st.Name+": no inks"

				return
			}

			r.Flagged++

			for _, c := range []struct {
				what string
				ink  colorscale.RGB
			}{{"flag " + strconv.Quote(flags[0]), flag}, {"title", title}} {
				if v := colorscale.Contrast(c.ink, 1, fill); v < r.MinContrast {
					r.MinContrast, r.MinAt = v, st.Name+" "+c.what
				}
			}
		}
	})
}

// sendMouse delivers a left mouse event, or a mouse move, at p (view
// coordinates) to view, as the window would. Call on the main thread.
func sendMouse(view objc.ID, typ uint64, p objc.Point) {
	win := objc.Msg(view, "window")
	at := objc.Send[objc.Point](view, "convertPoint:toView:", p, objc.Nil)
	ev := objc.Msg(objc.Cls("NSEvent"),
		"mouseEventWithType:location:modifierFlags:timestamp:windowNumber:context:eventNumber:clickCount:pressure:",
		typ, at, uint64(0), float64(0), objc.Send[int64](win, "windowNumber"), objc.Nil, int64(0), int64(1), float32(1))

	sel := "mouseDown:"

	switch typ {
	case nsLeftMouseDragged:
		sel = "mouseDragged:"
	case nsMouseMoved: // tracking areas do not fire offscreen
		sel = "mouseMoved:"
	}

	objc.Msg(view, sel, ev)
}

func minimapChecks(rep *Report, r minimapResult) {
	near := func(a, b plan.Point) bool {
		return math.Abs(a.X-b.X) <= minimapTolerance && math.Abs(a.Y-b.Y) <= minimapTolerance
	}

	rep.check("graph-minimap-visibility", r.Err == "" && !r.FitShown && r.ZoomOverflow && r.ZoomShown,
		"%d nodes; shown when the graph fits: %v; at 2× overflows %v, shown %v %s",
		r.Nodes, r.FitShown, r.ZoomOverflow, r.ZoomShown, r.Err)
	rep.check("graph-minimap-click", r.Geo.Scale > 0 && near(r.ClickGot, r.ClickWant) && (r.ClickWant.X > 0 || r.ClickWant.Y > 0),
		"click over the last stage: origin %+v, want %+v (scale %.3f)", r.ClickGot, r.ClickWant, r.Geo.Scale)
	rep.check("graph-minimap-drag", near(r.DragGot, r.DragWant) && !near(r.DragGot, r.ClickGot),
		"drag to the first stage: origin %+v, want %+v", r.DragGot, r.DragWant)
	rep.check("graph-node-contrast", r.Flagged > 0 && r.MinContrast >= graphTextContrast-contrastSlack,
		"%d flagged stages; lowest text contrast %.2f:1 (%s), want ≥ %.1f", r.Flagged, r.MinContrast, r.MinAt, graphTextContrast)
	rep.check("graph-copy-image", r.Copy.ok(), "%s", r.Copy)
	rep.check("graph-minimap-screenshot", r.Shot != "" && !strings.HasPrefix(r.Shot, "✕"), "%s", r.Shot)
}
