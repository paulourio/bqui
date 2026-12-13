//go:build darwin

package ui

import (
	"slices"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/dag"
	"github.com/paulourio/bqui/internal/lineage"
	"github.com/paulourio/bqui/internal/lineageview"
	"github.com/paulourio/bqui/internal/objc"
)

// lineageInks are the canvas colours, resolved once per Draw for the
// drawing appearance.
type lineageInks struct {
	label, secondary, tertiary, separator, accent  objc.ID
	fill, tempFill, resultFill, cteFill, badgeFill objc.ID
	window                                         objc.ID
	variable, varFill                              objc.ID // script variables: their edges and border, their fill
}

func newLineageInks() lineageInks {
	accent := appkit.SystemColor("controlAccentColor")

	return lineageInks{
		label:      appkit.SystemColor("labelColor"),
		secondary:  appkit.SystemColor("secondaryLabelColor"),
		tertiary:   appkit.SystemColor("tertiaryLabelColor"),
		separator:  appkit.SystemColor("separatorColor"),
		accent:     accent,
		fill:       appkit.SystemColor("controlBackgroundColor"),
		tempFill:   appkit.Blend(appkit.SystemColor("controlBackgroundColor"), accent, 0.12),
		resultFill: appkit.Blend(appkit.SystemColor("controlBackgroundColor"), appkit.SystemColor("systemGreenColor"), 0.15),
		cteFill:    appkit.Blend(appkit.SystemColor("controlBackgroundColor"), appkit.SystemColor("systemPurpleColor"), 0.08),
		badgeFill:  appkit.SystemColor("quaternaryLabelColor"),
		window:     appkit.SystemColor("windowBackgroundColor"),
		variable:   appkit.SystemColor("systemOrangeColor"),
		varFill:    appkit.Blend(appkit.SystemColor("controlBackgroundColor"), appkit.SystemColor("systemOrangeColor"), 0.14),
	}
}

// Dash patterns, in points at the default interface size.
var (
	lineageFrameDash   = []float64{5, 3}
	lineageVersionDash = []float64{4, 3}
	lineageDynamicDash = []float64{2, 3}
)

// lineageFonts are the canvas fonts at the current interface size.
type lineageFonts struct{ title, detail, badge objc.ID }

func newLineageFonts() lineageFonts {
	return lineageFonts{
		title:  appkit.UIFont(lineageview.TitleSize, appkit.WeightSemibold, false),
		detail: appkit.UIFont(lineageview.DetailSize, appkit.WeightRegular, false),
		badge:  appkit.UIFont(lineageview.BadgeSize, appkit.WeightMedium, false),
	}
}

// Draw implements appkit.CanvasHandler: the part of the graph AppKit
// asks for (everything while copying an image), groups, then routes,
// then leaves, each depth in index order (lineageview.PaintList). That
// part is not only the visible one: AppKit draws ahead of a scroll and
// shows what it kept when the view scrolls there.
func (p *LineagePane) Draw(bounds appkit.Rect) {
	if p.scene == nil || p.lay == nil {
		return
	}

	dirty := bounds
	if !p.drawAll {
		dirty = appkit.DirtyRect(p.Canvas)
	}

	lineageview.PaintList(p.scene, p.lay, dag.Rect{X: dirty.Origin.X, Y: dirty.Origin.Y, W: dirty.Size.Width, H: dirty.Size.Height}, &p.paint)

	m := p.ctl.metrics
	d := lineageDrawer{
		p: p, sc: p.scene, lay: p.lay, m: m, g: lineageview.GeomAt(m.Scale),
		ink: newLineageInks(), font: newLineageFonts(),
		text: p.drawAll || lineageview.ShowText(objc.Send[float64](p.Scroll, "magnification"), m.Scale),
		sel:  p.selected(),
	}
	d.frameDash, d.versionDash, d.dynamicDash = d.scaled(lineageFrameDash), d.scaled(lineageVersionDash), d.scaled(lineageDynamicDash)

	for _, i := range p.paint.Groups {
		d.group(i)
	}

	for _, k := range p.paint.Routes {
		d.route(p.lay.Routes[k])
	}

	for _, i := range p.paint.Leaves {
		d.leaf(i)
	}

	// The job tree picked a statement: the rest of the graph fades under
	// a veil and its box is drawn again over it.
	if i := p.focusedElem(); i >= 0 {
		appkit.FillRect(dirty, appkit.WithAlpha(d.ink.window, lineageDimAlpha))

		if slices.Contains(p.paint.Groups, i) {
			d.group(i)
		} else {
			d.leaf(i)
		}
	}
}

// lineageDimAlpha is how opaque the veil over the rest of the graph is
// while the job tree picks a statement.
const lineageDimAlpha = 0.6

