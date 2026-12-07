//go:build darwin

package ui

import (
	"slices"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/dag"
	"github.com/paulourio/bqui/internal/lineage"
	"github.com/paulourio/bqui/internal/lineageview"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/plan"
)

// Lineage canvas zoom bounds (docs/lineage.md, Interaction).
const (
	lineageMinZoom = 0.2
	lineageMaxZoom = 2.0
)

// LineagePane draws one lineage surface: the Lineage tab, or the lineage
// window. It shows what its lineageCtl applies, and sends clicks and
// menu commands back to it.
type LineagePane struct {
	View   objc.ID
	Canvas objc.ID
	Scroll objc.ID
	// Copy copies the whole graph as an image; shown with a graph.
	Copy objc.ID
	// Window opens the lineage window (the tab only; Nil in the window).
	Window objc.ID

	ctl      *lineageCtl
	inWindow bool
	note     objc.ID
	banners  [lineageview.MaxBanners]objc.ID
	stack    objc.ID // the banners, over the graph's top-left
	// scrollTop places the graph's top: at the pane's top, or below the
	// banners while any is shown, so they never cover the first row.
	scrollTop objc.ID
	list      []lineageview.Banner
	minimap   *graphMinimap

	scene *lineageview.Scene
	lay   *dag.Layout
	names lineageview.Names // the table name detail lay was made for
	shown lineageview.Shown

	paint    lineageview.Paint
	pts      []dag.Point
	apts     []appkit.Point // pts converted for drawing
	cteCount []int32        // CTECounts of cteScene
	tip      string         // the canvas's tooltip
	cteScene *lineageview.Scene
	overview lineageview.Paint // the minimap's lists
	drawAll  bool              // CopyImage: draw everything, not only the visible part
	focusKey uint64            // the box focusLine selected (0: none)
	// mismatch says the open query has no statement box where the job
	// tree's picked statement starts.
	mismatch objc.ID
}

func newLineagePane(c *lineageCtl, inWindow bool) *LineagePane {
	p := &LineagePane{ctl: c, inWindow: inWindow}
	p.Canvas = appkit.NewCanvas(p)
	p.Scroll = appkit.MagnifyingScroll(p.Canvas, lineageMinZoom, lineageMaxZoom)
	p.note = appkit.SecondaryLabel(lineageview.Note(lineageview.Shown{}))

	p.View = appkit.NewView()
	appkit.UseAutoLayout(p.Scroll)
	objc.Msg(p.View, "addSubview:", p.Scroll)
	p.scrollTop = appkit.Equal(appkit.Anchor(p.Scroll, "topAnchor"), appkit.Anchor(p.View, "topAnchor"), 0)
	appkit.Activate(
		p.scrollTop,
		appkit.Equal(appkit.Anchor(p.Scroll, "leadingAnchor"), appkit.Anchor(p.View, "leadingAnchor"), 0),
		appkit.Equal(appkit.Anchor(p.Scroll, "trailingAnchor"), appkit.Anchor(p.View, "trailingAnchor"), 0),
		appkit.Equal(appkit.Anchor(p.Scroll, "bottomAnchor"), appkit.Anchor(p.View, "bottomAnchor"), 0),
	)
	appkit.AddCenteredWrapping(p.View, p.note, 16)

	p.mismatch = appkit.SecondaryLabel(lineageMismatch)
	appkit.UseAutoLayout(p.mismatch)
	objc.Msg(p.View, "addSubview:", p.mismatch)
	appkit.Activate(
		appkit.Equal(appkit.Anchor(p.mismatch, "leadingAnchor"), appkit.Anchor(p.View, "leadingAnchor"), minimapInset),
		appkit.Equal(appkit.Anchor(p.mismatch, "bottomAnchor"), appkit.Anchor(p.View, "bottomAnchor"), -minimapInset),
	)
	appkit.SetHidden(p.mismatch, true)

	p.minimap = newGraphMinimap(p, p.View, p.Scroll, c.s.main, "lineage-minimap")
	appkit.OnScrollChange(p.Scroll, p.fit)

	views := make([]objc.ID, 0, len(p.banners))

	for i := range p.banners {
		p.banners[i] = appkit.LinkButton(func() { p.bannerClicked(i) })
		appkit.UseAutoLayout(p.banners[i])
		appkit.SetHidden(p.banners[i], true)
		views = append(views, p.banners[i])
	}

	stack := appkit.VStack(2, 0, views...)
	appkit.UseAutoLayout(stack)
	objc.Msg(p.View, "addSubview:", stack)
	p.stack = stack

	p.Copy = appkit.IconButton(copyIcon, lineageCopyTip, p.CopyImage)
	objc.Msg(p.View, "addSubview:", p.Copy)
	appkit.Activate(
		appkit.Equal(appkit.Anchor(stack, "topAnchor"), appkit.Anchor(p.View, "topAnchor"), graphCopyInset),
		appkit.Equal(appkit.Anchor(stack, "leadingAnchor"), appkit.Anchor(p.View, "leadingAnchor"), minimapInset),
		appkit.Equal(appkit.Anchor(p.Copy, "topAnchor"), appkit.Anchor(p.View, "topAnchor"), graphCopyInset),
		appkit.Equal(appkit.Anchor(p.Copy, "trailingAnchor"), appkit.Anchor(p.View, "trailingAnchor"), -minimapInset),
	)
	appkit.SetHidden(p.Copy, true)

	if !inWindow {
		p.Window = appkit.IconButton(lineageWindowIcon, lineageWindowTip, c.openWindow)
		objc.Msg(p.View, "addSubview:", p.Window)
		appkit.Activate(
			appkit.Equal(appkit.Anchor(p.Window, "topAnchor"), appkit.Anchor(p.View, "topAnchor"), graphCopyInset),
			appkit.Equal(appkit.Anchor(p.Window, "trailingAnchor"), appkit.Anchor(p.Copy, "leadingAnchor"), -6),
		)
	}

	return p
}

