//go:build darwin

package ui

import (
	"maps"
	"slices"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/colorscale"
	"github.com/paulourio/bqui/internal/dag"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/plan"
)

// GraphPane is "Execution graph": the stage DAG drawn natively, with a
// data source node above each stage that reads a table, record counts
// under each node with edges leaving it, nodes coloured by a chosen
// metric (Highlight by), and each stage's notable calls as pills.
type GraphPane struct {
	View   objc.ID
	Canvas objc.ID
	// Scroll holds the canvas: pinch and ⌘-scroll zoom it.
	Scroll objc.ID
	// Hot is the heat color for the busiest stage (theme; nil = default);
	// Func the editor theme's function colour, for call pills.
	Hot, Func objc.ID

	post        func(func())
	notify      func(string)            // app messages (image copies)
	NotifyError func(string)            // error messages (nil: falls back to notify)
	onStage     func(*plan.Plan, int64) // nil: a click only selects
	// onCall hears the call picked from a pill ("" when cleared; nil:
	// nobody listens).
	onCall func(string)
	plan   *plan.Plan
	layout plan.Layout
	// scale is the layout's: the interface size over the default one
	// when the plan was laid out.
	scale    float64
	inks     graphInks // per stage, for the last palette drawn
	selected int64
	note     objc.ID
	// The toolbar at the pane's top-leading corner: Highlight by, the
	// note on stages left out (shown only then) and the picked call's
	// note with its clear button.
	highlight, dropNote, callNote, callClear, callBar, bar objc.ID
	scrollTop                                              objc.ID // the scroll view's top constraint
	minimap                                                *graphMinimap
	// Copy copies the whole graph as an image; shown with a plan.
	Copy objc.ID

	metric plan.Metric
	top    int64 // the metric's largest stage value
	// calls are each stage's notable calls (plan.Stage.Calls), call the
	// one picked from a pill ("" none) and calling the stages calling it.
	calls map[int64]stageCalls
	// callsBusy: a read of stages SetPlan left pending runs
	// (readPending).
	callsBusy bool
	call      string
	calling   map[int64]bool
	// pills and labels are what Draw draws and hit tests use, computed
	// with the layout.
	pills  []GraphPill
	labels []GraphLabel
	// tableNames are the data sources' names as drawn (cut to fit).
	tableNames []string
	tip        string
}

// GraphPill is one call pill on a stage node: its call ("" for the "+n"
// pill), its text and its rectangle.
type GraphPill struct {
	ID   int64
	Call string
	Text string
	R    appkit.Rect
}

// GraphLabel is a record count drawn centred at At under node ID.
type GraphLabel struct {
	ID   int64
	Text string
	At   appkit.Point
	W    float64 // the text's width, measured once
}

// Graph text sizes at the default interface size; the nodes, gaps and
// text boxes scale with them (plan.LayoutAt).
const (
	graphTitleSize  = 12.0
	graphDetailSize = 10.5
	graphPillSize   = 9.5
	graphLabelSize  = 10.0
)

// Copy Image's titles (toolbar button's tooltip, context menu item) and
// the button's inset from the pane's top.
const (
	graphCopyTip   = "Copy Graph as Image"
	graphCopyTitle = "Copy Image"
	graphCopyInset = 8.0
)