// focusedElem is the element of the box the job tree's pick selected, or
// -1 when none is (the user selected something else since, too).
func (p *LineagePane) focusedElem() int32 {
	if p.scene == nil || p.focusKey == 0 || p.selected() != p.focusKey {
		return -1
	}

	return p.scene.Index(p.focusKey)
}

// Dimmed reports whether the graph is dimmed around a picked statement's
// box (smoke checks).
func (p *LineagePane) Dimmed() bool { return p.focusedElem() >= 0 }

// lineageDrawer draws one Draw call's elements.
type lineageDrawer struct {
	p    *LineagePane
	sc   *lineageview.Scene
	lay  *dag.Layout
	m    lineageview.Metrics
	g    lineageview.Geom
	ink  lineageInks
	font lineageFonts
	text bool   // labels are big enough to read
	sel  uint64 // the selected element's key, read once per Draw

	// Dash patterns at the interface scale, made once per Draw.
	frameDash, versionDash, dynamicDash []float64
}

func rect(r dag.Rect) appkit.Rect { return appkit.MakeRect(r.X, r.Y, r.W, r.H) }

// scaled is a dash pattern at the interface scale.
func (d *lineageDrawer) scaled(dash []float64) []float64 {
	out := make([]float64, len(dash))
	for i, v := range dash {
		out[i] = v * d.m.Scale
	}

	return out
}

// group draws a frame, a lane or an expanded box with its title bar.
func (d *lineageDrawer) group(i int32) {
	r := d.lay.Rects[i]
	title := d.sc.Title(i, d.p.names)

	switch {
	case d.sc.IsLane(i):
		appkit.StrokeRoundedRectDash(rect(r), 0, 1, d.ink.tertiary, d.frameDash)
		d.title(r, title, d.ink.secondary, 0)
	case d.sc.IsFrame(i):
		appkit.StrokeRoundedRectDash(rect(r), d.g.Radius, 1.25, d.ink.secondary, d.frameDash)
		d.title(r, title, d.ink.secondary, 0)
	default: // an expanded box
		appkit.FillRoundedRect(rect(r), d.g.Radius, appkit.WithAlpha(d.ink.fill, 0.6))
		d.outline(i, r, 1, d.ink.separator)
		d.disclosure(r, "▾")
		d.title(r, title, d.ink.label, d.g.Disclosure)
	}
}

// leaf draws a table, temp table, collapsed box, CTE, result or fold
// node.
func (d *lineageDrawer) leaf(i int32) {
	r := d.lay.Rects[i]
	n := d.sc.Node(i)

	if n == nil { // an empty frame
		d.group(i)

		return
	}

	radius, fill, border, width := d.g.Radius, d.ink.fill, d.ink.separator, 1.0
	var dash []float64

	switch n.Kind {
	case lineage.KindTemp:
		fill = d.ink.tempFill
	case lineage.KindTable:
		if n.Flags&lineage.FlagWritten != 0 {
			border, width = d.ink.label, 2
		}
	case lineage.KindResult:
		radius, fill = r.H/2, d.ink.resultFill
	case lineage.KindVar: // a capsule, like a result, in the variable colour
		radius, fill, border = r.H/2, d.ink.varFill, d.ink.variable
	case lineage.KindCTE, lineage.KindFinal:
		fill = d.ink.cteFill
	case lineage.KindDynamic:
		fill, border, dash = d.ink.window, d.ink.tertiary, d.dynamicDash
	case lineage.KindBox:
		if n.Op == lineage.OpCondition {
			dash = d.dynamicDash
		}
	default: // fold nodes
		border = d.ink.tertiary
	}

	appkit.FillRoundedRect(rect(r), radius, fill)

	if key := d.sc.Key(i); key != 0 && d.sel == key {
		border, width = d.ink.accent, 2.5
	}

	appkit.StrokeRoundedRectDash(rect(r), radius, width, border, dash)

	inset := 0.0
	if d.sc.IsBox(i) {
		d.disclosure(r, "▸")
		inset = d.g.Disclosure
	}

	color := d.ink.label
	if n.Kind == lineage.KindDynamic || n.Kind == lineage.KindMore || n.Kind == lineage.KindMoreTables {
		color = d.ink.secondary
	}

	right := d.badges(r, lineageview.Badges(n))

	if int(i) < len(d.p.paint.Back) && d.p.paint.Back[i] && d.text {
		pill := rect(lineageview.BackBadge(r, d.g, d.m))
		appkit.FillRoundedRect(pill, pill.Size.Height/2, d.ink.window)
		appkit.StrokeRoundedRect(pill, pill.Size.Height/2, 1, d.ink.separator)
		appkit.DrawTextAligned("↻", pill, d.font.badge, d.ink.secondary, appkit.AlignCenter)
	}
	d.titleIn(r, d.sc.Title(i, d.p.names), color, inset, right)

	if detail := lineageview.Detail(d.sc, i, d.p.ctes()); detail != "" && d.text {
		x := r.X + d.g.PadX + inset
		appkit.DrawText(detail, appkit.MakeRect(x, r.Y+d.g.PadY+d.m.Title.Line, r.X+r.W-d.g.PadX-x, d.m.Detail.Line), d.font.detail, d.ink.secondary)
	}
}

