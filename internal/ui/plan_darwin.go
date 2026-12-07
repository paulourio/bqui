//go:build darwin

package ui

import (
	"strconv"
	"strings"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/colorscale"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/plan"
)

// noPlan fills the plan tabs while a running query has not reported its
// plan yet; once a run ends without one, the tabs are disabled.
const noPlan = "The query plan appears here once BigQuery reports it."

// stepBase offsets step handles from stage handles in the details outline.
const stepBase = 1 << 32

// PlanPane is "Execution details": one row per stage, steps as children.
type PlanPane struct {
	View    objc.ID
	Outline *appkit.Outline

	// onStage shows a clicked stage's details (nil: nothing more).
	onStage func(*plan.Plan, int64)
	plan    *plan.Plan
	fit     *columnFit
	note    objc.ID

	// steps renders step rows (one per plan); stepVars shows them in the
	// $n form (false: Names); sqlColors are the theme's SQL colours.
	steps     *app.StepRender
	stepVars  bool
	sqlColors map[app.SQLKind]objc.ID
	// big marks a plan whose step rows show their own $n text only.
	big bool
}

// maxStepRowBytes is the step text one Exec Details row shows on its
// single line (its tooltip has every substep).
const maxStepRowBytes = 2 << 10

// SetStepNames shows step rows in the Names form (false: $n).
func (p *PlanPane) SetStepNames(names bool) {
	if p.stepVars == !names {
		return
	}

	p.stepVars = !names
	p.Outline.Reload(0)
}

// stepCell is step i of stage's row text: its substeps on one line,
// "; " apart, with SQL colours and variable chips, cut at
// maxStepRowBytes.
func (p *PlanPane) stepCell(st plan.Stage, i int) appkit.CellText {
	tip := plan.CutText(strings.Join(st.Steps[i].Substeps, "\n"), 4*maxStepRowBytes)
	cell := appkit.CellText{Mono: true, Secondary: true, ToolTip: tip}

	var (
		lines [][]app.StepSeg
		order map[int]int
	)

	if !p.big {
		if p.steps == nil {
			p.steps = app.NewStepRender(p.plan)
		}

		lines, order = p.steps.Lines(st.ID, i, !p.stepVars)
	} else {
		// A large plan: the row's own $n text, without explaining
		// variables across stages on the main thread.
		lines = [][]app.StepSeg{app.RawSegs(plan.Pieces(plan.CutText(strings.Join(st.Steps[i].Substeps, "; "), maxStepRowBytes)))}
	}

	var (
		spans []stepSpan
		size  int
	)

	for j, line := range lines {
		if j > 0 {
			spans = append(spans, stepSpan{Text: "; ", Var: plan.NoVar})
		}

		for _, s := range line {
			if size += len(s.Text); size > maxStepRowBytes {
				spans = append(spans, stepSpan{Text: "…", Var: plan.NoVar})

				break
			}

			spans = append(spans, stepSpan{Text: s.Text, Kind: s.Kind, Var: s.Var, Color: colorIndex(order, s.Var)})
		}

		if size > maxStepRowBytes {
			break
		}
	}

	cell.Spans = stepAppkitSpans(spans, p.sqlColors, viewDark(p.Outline.View))
	for k := range cell.Spans {
		cell.Spans[k].Link, cell.Spans[k].ToolTip = "", ""
	}

	return cell
}

// planFitOptions fit the stage table: every column keeps its content on
// one line and the table scrolls sideways past the pane; Flags takes
// what is left. Status is capped because an expanded step puts its
// substeps there (the tooltip lists them all).
var planFitOptions = columnFitOptions{
	Fill: []string{"flags"}, Min: map[string]float64{"stage": 80}, Max: map[string]float64{"status": 120}, Overflow: true,
}