// The tab's button that opens the lineage window.
var lineageWindowIcon = appkit.Icon{Symbol: "macwindow.on.rectangle"}

const lineageWindowTip = "Open Lineage in a Window"

// Copy Image's tooltip and the image's name in messages.
const (
	lineageCopyTip  = "Copy Lineage as Image"
	lineageCopyWhat = "lineage graph"
)

// show puts a new scene and its layout on the canvas, keeping the view's
// anchor at its offset and its magnification.
func (p *LineagePane) show(sc *lineageview.Scene, lay *dag.Layout, nm lineageview.Names, v *lineageview.View) {
	p.capture(v)
	p.scene, p.lay = sc, nil // captured: setLayout must not capture again with the old layout
	p.setLayout(lay, nm, v)
}

// setLayout lays the canvas out for lay (same scene), made with table
// names in detail nm, keeping the anchor where it was on screen.
func (p *LineagePane) setLayout(lay *dag.Layout, nm lineageview.Names, v *lineageview.View) {
	if p.lay != nil && p.scene != nil {
		p.capture(v)
	}

	p.lay, p.names = lay, nm

	if v.Mag > 0 && objc.Send[float64](p.Scroll, "magnification") != v.Mag {
		objc.Msg(p.Scroll, "setMagnification:", v.Mag)
	}

	p.fit()

	clip := objc.Send[appkit.Rect](objc.Msg(p.Scroll, "contentView"), "bounds").Size
	at := lineageview.Restore(p.scene, lay, v, clip.Width, clip.Height)
	appkit.ScrollDocumentTo(p.Scroll, appkit.Point{X: at.X, Y: at.Y})

	appkit.SetNeedsDisplay(p.Canvas)
	p.minimap.update()
}

// fit sizes the canvas to fill the view, so the background under the
// graph takes clicks and right clicks, and centres the graph across its
// layers by moving the canvas's bounds origin (lineageview.Fit): layout
// coordinates stay the canvas's own, for drawing, clicks and scrolling.
// It runs on each layout and whenever the view resizes or zooms.
func (p *LineagePane) fit() {
	if p.lay == nil {
		return
	}

	clip := objc.Send[appkit.Rect](objc.Msg(p.Scroll, "contentView"), "bounds").Size
	size, off := lineageview.Fit(p.lay.Width, p.lay.Height, clip.Width, clip.Height, p.lay.Dir)

	if f := objc.Send[appkit.Rect](p.Canvas, "frame").Size; f.Width != size.W || f.Height != size.H {
		appkit.SetFrameSize(p.Canvas, size.W, size.H)
	}

	appkit.SetBoundsOrigin(p.Canvas, appkit.Point{X: -off.X, Y: -off.Y})
}

// capture records the element at the visible area's top-left, the
// drawing edges in view and the magnification in v, so the next layout
// keeps them.
func (p *LineagePane) capture(v *lineageview.View) {
	if p.scene == nil || p.lay == nil {
		return
	}

	r := objc.Send[appkit.Rect](p.Scroll, "documentVisibleRect")
	v.Hold(p.scene, p.lay, dag.Rect{X: r.Origin.X, Y: r.Origin.Y, W: r.Size.Width, H: r.Size.Height})
	v.Mag = objc.Send[float64](p.Scroll, "magnification")
}