// newGraphPane builds the Execution graph pane; post is the window's
// main-thread dispatch, notify shows its messages (nil: dropped) and
// onStage (nil: none) shows a clicked stage.
func newGraphPane(post func(func()), notify func(string), onStage func(*plan.Plan, int64)) *GraphPane {
	g := &GraphPane{post: orMain(post), notify: orDrop(notify), onStage: onStage, selected: -1, scale: 1}
	g.Canvas = appkit.NewCanvas(g)
	g.Scroll = appkit.MagnifyingScroll(g.Canvas, 0.2, 2.0)
	g.note = appkit.SecondaryLabel(noPlan)

	g.View = appkit.NewView()
	appkit.UseAutoLayout(g.Scroll)
	objc.Msg(g.View, "addSubview:", g.Scroll)
	g.scrollTop = appkit.Equal(appkit.Anchor(g.Scroll, "topAnchor"), appkit.Anchor(g.View, "topAnchor"), 0)
	appkit.Activate(
		g.scrollTop,
		appkit.Equal(appkit.Anchor(g.Scroll, "leadingAnchor"), appkit.Anchor(g.View, "leadingAnchor"), 0),
		appkit.Equal(appkit.Anchor(g.Scroll, "trailingAnchor"), appkit.Anchor(g.View, "trailingAnchor"), 0),
		appkit.Equal(appkit.Anchor(g.Scroll, "bottomAnchor"), appkit.Anchor(g.View, "bottomAnchor"), 0),
	)
	appkit.AddCenteredWrapping(g.View, g.note, 16)
	g.minimap = newGraphMinimap(g, g.View, g.Scroll, g.post, "graph-minimap") // above the canvas
	appkit.OnScrollChange(g.Scroll, g.fit)

	g.buildBar()

	g.Copy = appkit.IconButton(copyIcon, graphCopyTip, g.CopyImage)
	objc.Msg(g.View, "addSubview:", g.Copy)
	appkit.Activate(
		appkit.Equal(appkit.Anchor(g.Copy, "topAnchor"), appkit.Anchor(g.View, "topAnchor"), graphCopyInset),
		appkit.Equal(appkit.Anchor(g.Copy, "trailingAnchor"), appkit.Anchor(g.View, "trailingAnchor"), -minimapInset),
	)
	appkit.SetHidden(g.Copy, true)

	return g
}

// buildBar builds the toolbar: Highlight by, the drop note and the call
// note, stacked at the top-leading corner.
func (g *GraphPane) buildBar() {
	g.highlight = appkit.PopUp(metricTitles(), 0, g.setMetric)
	appkit.SetToolTip(g.highlight, "Colour stages by this measure")
	row := appkit.HStack(6, appkit.SecondaryLabel("Highlight by"), g.highlight)

	g.dropNote = appkit.SecondaryLabel("")
	appkit.SetHidden(g.dropNote, true)

	g.callNote = appkit.SecondaryLabel("")
	g.callClear = appkit.IconButton(appkit.Icon{Symbol: "xmark.circle.fill"}, "Clear", func() { g.pickCall("") })
	g.callBar = appkit.HStack(4, g.callNote, g.callClear)
	appkit.SetHidden(g.callBar, true)

	g.bar = appkit.VStack(4, 0, row, g.dropNote, g.callBar)
	objc.Msg(g.bar, "setAlignment:", int64(1)) // NSLayoutAttributeLeading
	appkit.UseAutoLayout(g.bar)
	objc.Msg(g.View, "addSubview:", g.bar)
	appkit.Activate(
		appkit.Equal(appkit.Anchor(g.bar, "topAnchor"), appkit.Anchor(g.View, "topAnchor"), graphCopyInset),
		appkit.Equal(appkit.Anchor(g.bar, "leadingAnchor"), appkit.Anchor(g.View, "leadingAnchor"), minimapInset),
	)
	appkit.SetHidden(g.bar, true)
}

// placeGraph starts the graph below the toolbar while a plan shows.
func (g *GraphPane) placeGraph() {
	top := 0.0
	if g.plan != nil {
		top = graphCopyInset + objc.Send[appkit.Size](g.bar, "fittingSize").Height + 4
	}

	if objc.Send[float64](g.scrollTop, "constant") != top {
		objc.Msg(g.scrollTop, "setConstant:", top)
	}
}