// newPlanPane builds the Execution details pane; post is the window's
// main-thread dispatch and onStage (nil: none) shows a selected stage.
func newPlanPane(post func(func()), onStage func(*plan.Plan, int64)) *PlanPane {
	p := &PlanPane{onStage: onStage}
	p.Outline = appkit.NewOutline(planSource{p}, appkit.OutlineOptions{
		Columns: []appkit.Column{
			{ID: "stage", Title: "Stage", Width: 200, MinWidth: 80},
			{ID: "status", Title: "Status", Width: 80},
			{ID: "duration", Title: "Duration", Width: 80},
			{ID: "wait", Title: "Wait avg/max", Width: 110},
			{ID: "read", Title: "Read avg/max", Width: 110},
			{ID: "compute", Title: "Compute avg/max", Width: 120},
			{ID: "write", Title: "Write avg/max", Width: 110},
			{ID: "in", Title: "Records in", Width: 100},
			{ID: "out", Title: "Records out", Width: 100},
			{ID: "shuffle", Title: "Shuffle", Width: 90},
			{ID: "slot", Title: "Slot time", Width: 90},
			{ID: "flags", Title: "Flags", Width: 260},
		},
		Alternating: true,
		OnExpanded:  func(uint64) { p.fit.Soon() },
		OnCollapse:  func(uint64) { p.fit.Soon() },
		OnSelect: func(item uint64) {
			if item != 0 && item < stepBase && p.plan != nil && p.onStage != nil {
				p.onStage(p.plan, int64(item-1))
			}
		},
	})
	p.fit = newColumnFit(p.Outline, orMain(post), planFitOptions)
	p.note = appkit.SecondaryLabel(noPlan)

	p.View = appkit.NewView()
	appkit.AddFilling(p.View, p.Outline.Scroll, 0)
	appkit.AddCenteredWrapping(p.View, p.note, 16)
	appkit.SetHidden(p.Outline.Scroll, true)

	return p
}

// SetPlan shows a plan (nil shows the placeholder).
func (p *PlanPane) SetPlan(pl *plan.Plan) {
	p.plan = pl
	p.steps = nil // made on the first step row drawn
	p.big = pl.StepBytes() > stageSyncBytes
	appkit.SetHidden(p.Outline.Scroll, pl == nil)
	appkit.SetHidden(p.note, pl != nil)
	p.Outline.Reload(0)
	p.fit.Fit(true)
}

// Rows reports visible rows (smoke checks).
func (p *PlanPane) Rows() int64 { return p.Outline.Rows() }

// NoteView returns the placeholder note label (smoke checks).
func (p *PlanPane) NoteView() objc.ID { return p.note }

type planSource struct{ p *PlanPane }

func (s planSource) Children(parent uint64) []uint64 {
	pl := s.p.plan
	if pl == nil {
		return nil
	}

	if parent == 0 {
		out := make([]uint64, len(pl.Stages))
		for i, st := range pl.Stages {
			out[i] = uint64(st.ID) + 1 //nolint:gosec // stage IDs are small and non-negative
		}

		return out
	}

	if parent >= stepBase {
		return nil
	}

	st, _ := pl.Stage(int64(parent - 1))
	out := make([]uint64, len(st.Steps))

	for i := range st.Steps {
		out[i] = stepBase + parent<<8 + uint64(i)
	}

	return out
}

func (s planSource) Expandable(item uint64) bool {
	return item < stepBase && len(s.Children(item)) > 0
}

func (s planSource) stage(item uint64) (plan.Stage, bool) {
	if s.p.plan == nil || item == 0 || item >= stepBase {
		return plan.Stage{}, false
	}

	return s.p.plan.Stage(int64(item - 1))
}

func (s planSource) Cell(item uint64) appkit.OutlineCell {
	if item >= stepBase {
		stage := (item - stepBase) >> 8
		st, _ := s.stage(stage)
		i := int((item - stepBase) & 0xff)

		if i < len(st.Steps) {
			return appkit.OutlineCell{Title: st.Steps[i].Kind, Secondary: true}
		}

		return appkit.OutlineCell{}
	}

	st, _ := s.stage(item)

	return appkit.OutlineCell{Title: st.Name, Symbol: statusSymbol(st.Status)}
}