// outline strokes element i's border, in the accent when selected.
func (d *lineageDrawer) outline(i int32, r dag.Rect, width float64, color objc.ID) {
	if d.sel != 0 && d.sel == d.sc.Key(i) {
		width, color = 2.5, d.ink.accent
	}

	appkit.StrokeRoundedRect(rect(r), d.g.Radius, width, color)
}

// disclosure draws ▸ or ▾ at the start of r's title line.
func (d *lineageDrawer) disclosure(r dag.Rect, mark string) {
	if d.text {
		appkit.DrawText(mark, appkit.MakeRect(r.X+d.g.PadX/2, r.Y+d.g.PadY, d.g.Disclosure, d.m.Title.Line), d.font.title, d.ink.secondary)
	}
}

// title draws a group's title at the top of r, after inset.
func (d *lineageDrawer) title(r dag.Rect, s string, color objc.ID, inset float64) {
	d.titleIn(r, s, color, inset, r.X+r.W-d.g.PadX)
}

// titleIn draws a title from r's left padding plus inset to right.
func (d *lineageDrawer) titleIn(r dag.Rect, s string, color objc.ID, inset, right float64) {
	if !d.text {
		return
	}

	x := r.X + d.g.PadX + inset
	appkit.DrawText(s, appkit.MakeRect(x, r.Y+d.g.PadY, max(right-x, 0), d.m.Title.Line), d.font.title, color)
}

// badges draws badge pills right-aligned on r's title line and returns
// where the title must end.
func (d *lineageDrawer) badges(r dag.Rect, badges []string) float64 {
	right := r.X + r.W - d.g.PadX

	for _, badge := range slices.Backward(badges) {
		w := d.m.Badge.Width(badge) + 2*d.g.PadY
		x := right - w
		pill := appkit.MakeRect(x, r.Y+d.g.PadY, w, d.m.Title.Line)

		if d.text {
			appkit.FillRoundedRect(pill, d.m.Title.Line/2, d.ink.badgeFill)
			appkit.DrawTextAligned(badge, pill, d.font.badge, d.ink.secondary, appkit.AlignCenter)
		}

		right = x - d.g.BadgeGap
	}

	return right
}

// route draws one edge: a curve with an arrow head, dashed for table
// versions, dynamic statements and script variables (in the variable
// colour), an elbow outside the lanes between sibling lanes.
func (d *lineageDrawer) route(rt dag.Route) {
	color, width := d.ink.tertiary, 1.25
	var dash []float64

	a, b := rt.A, rt.B

	switch lineageview.EdgeStyle(d.sc, rt) {
	case lineageview.Version:
		dash = d.versionDash
	case lineageview.Dynamic:
		color, dash = d.ink.secondary, d.dynamicDash
	case lineageview.Variable:
		color, dash = d.ink.variable, d.versionDash
	case lineageview.Lane:
		// Half the frame inset: LaneElbow's run stays inside the frame PaintList culls to.
		pts := lineageview.LaneElbow(d.sc, d.lay, rt, d.g.Inset/2)
		appkit.StrokePolyline(d.points(pts), width, color, d.frameDash)
		d.arrow(b, color)

		return
	case lineageview.Plain:
	}

	d.p.pts = lineageview.Curve(a, b, d.lay.Dir, d.p.pts[:0])
	appkit.StrokePolyline(d.points(d.p.pts), width, color, dash)
	d.arrow(b, color)
}

func (d *lineageDrawer) arrow(b dag.Point, color objc.ID) {
	head := lineageview.Arrow(b, d.lay.Dir, 5*d.m.Scale)
	appkit.StrokePolyline(d.points(head[:]), 1.25, color, nil)
}

// points converts layout points to AppKit points into the pane's reused
// buffer; the result is valid until the next call.
func (d *lineageDrawer) points(pts []dag.Point) []appkit.Point {
	out := d.p.apts[:0]
	for _, p := range pts {
		out = append(out, appkit.Point{X: p.X, Y: p.Y})
	}

	d.p.apts = out

	return out
}

// selected is the selected element's key, 0 for none.
func (p *LineagePane) selected() uint64 {
	if p.ctl.doc == "" {
		return 0
	}

	return p.views().Get(p.ctl.doc).Selected
}

// ctes are each box's CTE counts for the scene on the canvas.
func (p *LineagePane) ctes() []int32 {
	if p.cteScene != p.scene {
		p.cteCount, p.cteScene = lineageview.CTECounts(p.scene), p.scene
	}

	return p.cteCount
}

// views are this surface's view states.
func (p *LineagePane) views() *lineageview.Views { return p.ctl.viewsOf(p) }