// Menu implements appkit.CanvasMenuHandler: stage copy actions on a stage node,
// plus Copy Image.
func (g *GraphPane) Menu(p appkit.Point) []appkit.MenuItem {
	if g.plan == nil {
		return nil
	}

	var items []appkit.MenuItem

	if id := g.stageAt(p); id >= 0 {
		if st, ok := g.plan.Stage(id); ok {
			if raw := app.FormatStageSteps(st); raw != "" {
				items = append(items, appkit.MenuItem{
					Title: "Copy Stage Steps", Symbol: copyIcon.Symbol,
					Run: func() { appkit.CopyToPasteboard(raw) },
				})
			}

			if st.Name != "" {
				items = append(items, appkit.MenuItem{
					Title: "Copy Stage Name", Symbol: copyIcon.Symbol,
					Run: func() { appkit.CopyToPasteboard(st.Name) },
				})
			}

			if len(items) > 0 {
				items = append(items, appkit.MenuItem{})
			}
		}
	}

	return append(items, appkit.MenuItem{Title: graphCopyTitle, Symbol: copyIcon.Symbol, Run: g.CopyImage})
}

// CopyImage copies the whole graph, not just the part in view, to the
// pasteboard as an image over the pane's background, with no stage
// selected (copyImage). Main thread.
func (g *GraphPane) CopyImage() {
	if g.plan == nil {
		return
	}

	size := appkit.Size{Width: g.layout.Width, Height: g.layout.Height}
	bg := objc.Msg(g.Scroll, "backgroundColor")

	if bg == objc.Nil || !objc.Send[bool](g.Scroll, "drawsBackground") {
		bg = appkit.SystemColor("windowBackgroundColor")
	}

	sel := g.selected
	g.selected = -1

	defer func() { g.selected = sel }()

	copyImage(g.post, g.notify, g.notifyError, "execution graph", g.Canvas, size, func() {
		r := appkit.Rect{Size: size}
		appkit.FillRect(r, bg)
		g.Draw(r)
	})
}

func (g *GraphPane) notifyError(msg string) {
	if g.NotifyError != nil {
		g.NotifyError(msg)

		return
	}

	if g.notify != nil {
		g.notify(msg)
	}
}

// palette resolves the graph's colours for the current drawing
// appearance (inside Draw, or inside DrawAs); a colour that does not
// resolve falls back to its macOS value for the canvas's appearance.
func (g *GraphPane) palette() graphPalette {
	p := fallbackGraphPalette(viewDark(g.Canvas))
	resolve := func(c objc.ID, rgb *colorscale.RGB, alpha *float64) {
		if r, gr, b, a, ok := appkit.ResolveRGBA(c); ok {
			*rgb, *alpha = colorscale.RGB{R: r, G: gr, B: b}, a
		}
	}

	var baseA float64

	resolve(appkit.SystemColor("controlBackgroundColor"), &p.Base, &baseA)
	resolve(appkit.SystemColor("labelColor"), &p.Label, &p.LabelA)
	resolve(appkit.SystemColor("secondaryLabelColor"), &p.Secondary, &p.SecondaryA)
	resolve(g.Hot, &p.Hot, &p.HotA)
	resolve(g.Func, &p.Func, &p.FuncA)

	return p
}

// share is node id's heat: a stage's share of the largest value of the
// chosen metric, 0 for a data source. Draw, NodeInks and the minimap all
// read it.
func (g *GraphPane) share(id int64) float64 {
	if n, ok := g.layout.Nodes[id]; !ok || n.Table >= 0 {
		return 0
	}

	st, ok := g.plan.Stage(id)
	if !ok {
		return 0
	}

	return plan.ShareOf(g.metric.Of(st), g.top)
}

// NodeInks is the fill, title and flag colours the graph draws stage id
// with, for the current drawing appearance (smoke checks: call inside
// appkit.DrawAs on the canvas).
func (g *GraphPane) NodeInks(id int64) (fill, title, flag colorscale.RGB, ok bool) {
	if g.plan == nil {
		return fill, title, flag, false
	}

	if _, ok := g.plan.Stage(id); !ok {
		return fill, title, flag, false
	}

	in := g.inks.node(g.palette(), id, g.share(id))

	return in.Fill, in.Title, in.Flag, true
}