func (s planSource) CellText(item uint64, column string) appkit.CellText {
	if item >= stepBase {
		if column != "status" {
			return appkit.CellText{}
		}

		st, _ := s.stage((item - stepBase) >> 8)
		i := int((item - stepBase) & 0xff)

		if i < len(st.Steps) {
			return s.p.stepCell(st, i)
		}

		return appkit.CellText{}
	}

	st, ok := s.stage(item)
	if !ok {
		return appkit.CellText{}
	}

	pair := func(a, b int64) appkit.CellText {
		return appkit.CellText{Text: msShort(a) + " / " + msShort(b), Right: true}
	}

	switch column {
	case "status":
		return appkit.CellText{Text: strings.ToLower(st.Status), Secondary: true}
	case "duration":
		return appkit.CellText{Text: msShort(st.DurationMs()), Right: true}
	case "wait":
		return pair(st.WaitAvgMs, st.WaitMaxMs)
	case "read":
		return pair(st.ReadAvgMs, st.ReadMaxMs)
	case "compute":
		return pair(st.ComputeAvgMs, st.ComputeMaxMs)
	case "write":
		return pair(st.WriteAvgMs, st.WriteMaxMs)
	case "in":
		return appkit.CellText{Text: app.Count(uint64(st.RecordsRead)), Right: true} //nolint:gosec // non-negative
	case "out":
		return appkit.CellText{Text: app.Count(uint64(st.RecordsWritten)), Right: true} //nolint:gosec // non-negative
	case "shuffle":
		return appkit.CellText{Text: app.Bytes(st.ShuffleBytes), Right: true}
	case "slot":
		return appkit.CellText{Text: msShort(st.SlotMs), Right: true}
	case "flags":
		return appkit.CellText{Text: strings.Join(s.p.plan.Flags(st), " · ")}
	}

	return appkit.CellText{}
}

func statusSymbol(status string) string {
	switch status {
	case "COMPLETE":
		return "checkmark.circle"
	case "RUNNING":
		return "circle.dotted"
	case "FAILED":
		return "xmark.octagon"
	}

	return "circle"
}

func msShort(v int64) string {
	if v < 1000 {
		return strconv.FormatInt(v, 10) + " ms"
	}

	return strconv.FormatFloat((time.Duration(v)*time.Millisecond).Seconds(), 'f', 1, 64) + " s"
}

// GraphPane is "Execution graph": the stage DAG drawn natively.
type GraphPane struct {
	View   objc.ID
	Canvas objc.ID
	// Scroll holds the canvas: pinch and ⌘-scroll zoom it.
	Scroll objc.ID
	// Hot is the heat color for the busiest stage (theme; nil = default).
	Hot objc.ID

	post    func(func())
	notify  func(string)            // app messages (image copies)
	onStage func(*plan.Plan, int64) // nil: a click only selects
	plan    *plan.Plan
	layout  plan.Layout
	// scale is the layout's: the interface size over the default one
	// when the plan was laid out.
	scale    float64
	inks     graphInks // per stage, for the last palette drawn
	selected int64
	note     objc.ID
	// dropNote says how many stages the layout left out (shown only
	// then), at the pane's top-leading corner.
	dropNote objc.ID
	minimap  *graphMinimap
	// Copy copies the whole graph as an image; shown with a plan.
	Copy objc.ID
}

