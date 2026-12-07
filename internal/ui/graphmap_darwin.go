//go:build darwin

package ui

import (
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/plan"
)

// Minimap box: at most this size and these shares of the pane, inset from
// its bottom-trailing corner; hidden when the pane leaves less than
// minimapMinBox.
const (
	minimapMaxW     = 200.0
	minimapMaxH     = 140.0
	minimapMaxShare = 0.3 // of the pane's width
	minimapMaxTall  = 0.4 // of the pane's height
	minimapMinBox   = 40.0
	minimapPad      = 6.0
	minimapInset    = 12.0
	minimapRadius   = 6.0
)

// minimapSource is a graph pane the overview draws: the Execution graph
// and the lineage graph.
type minimapSource interface {
	// docSize is the drawing's size; ok is false when there is nothing to
	// draw.
	docSize() (w, h float64, ok bool)
	// drawOverview draws the graph scaled down by geo, inside Draw.
	drawOverview(geo plan.Minimap)
}

// graphMinimap is a graph's overview: the whole graph scaled down, with
// the visible area outlined. It shows only while the graph does not fit
// the pane; clicking or dragging in it moves the view there.
type graphMinimap struct {
	src          minimapSource
	pane, scroll objc.ID
	post         func(func())
	View         objc.ID
	// w and h size the view to the scaled graph.
	w, h objc.ID
	geo  plan.Minimap
}

// newGraphMinimap adds the overview of src to pane, whose scroll view
// scroll shows the graph; post is the window's main-thread dispatch.
func newGraphMinimap(src minimapSource, pane, scroll objc.ID, post func(func()), id string) *graphMinimap {
	m := &graphMinimap{src: src, pane: pane, scroll: scroll, post: post}
	m.View = appkit.NewCanvas(m)
	appkit.SetIdentifier(m.View, id)
	appkit.UseAutoLayout(m.View)
	objc.Msg(pane, "addSubview:", m.View)

	m.w = appkit.EqualConst(appkit.Anchor(m.View, "widthAnchor"), minimapMaxW)
	m.h = appkit.EqualConst(appkit.Anchor(m.View, "heightAnchor"), minimapMaxH)
	appkit.Activate(
		appkit.Equal(appkit.Anchor(m.View, "trailingAnchor"), appkit.Anchor(pane, "trailingAnchor"), -minimapInset),
		appkit.Equal(appkit.Anchor(m.View, "bottomAnchor"), appkit.Anchor(pane, "bottomAnchor"), -minimapInset),
		m.w, m.h,
	)
	appkit.SetHidden(m.View, true)

	appkit.OnScrollChange(scroll, m.update)

	return m
}

// update sizes the overview for the layout and the pane, shows it while
// the graph overflows the pane, and redraws its outline of the visible
// area (scrolls, magnification, resizes).
func (m *graphMinimap) update() {
	w, h, ok := m.src.docSize()
	pane := objc.Send[appkit.Rect](m.pane, "bounds").Size
	boxW := min(minimapMaxW, minimapMaxShare*pane.Width)
	boxH := min(minimapMaxH, minimapMaxTall*pane.Height)

	m.geo = plan.Minimap{}
	if ok && boxW >= minimapMinBox && boxH >= minimapMinBox {
		m.geo = plan.NewMinimap(w, h, boxW, boxH, minimapPad)
	}

	show := ok && m.geo.Scale > 0 && plan.Overflows(w, h, m.visible())

	appkit.SetHidden(m.View, !show)

	if !show {
		return
	}

	// This runs while the pane lays out (frame notifications): resize the
	// overview on the next turn of the loop.
	if w, h := m.geo.Width, m.geo.Height; objc.Send[float64](m.w, "constant") != w || objc.Send[float64](m.h, "constant") != h {
		m.post(func() {
			objc.Msg(m.w, "setConstant:", w)
			objc.Msg(m.h, "setConstant:", h)
		})
	}

	appkit.SetNeedsDisplay(m.View)
}

// visible is the graph area the pane shows, in graph coordinates.
func (m *graphMinimap) visible() plan.Rect {
	r := objc.Send[appkit.Rect](m.scroll, "documentVisibleRect")

	return plan.Rect{X: r.Origin.X, Y: r.Origin.Y, W: r.Size.Width, H: r.Size.Height}
}

// Draw implements appkit.CanvasHandler.
func (m *graphMinimap) Draw(bounds appkit.Rect) {
	if _, _, ok := m.src.docSize(); !ok || m.geo.Scale <= 0 {
		return
	}

	appkit.FillRoundedRect(bounds, minimapRadius, appkit.WithAlpha(appkit.SystemColor("windowBackgroundColor"), 0.92))
	appkit.StrokeRoundedRect(bounds, minimapRadius, 1, appkit.SystemColor("separatorColor"))
	m.src.drawOverview(m.geo)

	accent := appkit.SystemColor("controlAccentColor")
	v := mapRect(m.geo.Viewport(m.visible()))
	appkit.FillRoundedRect(v, 2, appkit.WithAlpha(accent, 0.15))
	appkit.StrokeRoundedRect(v, 2, 1, accent)
}

// docSize implements minimapSource.
func (g *GraphPane) docSize() (w, h float64, ok bool) {
	return g.layout.Width, g.layout.Height, g.plan != nil
}

// drawOverview implements minimapSource: edges, then nodes filled with
// their heat colour (share, as the graph draws them); data sources with
// the idle fill and a separator outline.
func (g *GraphPane) drawOverview(geo plan.Minimap) {
	edge := appkit.SystemColor("tertiaryLabelColor")
	for _, e := range g.layout.Edges {
		appkit.StrokeCurve(appkit.Point(geo.ToMap(e.A)), appkit.Point(geo.ToMap(e.B)), 0.75, edge)
	}

	pal := g.palette()
	sep := appkit.SystemColor("separatorColor")

	for _, n := range g.layout.Nodes {
		r := mapRect(geo.ToMapRect(plan.Rect{X: n.X, Y: n.Y, W: n.W, H: n.H}))
		appkit.FillRoundedRect(r, 1.5, ink(pal.fill(g.share(n.ID))))

		if n.Table >= 0 {
			appkit.StrokeRoundedRect(r, 1.5, 0.5, sep)
		}
	}
}

// MouseDown implements appkit.CanvasHandler: centers the view on p.
func (m *graphMinimap) MouseDown(p appkit.Point) { m.panTo(p) }

// MouseDragged implements appkit.CanvasDragHandler.
func (m *graphMinimap) MouseDragged(p appkit.Point) { m.panTo(p) }

func (m *graphMinimap) panTo(p appkit.Point) {
	if m.geo.Scale <= 0 {
		return
	}

	v := m.visible()
	appkit.ScrollDocumentTo(m.scroll, appkit.Point(m.geo.PanTo(plan.Point(p), v.W, v.H)))
}

func mapRect(r plan.Rect) appkit.Rect { return appkit.MakeRect(r.X, r.Y, r.W, r.H) }

// MinimapView is the overview's view (smoke checks).
func (g *GraphPane) MinimapView() objc.ID { return g.minimap.View }

// MinimapShown reports whether the overview is on screen (smoke checks).
func (g *GraphPane) MinimapShown() bool { return !objc.Send[bool](g.minimap.View, "isHidden") }

// Minimap returns the overview's geometry (smoke checks).
func (g *GraphPane) Minimap() plan.Minimap { return g.minimap.geo }

// VisibleRect is the graph area the pane shows (smoke checks).
func (g *GraphPane) VisibleRect() plan.Rect { return g.minimap.visible() }