// MinimapFill is the fill the minimap draws node id with (smoke checks:
// call inside appkit.DrawAs on the canvas).
func (g *GraphPane) MinimapFill(id int64) colorscale.RGB { return g.palette().fill(g.share(id)) }

// PillInks are the fill and text colours of stage id's call pills
// (smoke checks: call inside appkit.DrawAs on the canvas).
func (g *GraphPane) PillInks(id int64) (fill, text colorscale.RGB) {
	in := g.inks.node(g.palette(), id, g.share(id))

	return in.PillFill, in.Pill
}

// ink is an opaque NSColor for c.
func ink(c colorscale.RGB) objc.ID { return appkit.RGB(c.R, c.G, c.B, 1) }

// SetPlan lays out and shows a plan (nil shows the placeholder) at the
// current interface size. The metric stays; a picked call stays while
// a stage still calls it.
func (g *GraphPane) SetPlan(pl *plan.Plan) {
	g.plan = pl
	g.inks.reset()

	var pending []plan.Stage

	g.calls, pending = graphCalls(pl, g.calls)
	g.readPending(pl, pending)

	g.top = g.plan.MaxOf(g.metric)
	appkit.SetHidden(g.note, pl != nil)
	appkit.SetHidden(g.Copy, pl == nil)
	appkit.SetHidden(g.bar, pl == nil)
	g.relayout()
	g.setCall(g.call)
}

// readPending reads the calls of the stages SetPlan left pending, off the
// main thread, one read at a time: a finished job shown once (Open Job,
// a run shown again, a Results window) gets no later update, so its
// pills must not wait for one. The result applies only to the plan still
// shown; if the plan changed meanwhile, the new plan's pending stages
// are read next.
func (g *GraphPane) readPending(pl *plan.Plan, pending []plan.Stage) {
	if len(pending) == 0 || g.callsBusy {
		return
	}

	g.callsBusy = true

	go func() {
		got := readCalls(pending)

		g.post(func() {
			g.callsBusy = false

			if g.plan != pl {
				// The plan changed meanwhile: its SetPlan found this read
				// busy, so read what it left pending now.
				g.readPending(g.plan, unread(g.plan, g.calls))

				return
			}

			maps.Copy(g.calls, got)

			g.pills = g.layoutPills()
			g.setCall(g.call)
			appkit.SetNeedsDisplay(g.Canvas)
		})
	}()
}

// CallsPending reports whether a read of pending stages' calls is in
// flight (tests).
func (g *GraphPane) CallsPending() bool { return g.callsBusy }

// StageCalls is the calls shown for stage id (tests).
func (g *GraphPane) StageCalls(id int64) []string { return g.calls[id].calls }

// setMetric colours the nodes by metric i of plan.Metrics.
func (g *GraphPane) setMetric(i int) {
	if i < 0 || i >= len(plan.Metrics) {
		return
	}

	g.metric = plan.Metrics[i]
	g.top = g.plan.MaxOf(g.metric)
	g.inks.reset()
	appkit.SetNeedsDisplay(g.Canvas)
	g.minimap.redraw()
}

// Metric is the metric the nodes are coloured by (smoke checks).
func (g *GraphPane) Metric() plan.Metric { return g.metric }

// Highlight is the Highlight by pop-up (smoke checks).
func (g *GraphPane) Highlight() objc.ID { return g.highlight }