// newGraphPane builds the Execution graph pane; post is the window's
// main-thread dispatch, notify shows its messages (nil: dropped) and
// onStage (nil: none) shows a clicked stage.
func newGraphPane(post func(func()), notify func(string), onStage func(*plan.Plan, int64)) *GraphPane {
	g := &GraphPane{post: orMain(post), notify: orDrop(notify), onStage: onStage, selected: -1, scale: 1}
	g.Canvas = appkit.NewCanvas(g)
	g.Scroll = appkit.MagnifyingScroll(g.Canvas, 0.2, 2.0)
	g.note = appkit.SecondaryLabel(noPlan)

	g.View = appkit.NewView()
	appkit.AddFilling(g.View, g.Scroll, 0)
	appkit.AddCenteredWrapping(g.View, g.note, 16)
	g.minimap = newGraphMinimap(g, g.View, g.Scroll, g.post, "graph-minimap") // above the canvas

	g.dropNote = appkit.SecondaryLabel("")
	appkit.UseAutoLayout(g.dropNote)
	objc.Msg(g.View, "addSubview:", g.dropNote)
	appkit.Activate(
		appkit.Equal(appkit.Anchor(g.dropNote, "topAnchor"), appkit.Anchor(g.View, "topAnchor"), graphCopyInset),
		appkit.Equal(appkit.Anchor(g.dropNote, "leadingAnchor"), appkit.Anchor(g.View, "leadingAnchor"), minimapInset),
	)
	appkit.SetHidden(g.dropNote, true)

	g.Copy = appkit.IconButton(copyIcon, graphCopyTip, g.CopyImage)
	objc.Msg(g.View, "addSubview:", g.Copy)
	appkit.Activate(
		appkit.Equal(appkit.Anchor(g.Copy, "topAnchor"), appkit.Anchor(g.View, "topAnchor"), graphCopyInset),
		appkit.Equal(appkit.Anchor(g.Copy, "trailingAnchor"), appkit.Anchor(g.View, "trailingAnchor"), -minimapInset),
	)
	appkit.SetHidden(g.Copy, true)

	return g
}

// Copy Image's titles (toolbar button's tooltip, context menu item) and
// the button's inset from the pane's top.
const (
	graphCopyTip   = "Copy Graph as Image"
	graphCopyTitle = "Copy Image"
	graphCopyInset = 8.0
)

// Menu implements appkit.CanvasMenuHandler: Copy Image.
func (g *GraphPane) Menu(appkit.Point) []appkit.MenuItem {
	if g.plan == nil {
		return nil
	}

	return []appkit.MenuItem{{Title: graphCopyTitle, Symbol: copyIcon.Symbol, Run: g.CopyImage}}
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

	copyImage(g.post, g.notify, "execution graph", g.Canvas, size, func() {
		r := appkit.Rect{Size: size}
		appkit.FillRect(r, bg)
		g.Draw(r)
	})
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

	return p
}

// NodeInks is the fill, title and flag colours the graph draws stage id
// with, for the current drawing appearance (smoke checks: call inside
// appkit.DrawAs on the canvas).
func (g *GraphPane) NodeInks(id int64) (fill, title, flag colorscale.RGB, ok bool) {
	if g.plan == nil {
		return fill, title, flag, false
	}

	st, ok := g.plan.Stage(id)
	if !ok {
		return fill, title, flag, false
	}

	in := g.inks.node(g.palette(), id, slotShare(st.SlotMs, float64(max(g.plan.MaxSlotMs(), 1))))

	return in.Fill, in.Title, in.Flag, true
}

// ink is an opaque NSColor for c.
func ink(c colorscale.RGB) objc.ID { return appkit.RGB(c.R, c.G, c.B, 1) }

// Graph text sizes at the default interface size; the nodes, gaps and
// text boxes scale with them (plan.LayoutAt).
const (
	graphTitleSize  = 12.0
	graphDetailSize = 10.5
)

// SetPlan lays out and shows a plan (nil shows the placeholder) at the
// current interface size.
func (g *GraphPane) SetPlan(pl *plan.Plan) {
	g.plan = pl
	g.inks.reset()
	appkit.SetHidden(g.note, pl != nil)
	appkit.SetHidden(g.Copy, pl == nil)
	g.relayout()
}