// chrome shows what goes around the graph: the grey of a stale graph,
// the banners, the note in place of an empty graph, the copy button.
func (p *LineagePane) chrome(sh lineageview.Shown) {
	p.shown = sh

	alpha := 1.0
	if sh.Stale {
		alpha = lineageStaleAlpha
	}

	appkit.SetAlpha(p.Canvas, alpha)

	note := lineageview.Note(sh)
	if p.scene == nil && note == "" {
		note = lineageview.Note(lineageview.Shown{})
	}

	objc.Msg(p.note, "setStringValue:", objc.String(note))
	appkit.SetHidden(p.note, note == "")
	appkit.SetHidden(p.Copy, p.lay == nil || note != "")

	p.list = lineageview.Banners(sh)
	for i, b := range p.banners {
		if i < len(p.list) {
			appkit.SetLinkTitle(b, p.list[i].Text)
		}

		appkit.SetHidden(b, i >= len(p.list))
	}

	p.placeGraph()
	appkit.SetNeedsDisplay(p.Canvas)
}

// placeGraph starts the graph below the banners while any is shown, and
// at the pane's top otherwise.
func (p *LineagePane) placeGraph() {
	top := 0.0
	if len(p.list) > 0 {
		top = graphCopyInset + objc.Send[appkit.Size](p.stack, "fittingSize").Height + lineageBannerGap
	}

	if objc.Send[float64](p.scrollTop, "constant") != top {
		objc.Msg(p.scrollTop, "setConstant:", top)
	}
}

// lineageBannerGap is the space between the banners and the graph.
const lineageBannerGap = 4.0

// lineageStaleAlpha is the opacity of a stale graph.
const lineageStaleAlpha = 0.45

// clear empties the canvas (the document changed, or nothing is shown).
func (p *LineagePane) clear() {
	p.scene, p.lay = nil, nil
	// Every reference to a scene or a layout goes, so a hidden or
	// switched-off pane keeps no graph alive.
	p.cteScene, p.cteCount = nil, nil
	p.paint, p.overview, p.pts, p.apts = lineageview.Paint{}, lineageview.Paint{}, nil, nil
	appkit.SetFrameSize(p.Canvas, 1, 1)
	appkit.SetBoundsOrigin(p.Canvas, appkit.Point{})
	p.chrome(lineageview.Shown{})
	p.minimap.update()
}

// bannerClicked moves the editor to banner i's position, if it has one
// and the graph is not stale.
func (p *LineagePane) bannerClicked(i int) {
	// A grey graph's positions may be out of date, as for node clicks.
	if p.shown.Stale {
		return
	}

	if i < len(p.list) && p.list[i].Pos != nil {
		p.ctl.s.Editor.GoTo(int(p.list[i].Pos.Line), int(p.list[i].Pos.Column))
	}
}

// MouseDown implements appkit.CanvasHandler (a click without a count).
func (p *LineagePane) MouseDown(at appkit.Point) { p.MouseDownClicks(at, 1) }

// MouseDownClicks implements appkit.CanvasClickHandler: the ▸ or a
// double click toggles a box; any other click on an element selects it
// and moves the editor to its source (not while the graph is stale).
func (p *LineagePane) MouseDownClicks(at appkit.Point, clicks int) {
	if p.scene == nil || p.lay == nil {
		return
	}

	m := p.ctl.metrics
	act := lineageview.Click(p.scene, p.lay, dag.Point{X: at.X, Y: at.Y}, clicks, p.shown.Stale, lineageview.GeomAt(m.Scale), m)

	if act.Elem >= 0 {
		p.views().Get(p.ctl.doc).Selected = p.scene.Key(act.Elem)
		appkit.SetNeedsDisplay(p.Canvas)
	}

	switch act.Kind {
	case lineageview.ActToggle:
		p.ctl.toggle(p, act.Key)
	case lineageview.ActGoTo:
		p.ctl.s.Editor.GoTo(int(act.Pos.Line), int(act.Pos.Column))
	case lineageview.ActNone:
	}
}

// lineageMismatch is the pane's line when the job tree picked a
// statement the open query has no box for.
const lineageMismatch = "The open query no longer matches this run."

// lineFocus is where a statement starts in the document: 1-based line
// and column (line 0: nowhere).
type lineFocus struct{ line, col int }

