//go:build darwin

package smoke

import (
	"math"
	"slices"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/dag"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/ui"
)

// lineageCanvasResult captures how the Lineage tab's canvas fills its
// view: the graph centred across its layers, the background past a
// small graph taking right clicks, and a node below the fold drawn when
// AppKit draws ahead of a scroll.
type lineageCanvasResult struct {
	// Centring at lineageCanvasZoom, per direction: the graph's centre
	// minus the view's centre across the layers, and whether the graph
	// fits the view on that axis (otherwise there is nothing to centre).
	// TBZoom and LRZoom are the magnifications measured at.
	TBOff, LROff   float64
	TBZoom, LRZoom float64
	TBFits         bool
	LRFits         bool
	// The background on the view's right, past the graph: the view a
	// click there reaches, and the menu a right click opens.
	BackgroundHit  bool // a point off every node was found
	HitCanvas      bool
	BackgroundMenu []string
	// <Result> below the fold at lineageCanvasDeep: whether it was out of
	// view, and whether rendering its rect offscreen paints it.
	ResultHidden, ResultPainted bool
	Err                         string
}

// Magnifications of the canvas checks: one where the script's graph is
// narrower than the tab, one where <Result> is below the fold.
const (
	lineageCanvasZoom = 0.5
	lineageCanvasDeep = 2.0
	// lineageFitShare is the share of the view the graph may span across
	// its layers when lineageFitZoom lowers the magnification.
	lineageFitShare = 0.9
)

// lineageCanvas measures the canvas in both directions and restores the
// direction and magnification it found.
func lineageCanvas(s *ui.Shell, r *lineageCanvasResult) {
	var (
		dir dag.Dir
		mag float64
	)

	onMain(func() {
		p := s.Lineage()
		dir, mag = s.LineageDir(), objc.Send[float64](p.Scroll, "magnification")

		objc.Msg(p.Scroll, "setMagnification:", lineageCanvasZoom)
	})

	for _, d := range []dag.Dir{dag.TopToBottom, dag.LeftToRight} {
		if !lineageCanvasDir(s, d) {
			r.Err = "no layout in direction " + lineageDirLabel(d)

			break
		}

		var zoom float64

		onMain(func() { zoom = lineageFitZoom(s.Lineage()) })
		onMain(func() {
			off, fits := lineageCentring(s.Lineage())
			if d == dag.TopToBottom {
				r.TBOff, r.TBFits, r.TBZoom = off, fits, zoom
				lineageBackground(s.Lineage(), r)
			} else {
				r.LROff, r.LRFits, r.LRZoom = off, fits, zoom
			}
		})
	}

	lineageCanvasDir(s, dag.TopToBottom)
	onMain(func() { lineageBelowFold(s.Lineage(), r) })
	lineageCanvasDir(s, dir)

	onMain(func() {
		p := s.Lineage()
		objc.Msg(p.Scroll, "setMagnification:", mag)
		appkit.ScrollDocumentTo(p.Scroll, appkit.Point{})
	})
}

func lineageDirLabel(d dag.Dir) string {
	if d == dag.TopToBottom {
		return "top to bottom"
	}

	return "left to right"
}

// lineageCanvasDir lays the graph out in direction d and waits for it.
func lineageCanvasDir(s *ui.Shell, d dag.Dir) bool {
	onMain(func() { s.SetLineageDir(d) })

	return waitMain(loadTimeout, func() bool {
		lay := s.Lineage().Layout()

		return lay != nil && lay.Dir == d
	})
}

// lineageFitZoom sets the magnification to lineageCanvasZoom, or lower,
// down to the view's minimum, when the graph across its layers would
// span more than lineageFitShare of the view, and returns the
// magnification set. The job tree beside the tabs can leave the tab too
// narrow for the graph at lineageCanvasZoom.
func lineageFitZoom(p *ui.LineagePane) float64 {
	lay := p.Layout()
	frame := objc.Send[appkit.Rect](objc.Msg(p.Scroll, "contentView"), "frame")

	across, room := lay.Width, frame.Size.Width
	if lay.Dir == dag.LeftToRight {
		across, room = lay.Height, frame.Size.Height
	}

	mag := lineageCanvasZoom
	if across > 0 && across*mag > lineageFitShare*room {
		mag = max(lineageFitShare*room/across, objc.Send[float64](p.Scroll, "minMagnification"))
	}

	objc.Msg(p.Scroll, "setMagnification:", mag)

	return mag
}