// relayout lays the plan out at the current interface size and sizes the
// canvas to it.
func (g *GraphPane) relayout() {
	g.scale = appkit.UISize(1)

	if g.plan == nil {
		g.layout = plan.Layout{}
		appkit.SetFrameSize(g.Canvas, 1, 1)
	} else {
		g.layout = g.plan.LayoutAt(g.scale)
		appkit.SetFrameSize(g.Canvas, g.layout.Width, g.layout.Height)
	}

	note := stagesNote(len(g.layout.Nodes), g.layout.Dropped)
	objc.Msg(g.dropNote, "setStringValue:", objc.String(note))
	appkit.SetHidden(g.dropNote, note == "")

	appkit.SetNeedsDisplay(g.Canvas)
	g.minimap.update()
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

// Nodes reports how many nodes are laid out (smoke checks).
func (g *GraphPane) Nodes() int { return len(g.layout.Nodes) }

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

// SelectStage selects a node as if clicked (smoke checks).
func (g *GraphPane) SelectStage(id int64) {
	if n, ok := g.layout.Nodes[id]; ok {
		g.MouseDown(appkit.Point{X: n.X + 1, Y: n.Y + 1})
	}
}

// Draw implements appkit.CanvasHandler.
func (g *GraphPane) Draw(appkit.Rect) {
	if g.plan == nil {
		return
	}

	edge := appkit.SystemColor("tertiaryLabelColor")
	for _, e := range g.layout.Edges {
		appkit.StrokeCurve(appkit.Point(e.A), appkit.Point(e.B), 1.5, edge)
	}

	pal := g.palette()
	border := appkit.SystemColor("separatorColor")
	accent := appkit.SystemColor("controlAccentColor")
	title := appkit.UIFont(graphTitleSize, appkit.WeightSemibold, false)
	small := appkit.UIFont(graphDetailSize, appkit.WeightRegular, true)
	maxSlot := float64(max(g.plan.MaxSlotMs(), 1))
	w, h := g.layout.NodeW, g.layout.NodeH
	k := w / plan.NodeWidth // the text boxes' scale
	inset, textW := 10*k, w-20*k

	for _, st := range g.plan.Stages {
		n, ok := g.layout.Nodes[st.ID]
		if !ok { // left out of the layout at its node cap
			continue
		}

		r := appkit.MakeRect(n.X, n.Y, w, h)
		inks := g.inks.node(pal, st.ID, slotShare(st.SlotMs, maxSlot))

		appkit.FillRoundedRect(r, 8*k, ink(inks.Fill))

		width, color := 1.0, border
		if st.ID == g.selected {
			width, color = 2.5, accent
		}

		appkit.StrokeRoundedRect(r, 8*k, width, color)

		appkit.DrawText(st.Name, appkit.MakeRect(n.X+inset, n.Y+7*k, textW, 16*k), title, ink(inks.Title))
		appkit.DrawText(msShort(st.SlotMs)+" slot · "+app.Count(uint64(st.RecordsWritten))+" rows", //nolint:gosec // non-negative
			appkit.MakeRect(n.X+inset, n.Y+25*k, textW, 14*k), small, ink(inks.Detail))

		if flags := g.plan.Flags(st); len(flags) > 0 {
			appkit.DrawText("⚠︎ "+flags[0], appkit.MakeRect(n.X+inset, n.Y+39*k, textW, 14*k), small, ink(inks.Flag))
		}
	}
}

// MouseDown implements appkit.CanvasHandler: selects the node under p.
func (g *GraphPane) MouseDown(p appkit.Point) {
	g.selected = -1

	for id, n := range g.layout.Nodes {
		if p.X >= n.X && p.X <= n.X+g.layout.NodeW && p.Y >= n.Y && p.Y <= n.Y+g.layout.NodeH {
			g.selected = id
		}
	}

	appkit.SetNeedsDisplay(g.Canvas)

	if g.selected >= 0 && g.onStage != nil {
		g.onStage(g.plan, g.selected)
	}
}