// focusLine selects the statement box that starts at at and scrolls it
// into view (the job tree picked that statement). Line 0 with picked
// clears the selection and says the open query does not match the run;
// without picked it only clears what focusLine selected.
func (p *LineagePane) focusLine(at lineFocus, picked bool) {
	if p.scene == nil || p.lay == nil {
		appkit.SetHidden(p.mismatch, true)

		return
	}

	v := p.views().Get(p.ctl.doc)

	if p.focusKey != 0 && v.Selected == p.focusKey {
		v.Selected = 0
		appkit.SetNeedsDisplay(p.Canvas)
	}

	p.focusKey = 0

	i := int32(-1)
	if at.line > 0 {
		i = p.boxAt(at)
	}

	appkit.SetHidden(p.mismatch, !picked || i >= 0)

	if i < 0 {
		return
	}

	p.focusKey = p.scene.Key(i)
	v.Selected = p.focusKey

	if int(i) < len(p.lay.Rects) {
		r := p.lay.Rects[i]
		objc.Send[bool](p.Canvas, "scrollRectToVisible:", appkit.MakeRect(r.X, r.Y, r.W, r.H))
	}

	appkit.SetNeedsDisplay(p.Canvas)
}

// boxAt is the element of the statement that starts at at, or -1: its
// box, else the CALL or EXECUTE IMMEDIATE node there (a statement that
// runs in a called procedure or dynamic SQL sits at its CALL or EXECUTE
// IMMEDIATE). Line and column both match: two statements may share a
// line. A line with a single box takes it whatever the column (columns
// can count differently, as with tabs).
func (p *LineagePane) boxAt(at lineFocus) int32 {
	dynamic, onLine, boxes := int32(-1), int32(-1), 0

	for i := range int32(p.scene.Len()) { //nolint:gosec // bounded by dag.MaxNodes
		nd := p.scene.Node(i)
		if nd == nil || int(nd.Line) != at.line {
			continue
		}

		switch nd.Kind {
		case lineage.KindBox:
			if int(nd.Column) == at.col {
				return i
			}

			onLine, boxes = i, boxes+1
		case lineage.KindDynamic:
			if int(nd.Column) == at.col && dynamic < 0 {
				dynamic = i
			}
		default: // tables, CTEs, variables: not statements
		}
	}

	switch {
	case dynamic >= 0:
		return dynamic
	case boxes == 1:
		return onLine
	}

	return -1
}

// Mismatch is the line saying the open query does not match the picked
// statement ("" while hidden; smoke checks).
func (p *LineagePane) Mismatch() string {
	if viewHidden(p.mismatch) {
		return ""
	}

	return appkit.StringValue(p.mismatch)
}

// SelectedStatement is the statement number of the selected box, 0 when
// none is (smoke checks).
func (p *LineagePane) SelectedStatement() int {
	if p.scene == nil {
		return 0
	}

	key := p.views().Get(p.ctl.doc).Selected
	for i := range int32(p.scene.Len()) { //nolint:gosec // bounded by dag.MaxNodes
		if nd := p.scene.Node(i); nd != nil && nd.Kind == lineage.KindBox && p.scene.Key(i) == key {
			return int(nd.Stmt)
		}
	}

	return 0
}

// CopyImage copies the whole graph to the pasteboard as an image over
// the pane's background. Main thread.
func (p *LineagePane) CopyImage() {
	if p.lay == nil {
		return
	}

	size := appkit.Size{Width: p.lay.Width, Height: p.lay.Height}
	bg := objc.Msg(p.Scroll, "backgroundColor")

	if bg == objc.Nil || !objc.Send[bool](p.Scroll, "drawsBackground") {
		bg = appkit.SystemColor("windowBackgroundColor")
	}

	copyImage(p.ctl.s.main, p.ctl.s.notify, lineageCopyWhat, p.Canvas, size, func() {
		p.drawAll = true
		defer func() { p.drawAll = false }()

		r := appkit.Rect{Size: size}
		appkit.FillRect(r, bg)
		p.Draw(r)
	})
}

// RescaleUI implements appkit.UIRescaler: the fonts are measured again
// and the graph laid out again at the new interface size.
func (p *LineagePane) RescaleUI(float64) {
	if p.ctl.metrics.Scale != appkit.UISize(1) {
		p.ctl.rescale()
	}
}

// docSize implements minimapSource.
func (p *LineagePane) docSize() (w, h float64, ok bool) {
	if p.lay == nil {
		return 0, 0, false
	}

	return p.lay.Width, p.lay.Height, true
}