// lineageCentring is the graph's centre minus the view's centre across
// the layers (horizontally top to bottom, vertically left to right), in
// view points, and whether the graph fits the view on that axis.
func lineageCentring(p *ui.LineagePane) (off float64, fits bool) {
	lay := p.Layout()
	clip := objc.Msg(p.Scroll, "contentView")
	view := objc.Send[appkit.Rect](clip, "bounds")
	mid := objc.Send[appkit.Point](clip, "convertPoint:fromView:", appkit.Point{X: lay.Width / 2, Y: lay.Height / 2}, p.Canvas)

	if lay.Dir == dag.TopToBottom {
		return mid.X - (view.Origin.X + view.Size.Width/2), lay.Width < view.Size.Width
	}

	return mid.Y - (view.Origin.Y + view.Size.Height/2), lay.Height < view.Size.Height
}

// lineageBackground finds a point on the view's right edge off every
// node and records what a click and a right click there reach.
func lineageBackground(p *ui.LineagePane, r *lineageCanvasResult) {
	lay := p.Layout()
	clip := objc.Msg(p.Scroll, "contentView")
	view := objc.Send[appkit.Rect](clip, "bounds")

	for y := view.Origin.Y + 10; y < view.Origin.Y+view.Size.Height-10; y += 10 {
		at := appkit.Point{X: view.Origin.X + view.Size.Width - 24, Y: y}
		inCanvas := objc.Send[appkit.Point](p.Canvas, "convertPoint:fromView:", at, clip)

		if lay.Hit(dag.Point{X: inCanvas.X, Y: inCanvas.Y}) >= 0 {
			continue
		}

		r.BackgroundHit = true
		inPane := objc.Send[appkit.Point](p.View, "convertPoint:fromView:", at, clip)
		r.HitCanvas = objc.Msg(p.Scroll, "hitTest:", inPane) == p.Canvas
		r.BackgroundMenu = enabledTitles(appkit.CanvasMenu(p.Canvas, inCanvas))

		return
	}
}

// lineageBelowFold zooms in, scrolls to the top and renders <Result>'s
// rect offscreen, as AppKit does when it draws ahead of a scroll.
func lineageBelowFold(p *ui.LineagePane, r *lineageCanvasResult) {
	objc.Msg(p.Scroll, "setMagnification:", lineageCanvasDeep)
	appkit.ScrollDocumentTo(p.Scroll, appkit.Point{})

	sc, lay := p.Scene(), p.Layout()
	i := sceneElem(sc, "<Result>")

	if i < 0 {
		r.Err = "no <Result> node"

		return
	}

	res := lay.Rects[i]
	vis := objc.Send[appkit.Rect](p.Scroll, "documentVisibleRect")
	r.ResultHidden = res.Y >= vis.Origin.Y+vis.Size.Height || res.X >= vis.Origin.X+vis.Size.Width

	painted, err := appkit.ViewPaints(p.Canvas, appkit.MakeRect(res.X+2, res.Y+2, res.W-4, res.H-4))
	if err != nil {
		r.Err = err.Error()
	}

	r.ResultPainted = painted
}

func lineageCanvasChecks(rep *Report, r lineageCanvasResult) {
	rep.check("lineage-centred", r.Err == "" && r.TBFits && r.LRFits && math.Abs(r.TBOff) <= 1 && math.Abs(r.LROff) <= 1,
		"top to bottom at %.2f×: %.1f pt off the centre (fits %v); left to right at %.2f×: %.1f pt (fits %v) %s",
		r.TBZoom, r.TBOff, r.TBFits, r.LRZoom, r.LROff, r.LRFits, r.Err)
	rep.check("lineage-background-menu", r.BackgroundHit && r.HitCanvas && slices.Contains(r.BackgroundMenu, "Expand All"),
		"background point found %v; a click there reaches the canvas %v; its menu %q", r.BackgroundHit, r.HitCanvas, r.BackgroundMenu)
	rep.check("lineage-below-fold", r.ResultHidden && r.ResultPainted,
		"at %.1f×, <Result> out of view %v and painted offscreen %v %s", lineageCanvasDeep, r.ResultHidden, r.ResultPainted, r.Err)
}