// relayout lays the plan out at the current interface size and sizes the
// canvas to it.
func (g *GraphPane) relayout() {
	g.scale = appkit.UISize(1)

	if g.plan == nil {
		g.layout = plan.Layout{}
		appkit.SetFrameSize(g.Canvas, 1, 1)
	} else {
		g.layout = g.plan.LayoutAt(g.scale)
	}

	note := stagesNote(g.layout.Stages(), g.layout.Dropped)
	if t := tablesNote(len(g.layout.Tables), g.layout.DroppedTables); t != "" {
		note = joinNotes(note, t)
	}

	objc.Msg(g.dropNote, "setStringValue:", objc.String(note))
	appkit.SetHidden(g.dropNote, note == "")
	g.placeGraph()

	g.pills = g.layoutPills()
	g.labels = g.layoutLabels()
	g.tableNames = g.layoutTableNames()
	g.fit()

	appkit.SetNeedsDisplay(g.Canvas)
	g.minimap.update()
}

// fit sizes the canvas to fill the view and centres the graph across its
// layers (fitCanvas), as Lineage does.
func (g *GraphPane) fit() {
	if g.plan == nil {
		return
	}

	fitCanvas(g.Scroll, g.Canvas, g.layout.Width, g.layout.Height, dag.TopToBottom)
}

// RescaleUI implements appkit.UIRescaler: lays the graph out again at
// the new interface size and keeps the same part of it in view (the
// user's magnification stays).
func (g *GraphPane) RescaleUI(float64) {
	if g.scale == appkit.UISize(1) {
		return
	}

	ratio := appkit.UISize(1) / g.scale
	clip := objc.Msg(g.Scroll, "contentView")
	origin := objc.Send[appkit.Rect](clip, "bounds").Origin

	g.relayout()

	// The clip view's size in document coordinates is the viewport, never
	// cut to the (now smaller) document; read after the relayout, which
	// may show or hide a scroller.
	visible := objc.Send[appkit.Rect](clip, "bounds").Size
	at := plan.ScaledOrigin(plan.Point(origin), ratio, g.layout.Width, g.layout.Height, visible.Width, visible.Height)
	appkit.ScrollDocumentTo(g.Scroll, appkit.Point(at))
}

// Nodes reports how many stage nodes are laid out (smoke checks).
func (g *GraphPane) Nodes() int { return g.layout.Stages() }

// TableNodes are the data source nodes laid out (smoke checks).
func (g *GraphPane) TableNodes() []plan.TableNode { return g.layout.Tables }

// EdgeLabels are the record counts drawn under nodes (smoke checks).
func (g *GraphPane) EdgeLabels() []GraphLabel { return g.labels }

// Pills are the call pills drawn on stage nodes (smoke checks).
func (g *GraphPane) Pills() []GraphPill { return g.pills }

// Plan returns the shown plan, nil for none (smoke checks).
func (g *GraphPane) Plan() *plan.Plan { return g.plan }

// Layout returns the laid-out stage graph (smoke checks).
func (g *GraphPane) Layout() plan.Layout { return g.layout }

// NoteView returns the placeholder note label (smoke checks).
func (g *GraphPane) NoteView() objc.ID { return g.note }

// DropNote is the note on stages left out, "" when it is hidden (smoke
// checks).
func (g *GraphPane) DropNote() string {
	if objc.Send[bool](g.dropNote, "isHidden") {
		return ""
	}

	return appkit.StringValue(g.dropNote)
}

// CallNote is the picked call's toolbar note, "" when hidden (smoke
// checks).
func (g *GraphPane) CallNote() string {
	if objc.Send[bool](g.callBar, "isHidden") {
		return ""
	}

	return appkit.StringValue(g.callNote)
}

// CallClear is the call note's clear button (smoke checks).
func (g *GraphPane) CallClear() objc.ID { return g.callClear }

// Calling reports whether stage id is outlined as calling the picked
// call (smoke checks).
func (g *GraphPane) Calling(id int64) bool { return g.calling[id] }

// SelectStage selects a node as if clicked (smoke checks).
func (g *GraphPane) SelectStage(id int64) {
	if n, ok := g.layout.Nodes[id]; ok {
		g.MouseDown(appkit.Point{X: n.X + 1, Y: n.Y + 1})
	}
}

