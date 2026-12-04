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

// graphMinimap is the execution graph's overview: the whole graph scaled
// down, with the visible area outlined. It shows only while the graph does
// not fit the pane; clicking or dragging in it moves the view there.
type graphMinimap struct {
	g    *GraphPane
	View objc.ID
	// w and h size the view to the scaled graph.
	w, h objc.ID
	geo  plan.Minimap
}

func newGraphMinimap(g *GraphPane) *graphMinimap {
	m := &graphMinimap{g: g}
	m.View = appkit.NewCanvas(m)
	appkit.SetIdentifier(m.View, "graph-minimap")
	appkit.UseAutoLayout(m.View)
	objc.Msg(g.View, "addSubview:", m.View)

	m.w = appkit.EqualConst(appkit.Anchor(m.View, "widthAnchor"), minimapMaxW)
	m.h = appkit.EqualConst(appkit.Anchor(m.View, "heightAnchor"), minimapMaxH)
	appkit.Activate(
		appkit.Equal(appkit.Anchor(m.View, "trailingAnchor"), appkit.Anchor(g.View, "trailingAnchor"), -minimapInset),
		appkit.Equal(appkit.Anchor(m.View, "bottomAnchor"), appkit.Anchor(g.View, "bottomAnchor"), -minimapInset),
		m.w, m.h,
	)
	appkit.SetHidden(m.View, true)

	appkit.OnScrollChange(g.Scroll, m.update)

	return m
}

// update sizes the overview for the layout and the pane, shows it while
// the graph overflows the pane, and redraws its outline of the visible
// area (scrolls, magnification, resizes).
func (m *graphMinimap) update() {
	l := m.g.layout
	pane := objc.Send[appkit.Rect](m.g.View, "bounds").Size
	boxW := min(minimapMaxW, minimapMaxShare*pane.Width)
	boxH := min(minimapMaxH, minimapMaxTall*pane.Height)

	m.geo = plan.Minimap{}
	if boxW >= minimapMinBox && boxH >= minimapMinBox {
		m.geo = plan.NewMinimap(l.Width, l.Height, boxW, boxH, minimapPad)
	}

	show := m.g.plan != nil && m.geo.Scale > 0 && plan.Overflows(l.Width, l.Height, m.visible())

	appkit.SetHidden(m.View, !show)

	if !show {
		return
	}

	// This runs while the pane lays out (frame notifications): resize the
	// overview on the next turn of the loop.
	if w, h := m.geo.Width, m.geo.Height; objc.Send[float64](m.w, "constant") != w || objc.Send[float64](m.h, "constant") != h {
		m.g.post(func() {
			objc.Msg(m.w, "setConstant:", w)
			objc.Msg(m.h, "setConstant:", h)
		})
	}

	appkit.SetNeedsDisplay(m.View)
}

// visible is the graph area the pane shows, in graph coordinates.
func (m *graphMinimap) visible() plan.Rect {
	r := objc.Send[appkit.Rect](m.g.Scroll, "documentVisibleRect")

	return plan.Rect{X: r.Origin.X, Y: r.Origin.Y, W: r.Size.Width, H: r.Size.Height}
}

// Draw implements appkit.CanvasHandler.
func (m *graphMinimap) Draw(bounds appkit.Rect) {
	g := m.g
	if g.plan == nil || m.geo.Scale <= 0 {
		return
	}

	appkit.FillRoundedRect(bounds, minimapRadius, appkit.WithAlpha(appkit.SystemColor("windowBackgroundColor"), 0.92))
	appkit.StrokeRoundedRect(bounds, minimapRadius, 1, appkit.SystemColor("separatorColor"))

	edge := appkit.SystemColor("tertiaryLabelColor")
	for _, e := range g.layout.Edges {
		appkit.StrokeCurve(appkit.Point(m.geo.ToMap(e.A)), appkit.Point(m.geo.ToMap(e.B)), 0.75, edge)
	}

	pal := g.palette()
	maxSlot := float64(max(g.plan.MaxSlotMs(), 1))

	for _, st := range g.plan.Stages {
		n, ok := g.layout.Nodes[st.ID]
		if !ok { // left out of the layout at its node cap
			continue
		}

		r := m.geo.ToMapRect(plan.Rect{X: n.X, Y: n.Y, W: g.layout.NodeW, H: g.layout.NodeH})
		appkit.FillRoundedRect(mapRect(r), 1.5, ink(pal.fill(slotShare(st.SlotMs, maxSlot))))
	}

	accent := appkit.SystemColor("controlAccentColor")
	v := mapRect(m.geo.Viewport(m.visible()))
	appkit.FillRoundedRect(v, 2, appkit.WithAlpha(accent, 0.15))
	appkit.StrokeRoundedRect(v, 2, 1, accent)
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
	appkit.ScrollDocumentTo(m.g.Scroll, appkit.Point(m.geo.PanTo(plan.Point(p), v.W, v.H)))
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