// drawOverview implements minimapSource: routes as lines, groups as
// outlines, leaves filled.
func (p *LineagePane) drawOverview(geo plan.Minimap) {
	edge := appkit.SystemColor("tertiaryLabelColor")
	for _, r := range p.lay.Routes {
		if !r.Back {
			appkit.StrokeLine(appkit.Point(geo.ToMap(plan.Point(r.A))), appkit.Point(geo.ToMap(plan.Point(r.B))), 0.5, edge, nil)
		}
	}

	frame, fill := appkit.SystemColor("separatorColor"), appkit.SystemColor("secondaryLabelColor")
	all := dag.Rect{W: p.lay.Width, H: p.lay.Height}

	p.overview.Groups = p.lay.GroupsIn(all, p.overview.Groups[:0])
	for _, i := range p.overview.Groups {
		appkit.StrokeRoundedRect(mapRect(geo.ToMapRect(plan.Rect(p.lay.Rects[i]))), 1.5, 0.5, frame)
	}

	p.overview.Leaves = p.lay.NodesIn(all, p.overview.Leaves[:0])
	for _, i := range p.overview.Leaves {
		appkit.FillRoundedRect(mapRect(geo.ToMapRect(plan.Rect(p.lay.Rects[i]))), 1.5, fill)
	}
}

// isCollapsed reports whether group i draws as one node: it is not
// among the expanded groups at its own rectangle.
func (p *LineagePane) isCollapsed(i int32) bool {
	return !slices.Contains(p.lay.GroupsIn(p.lay.Rects[i], nil), i)
}

// --- Accessors for smoke and VM tests ---------------------------------------

// Scene is the scene on the canvas, nil for none (smoke checks).
func (p *LineagePane) Scene() *lineageview.Scene { return p.scene }

// Layout is the canvas's layout, nil for none (smoke checks).
func (p *LineagePane) Layout() *dag.Layout { return p.lay }

// Names is the table name detail the canvas draws (smoke checks).
func (p *LineagePane) Names() lineageview.Names { return p.names }

// retains reports whether the pane still holds a scene, a layout or a
// buffer built from them.
func (p *LineagePane) retains() bool {
	return p.scene != nil || p.lay != nil || p.cteScene != nil || p.cteCount != nil || p.shown.Scene != nil ||
		p.paint.Groups != nil || p.paint.Leaves != nil || p.paint.Routes != nil || p.paint.Back != nil ||
		p.overview.Groups != nil || p.overview.Leaves != nil || p.pts != nil || p.apts != nil
}

// Note is the note shown in place of the graph, "" when hidden (smoke
// checks).
func (p *LineagePane) Note() string {
	if objc.Send[bool](p.note, "isHidden") {
		return ""
	}

	return appkit.StringValue(p.note)
}

// Banners are the banners shown, in order (smoke checks).
func (p *LineagePane) Banners() []string {
	var out []string

	for i, b := range p.banners {
		if !objc.Send[bool](b, "isHidden") && i < len(p.list) {
			out = append(out, p.list[i].Text)
		}
	}

	return out
}

// GraphTop is the graph's top, in points from the pane's top: below the
// banners while any is shown (smoke checks).
func (p *LineagePane) GraphTop() float64 {
	objc.Msg(p.View, "layoutSubtreeIfNeeded")
	r := objc.Send[appkit.Rect](p.Scroll, "frame")

	return p.fromTop(r.Origin.Y + r.Size.Height)
}

// BannersBottom is the bottom of the banner stack, in points from the
// pane's top; 0 without banners (smoke checks).
func (p *LineagePane) BannersBottom() float64 {
	if len(p.list) == 0 {
		return 0
	}

	objc.Msg(p.View, "layoutSubtreeIfNeeded")

	return p.fromTop(objc.Send[appkit.Rect](p.stack, "frame").Origin.Y)
}

// fromTop turns a y in the pane's (unflipped) coordinates into a
// distance from its top.
func (p *LineagePane) fromTop(y float64) float64 {
	if objc.Send[bool](p.View, "isFlipped") {
		return y
	}

	return objc.Send[appkit.Rect](p.View, "bounds").Size.Height - y
}

// Alpha is the canvas opacity: 0.45 while the graph is stale (smoke
// checks).
func (p *LineagePane) Alpha() float64 { return appkit.Alpha(p.Canvas) }

// MinimapShown reports whether the overview is on screen (smoke checks).
func (p *LineagePane) MinimapShown() bool { return !objc.Send[bool](p.minimap.View, "isHidden") }

// Click clicks the canvas at a layout point, with a click count (smoke
// checks).
func (p *LineagePane) Click(at dag.Point, clicks int) {
	p.MouseDownClicks(appkit.Point{X: at.X, Y: at.Y}, clicks)
}