// MouseDown implements appkit.CanvasHandler: a click on a pill picks its
// call (again: clears it); elsewhere on a stage it selects the stage. A
// data source or the background selects nothing.
func (g *GraphPane) MouseDown(p appkit.Point) {
	for _, pl := range g.pills {
		if inRect(p, pl.R) {
			if pl.Call == "" || pl.Call == g.call {
				g.pickCall("")
			} else {
				g.pickCall(pl.Call)
			}

			return
		}
	}

	g.selected = g.stageAt(p)
	appkit.SetNeedsDisplay(g.Canvas)

	if g.selected >= 0 && g.onStage != nil {
		g.onStage(g.plan, g.selected)
	}
}

// stageAt is the stage node under p, -1 for none.
func (g *GraphPane) stageAt(p appkit.Point) int64 {
	for id, n := range g.layout.Nodes {
		if n.Table < 0 && inRect(p, appkit.MakeRect(n.X, n.Y, n.W, n.H)) {
			return id
		}
	}

	return -1
}

func inRect(p appkit.Point, r appkit.Rect) bool {
	return p.X >= r.Origin.X && p.X <= r.Origin.X+r.Size.Width && p.Y >= r.Origin.Y && p.Y <= r.Origin.Y+r.Size.Height
}

// pickCall outlines the stages calling call ("" clears) and tells
// onCall.
func (g *GraphPane) pickCall(call string) {
	g.setCall(call)

	if g.onCall != nil {
		g.onCall(g.call)
	}
}

// PickCall picks a call as a click on its pill does (smoke checks).
func (g *GraphPane) PickCall(call string) { g.pickCall(call) }

// setCall outlines the stages calling call and shows the toolbar note;
// a call no stage makes clears it.
func (g *GraphPane) setCall(call string) {
	g.calling = make(map[int64]bool)

	var names []string

	if call != "" && g.plan != nil {
		for _, st := range g.plan.Stages {
			if slices.Contains(g.calls[st.ID].calls, call) {
				g.calling[st.ID] = true
				names = append(names, plan.ShortName(st))
			}
		}
	}

	if len(names) == 0 {
		call = ""
	}

	g.call = call
	objc.Msg(g.callNote, "setStringValue:", objc.String(callsNote(call, names)))
	appkit.SetHidden(g.callBar, call == "")
	g.placeGraph()
	appkit.SetNeedsDisplay(g.Canvas)
}

// MouseMoved implements appkit.CanvasHoverHandler: a data source's full
// name and reader, a stage's name, or every call over a node's pills.
func (g *GraphPane) MouseMoved(p appkit.Point) {
	tip := g.tipAt(p)
	if tip != g.tip {
		g.tip = tip
		appkit.SetToolTip(g.Canvas, tip)
	}
}

// MouseExited implements appkit.CanvasHoverHandler.
func (g *GraphPane) MouseExited() {
	if g.tip != "" {
		g.tip = ""
		appkit.SetToolTip(g.Canvas, "")
	}
}

// TipAt is the tooltip at layout point p (smoke checks).
func (g *GraphPane) TipAt(p appkit.Point) string { return g.tipAt(p) }

func (g *GraphPane) tipAt(p appkit.Point) string {
	if g.plan == nil {
		return ""
	}

	for _, pl := range g.pills {
		if inRect(p, pl.R) {
			return callsTip(g.calls[pl.ID].calls)
		}
	}

	for _, n := range g.layout.Nodes {
		if !inRect(p, appkit.MakeRect(n.X, n.Y, n.W, n.H)) {
			continue
		}

		if n.Table >= 0 {
			t := g.layout.Tables[n.Table]
			reader := ""

			if st, ok := g.plan.Stage(t.Stage); ok {
				reader = st.Name
			}

			return tableTip(t, reader)
		}

		if st, ok := g.plan.Stage(n.ID); ok {
			return st.Name
		}
	}

	return ""
}

// redraw repaints the minimap (a new metric).
func (m *graphMinimap) redraw() { appkit.SetNeedsDisplay(m.View) }
