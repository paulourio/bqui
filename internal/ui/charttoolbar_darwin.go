//go:build darwin

package ui

import (
	"fmt"
	"slices"
	"strings"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/chartdata"
	"github.com/paulourio/bqui/internal/colorscale"
	"github.com/paulourio/bqui/internal/colstyle"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/results"
)

// maxPickerItems bounds a column picker's items (a result may have
// 10,000 columns); a final disabled item counts the rest.
const maxPickerItems = 1000

// chartKinds are the Type picker's items, in order.
var chartKinds = []struct {
	kind  chartdata.Kind
	title string
}{
	{chartdata.Line, "Line"},
	{chartdata.Bar, "Bar"},
	{chartdata.Stacked, "Stacked Bar"},
	{chartdata.Heatmap, "Heatmap"},
}

// chartScales are the Scale picker's items, in order.
var chartScales = []struct {
	scale chartdata.Scale
	title string
}{
	{chartdata.Linear, "Linear"},
	{chartdata.Log10, "Log10"},
	{chartdata.Percent, "100%"},
}

// chartHeats are the heatmap colour picker's items, in order, titled by
// their anchors as the legend names them; the picker's tooltip carries
// the mode's full title (colorscale.Mode.Title).
var chartHeats = []struct {
	heat  chartdata.HeatColors
	title string
}{
	{chartdata.GradientMinAvgMax, "Min · Avg · Max"},
	{chartdata.GradientPercentiles, "p10 · p50 · p90"},
}

var chartAggs = []struct {
	agg   chartdata.Agg
	title string
}{
	{chartdata.Sum, "Sum"},
	{chartdata.Avg, "Average"},
	{chartdata.Min, "Minimum"},
	{chartdata.Max, "Maximum"},
	{chartdata.Count, "Count"},
}

var chartOrders = []struct {
	order chartdata.Order
	title string
	byY   bool
}{
	{chartdata.XAsc, "X Ascending", false},
	{chartdata.XDesc, "X Descending", false},
	{chartdata.YAsc, "Y Ascending", true},
	{chartdata.YDesc, "Y Descending", true},
}

// chartRows are a heatmap's row order picker's items, in order.
var chartRows = []struct {
	rows  chartdata.RowOrder
	title string
}{
	{chartdata.RowsTotalDesc, "Total Descending"},
	{chartdata.RowsTotalAsc, "Total Ascending"},
	{chartdata.RowsNameAsc, "Name Ascending"},
	{chartdata.RowsNameDesc, "Name Descending"},
}

// Toolbar geometry, in points.
const (
	pickerMaxWidth = 140.0 // a picker's title is cut with "…" past this
	toolbarGap     = 6.0   // between groups
	toolbarRowH    = 22.0
)

// Picker indexes, in the toolbar's order (pickers, groups, pickerLabels).
const (
	pickKind = iota
	pickX
	pickY
	pickBreakdown
	pickAgg
	pickSort
	pickRows
	pickScale
	pickHeat
)

// pickerLabels name the pickers in the "⋯" pull-down (pickerLabel).
var pickerLabels = []string{"Type", "X", "Y", "By", "Aggregation", "Sort", "Rows", "Scale", "Colours"}

// sortLabelHeat names the Sort picker of a heatmap, whose rows have
// their own picker.
const sortLabelHeat = "Columns"

// chartToolbar is the pickers over the chart: Type, X, Y, Breakdown,
// Aggregation, Sort (a heatmap's columns), a heatmap's row order, Scale
// and a heatmap's colours, in one row.
// The pickers that do not fit move, from the right, into a trailing "⋯"
// pull-down, as submenus that show their current value; the Copy
// button is pinned to the toolbar's trailing edge, "Running…" beside it.
type chartToolbar struct {
	p    *ChartPane
	View objc.ID

	Kind, X, Y, Breakdown, Agg, Sort, Rows, Scale, Heat objc.ID
	More                                                objc.ID // "⋯"
	running                                             objc.ID
	// sortLabel is "Columns" before Sort, shown for a heatmap.
	sortLabel objc.ID
	heatmap   bool // the menus were last built for a heatmap
	// Copy copies the chart as an image; enabled while one is drawn.
	Copy objc.ID

	// groups hold one picker each (with its label), in the order of
	// pickers. off: a group with nothing to pick here (Rows and Heat,
	// unless the chart is a heatmap); over: the pickers in "⋯" after the
	// last layout.
	groups  []objc.ID
	pickers []objc.ID
	off     []bool
	over    []int
	// items and sel are each picker's menu as last built, for "⋯".
	items  [][]appkit.MenuItem
	sel    []int
	laying bool
	queued bool // a relayout is queued (relayoutSoon)

	// key is what the menus were last built from; dirty: they wait for
	// the tab to show.
	key   toolbarKey
	built bool
	dirty bool
	Syncs int // menu rebuilds (smoke checks)
}

// toolbarKey is what the pickers' menus depend on.
type toolbarKey struct {
	cols     *results.Column // the column slice's identity (the grid's own)
	ncols    int
	picks    string // the effective picks, printed
	order    chartdata.Order
	category bool
	noChart  bool
}

func newChartToolbar(p *ChartPane) *chartToolbar {
	t := &chartToolbar{p: p}
	t.Kind, t.X, t.Breakdown = appkit.MenuPopUp(false), appkit.MenuPopUp(false), appkit.MenuPopUp(false)
	t.Y = appkit.MenuPopUp(true)
	t.Agg, t.Sort, t.Heat = appkit.MenuPopUp(false), appkit.MenuPopUp(false), appkit.MenuPopUp(false)
	t.Scale, t.Rows = appkit.MenuPopUp(false), appkit.MenuPopUp(false)
	t.pickers = []objc.ID{t.Kind, t.X, t.Y, t.Breakdown, t.Agg, t.Sort, t.Rows, t.Scale, t.Heat}
	t.off, t.items, t.sel = make([]bool, len(t.pickers)), make([][]appkit.MenuItem, len(t.pickers)), make([]int, len(t.pickers))
	t.More = appkit.MenuPopUp(true)
	appkit.SetPopUpMenu(t.More, []appkit.MenuItem{{Title: "⋯"}}, -1)
	objc.Msg(t.More, "setToolTip:", objc.String("More pickers"))

	label := func(s string) objc.ID {
		l := appkit.Label(s, 11)
		objc.Msg(l, "setTextColor:", appkit.SystemColor("secondaryLabelColor"))

		return l
	}

	for _, b := range t.pickers {
		appkit.Activate(appkit.LessOrEqualConst(appkit.Anchor(b, "widthAnchor"), pickerMaxWidth))
		appkit.SetCompressionResistance(b, appkit.OrientHorizontal, appkit.PriorityDefaultLow)

		if cell := objc.Msg(b, "cell"); cell != objc.Nil {
			objc.Msg(cell, "setLineBreakMode:", lineBreakTruncatingTail)
		}
	}

	t.sortLabel = label(sortLabelHeat)
	appkit.SetHidden(t.sortLabel, true) // a hidden view leaves its stack

	t.groups = []objc.ID{
		appkit.HStack(4, t.Kind), appkit.HStack(4, label("X"), t.X), appkit.HStack(4, label("Y"), t.Y),
		appkit.HStack(4, label("By"), t.Breakdown), appkit.HStack(4, t.Agg), appkit.HStack(4, t.sortLabel, t.Sort),
		appkit.HStack(4, label("Rows"), t.Rows), appkit.HStack(4, t.Scale), appkit.HStack(4, t.Heat),
	}

	t.running = appkit.Label("Running…", 11)
	objc.Msg(t.running, "setTextColor:", appkit.SystemColor("secondaryLabelColor"))
	appkit.SetHidden(t.running, true)

	t.Copy = appkit.IconButton(copyIcon, chartCopyTip, p.CopyImage)
	appkit.SetIconEnabled(t.Copy, false)

	t.View = appkit.NewCanvas(toolbarBox{}) // flipped: the row hangs from the top
	appkit.UseAutoLayout(t.View)

	for _, g := range append(slices.Clone(t.groups), t.More) {
		objc.Msg(g, "setTranslatesAutoresizingMaskIntoConstraints:", true) // placed by layout
		objc.Msg(t.View, "addSubview:", g)
	}

	appkit.SetHidden(t.More, true)

	appkit.UseAutoLayout(t.running)
	objc.Msg(t.View, "addSubview:", t.running)
	objc.Msg(t.View, "addSubview:", t.Copy)

	appkit.Activate(
		appkit.EqualConst(appkit.Anchor(t.View, "heightAnchor"), toolbarRowH),
		appkit.Equal(appkit.Anchor(t.Copy, "trailingAnchor"), appkit.Anchor(t.View, "trailingAnchor"), 0),
		appkit.Equal(appkit.Anchor(t.Copy, "centerYAnchor"), appkit.Anchor(t.View, "topAnchor"), toolbarRowH/2),
		appkit.Equal(appkit.Anchor(t.running, "trailingAnchor"), appkit.Anchor(t.Copy, "leadingAnchor"), -toolbarGap),
		appkit.Equal(appkit.Anchor(t.running, "centerYAnchor"), appkit.Anchor(t.View, "topAnchor"), toolbarRowH/2),
	)

	objc.Msg(t.View, "setPostsFrameChangedNotifications:", true)
	resized := objc.TargetFor(t.View, func(objc.ID) { t.relayoutSoon() })
	objc.Msg(objc.Msg(objc.Cls("NSNotificationCenter"), "defaultCenter"),
		"addObserver:selector:name:object:",
		resized, objc.Sel(objc.ActionSelector), objc.String("NSViewFrameDidChangeNotification"), t.View)

	return t
}

// relayoutSoon lays the row out after the current layout pass, in which
// the width changed.
func (t *chartToolbar) relayoutSoon() {
	if t.queued {
		return
	}

	t.queued = true
	t.p.main(func() {
		t.queued = false
		t.layout()
	})
}

// toolbarBox is the toolbar's flipped container; it draws nothing.
type toolbarBox struct{}

func (toolbarBox) Draw(appkit.Rect)       {}
func (toolbarBox) MouseDown(appkit.Point) {}

// layout places, in one row beside "Running…" and Copy, the leading groups that
// fit (fitRow), and moves the rest into "⋯" after them. Main thread;
// O(pickers), plus the overflowed pickers' menus.
func (t *chartToolbar) layout() {
	if t.laying {
		return
	}

	t.laying = true
	defer func() { t.laying = false }()

	avail := appkit.ViewBounds(t.View).Size.Width - objc.Send[appkit.Size](t.running, "fittingSize").Width -
		objc.Send[appkit.Size](t.Copy, "fittingSize").Width - 2*toolbarGap
	if avail <= 0 {
		return
	}

	active := make([]int, 0, len(t.groups))
	widths := make([]float64, 0, len(t.groups))

	for i, g := range t.groups {
		if !t.off[i] {
			active = append(active, i)
			widths = append(widths, min(objc.Send[appkit.Size](g, "fittingSize").Width, avail))
		}
	}

	moreW := objc.Send[appkit.Size](t.More, "fittingSize").Width
	n := fitRow(widths, avail, toolbarGap, moreW)
	t.over = active[n:]
	x := 0.0

	for i, g := range t.groups {
		appkit.SetHidden(g, t.off[i] || slices.Contains(t.over, i))
	}

	for k, i := range active[:n] {
		objc.Msg(t.groups[i], "setFrame:", appkit.MakeRect(x, 0, widths[k], toolbarRowH))
		x += widths[k] + toolbarGap
	}

	objc.Msg(t.More, "setFrame:", appkit.MakeRect(x, 0, moreW, toolbarRowH))
	appkit.SetHidden(t.More, len(t.over) == 0)
	t.fillMore()
}

// sync shows "Running…" and rebuilds the pickers' menus when what they
// depend on changed (the columns, the picks, the order, the X class) and
// the tab is visible; a hidden tab rebuilds when it shows. Building is
// O(columns) (at most maxPickerItems items a picker), so it stays off the
// path of run updates that change nothing here.
func (t *chartToolbar) sync() {
	p := t.p
	appkit.SetHidden(t.running, !p.life.Running())
	appkit.SetIconEnabled(t.Copy, p.CanCopyImage())

	picks, cols := p.effective()
	picks = picks.WithDisplay(chartdata.Picks{}) // the canvas menu owns these settings
	key := toolbarKey{
		ncols: len(cols), picks: fmt.Sprintf("%+v", picks), order: p.resolved.Picks.Order,
		category: p.shown != nil && p.shown.X.Category, noChart: p.resolved.NoChart != "",
	}

	if len(cols) > 0 {
		key.cols = &cols[0]
	}

	if t.built && key == t.key {
		return
	}

	if !p.visible && t.built {
		t.dirty = true

		return
	}

	t.key, t.built, t.dirty = key, true, false
	t.Syncs++
	t.rebuild(picks, cols)
	t.layout()
}

// rebuild fills the pickers from picks and cols.
func (t *chartToolbar) rebuild(picks chartdata.Picks, cols []results.Column) {
	p := t.p
	menus := chartdata.MenusFor(picks, cols)
	has := len(cols) > 0

	kinds := make([]appkit.MenuItem, 0, len(chartKinds))
	sel := 0

	for i, k := range chartKinds {
		kind := k.kind
		kinds = append(kinds, appkit.MenuItem{Title: k.title, Run: func() { t.change(func(q *chartdata.Picks) { q.Kind = kind }) }})

		if k.kind == picks.Kind {
			sel = i
		}
	}

	t.setMenu(pickKind, kinds, sel)

	xs, xsel := t.columnItems(menus.X, false, func(q *chartdata.Picks, name string) { q.X = name }, func(q *chartdata.Picks) { q.X = "" })
	t.setMenu(pickX, xs, xsel)

	none := appkit.MenuItem{Title: "None", Run: func() { t.change(func(q *chartdata.Picks) { q.Breakdown = "" }) }}
	bs, bsel := t.columnItems(menus.Breakdown, false, func(q *chartdata.Picks, name string) { q.Breakdown = name }, func(q *chartdata.Picks) { q.Breakdown = "" })
	t.setMenu(pickBreakdown, append([]appkit.MenuItem{none}, bs...), bsel+1)

	ys, _ := t.columnItems(menus.Y, true, toggleY, func(*chartdata.Picks) {})
	t.setMenu(pickY, append([]appkit.MenuItem{{Title: yTitle(picks.Y)}}, ys...), -1)

	tip := "None"
	if len(picks.Y) > 0 {
		tip = strings.Join(picks.Y, ", ")
	}

	objc.Msg(t.Y, "setToolTip:", objc.String("Y: "+tip))

	aggs := make([]appkit.MenuItem, 0, len(chartAggs))
	for _, a := range chartAggs {
		agg := a.agg
		aggs = append(aggs, appkit.MenuItem{Title: a.title, Run: func() { t.change(func(q *chartdata.Picks) { q.Agg = agg }) }})
	}

	t.setMenu(pickAgg, aggs, int(picks.Agg))

	category := p.shown != nil && p.shown.X.Category
	orders := make([]appkit.MenuItem, 0, len(chartOrders))
	osel := 0

	for i, o := range chartOrders {
		order := o.order
		orders = append(orders, appkit.MenuItem{
			Title: o.title, Disabled: o.byY && !category,
			Run: func() { t.change(func(q *chartdata.Picks) { q.Order = order }) },
		})

		if o.order == p.resolved.Picks.Order && p.resolved.X >= 0 || p.resolved.NoChart != "" && o.order == picks.Order {
			osel = i
		}
	}

	t.setMenu(pickSort, orders, osel)
	t.rebuildRows(picks)
	t.rebuildHeat(picks)

	for _, b := range t.pickers {
		objc.Msg(b, "setEnabled:", has)
	}

	t.rebuildScale(picks, has)
	objc.Msg(t.More, "setEnabled:", has)
}

// rebuildScale fills the Scale picker: Linear, Log10 (lines and bars)
// and 100% (bars and stacked bars); the scales a chart type does not
// offer are disabled with a tooltip that says why. A heatmap offers only
// Linear: there the picker is disabled and its tooltip says why.
func (t *chartToolbar) rebuildScale(picks chartdata.Picks, has bool) {
	why := scaleNotOffered(picks.Kind)
	items := make([]appkit.MenuItem, 0, len(chartScales))
	sel := 0

	for i, sc := range chartScales {
		scale := sc.scale
		off := !picks.Kind.Offers(scale)
		it := appkit.MenuItem{Title: sc.title, Disabled: off, Run: func() { t.change(func(q *chartdata.Picks) { q.Scale = scale }) }}

		if off {
			it.ToolTip = scaleItemNotOffered(picks.Kind, scale)
		}

		items = append(items, it)

		if sc.scale == picks.Scale && !off {
			sel = i
		}
	}

	t.setMenu(pickScale, items, sel)
	objc.Msg(t.Scale, "setEnabled:", has && why == "")

	tip := "Y scale"
	if why != "" {
		tip = why
	}

	objc.Msg(t.Scale, "setToolTip:", objc.String(tip))
}

// scaleNotOffered is why a chart of kind k offers no scale but Linear
// ("" when it offers another).
func scaleNotOffered(k chartdata.Kind) string {
	if k == chartdata.Heatmap {
		return "Other scales are not offered for heatmaps: the colour modes cover the spread."
	}

	return ""
}

// scaleItemNotOffered is the tooltip of scale s in the picker of a chart
// of kind k that does not offer it.
func scaleItemNotOffered(k chartdata.Kind, s chartdata.Scale) string {
	switch {
	case s == chartdata.Log10 && k == chartdata.Stacked:
		return "A log scale is not offered for stacked bars: their segments add up from zero."
	case s == chartdata.Log10:
		return "A log scale is not offered for heatmaps."
	case s == chartdata.Percent:
		return "100% is offered for bars and stacked bars."
	}

	return ""
}

// rebuildHeat fills the heatmap colour picker, shown for a heatmap only.
func (t *chartToolbar) rebuildHeat(picks chartdata.Picks) {
	items := make([]appkit.MenuItem, 0, len(chartHeats))
	sel := 0

	for i, h := range chartHeats {
		heat := h.heat
		items = append(items, appkit.MenuItem{Title: h.title, Run: func() { t.change(func(q *chartdata.Picks) { q.Heat = heat }) }})

		if h.heat == picks.Heat {
			sel = i
		}
	}

	t.setMenu(pickHeat, items, sel)
	objc.Msg(t.Heat, "setToolTip:", objc.String("Heatmap colours: "+heatMode(chartHeats[sel].heat).Title()))
	t.off[pickHeat] = picks.Kind != chartdata.Heatmap
}

// rebuildRows fills a heatmap's row order picker, and labels Sort
// "Columns" beside it; both show for a heatmap only.
func (t *chartToolbar) rebuildRows(picks chartdata.Picks) {
	items := make([]appkit.MenuItem, 0, len(chartRows))
	sel := 0

	for i, r := range chartRows {
		rows := r.rows
		items = append(items, appkit.MenuItem{Title: r.title, Run: func() { t.change(func(q *chartdata.Picks) { q.Rows = rows }) }})

		if r.rows == picks.Rows {
			sel = i
		}
	}

	t.setMenu(pickRows, items, sel)
	objc.Msg(t.Rows, "setToolTip:", objc.String("Order of the heatmap's rows"))

	t.heatmap = picks.Kind == chartdata.Heatmap
	t.off[pickRows] = !t.heatmap
	appkit.SetHidden(t.sortLabel, !t.heatmap)

	tip := "Order of the X groups"
	if t.heatmap {
		tip = "Order of the heatmap's columns"
	}

	objc.Msg(t.Sort, "setToolTip:", objc.String(tip))
}

// pickerLabel names picker i in "⋯": Sort is "Columns" on a heatmap.
func (t *chartToolbar) pickerLabel(i int) string {
	if i == pickSort && t.heatmap {
		return sortLabelHeat
	}

	return pickerLabels[i]
}

// yTitle is the Y pull-down's title: the picked names, or the first ones
// and a count when there are more than two (the tooltip lists them all).
func yTitle(y []string) string {
	switch {
	case len(y) == 0:
		return "None"
	case len(y) <= 2:
		return strings.Join(y, ", ")
	}

	return fmt.Sprintf("%s +%d", y[0], len(y)-1)
}

// Pickers are the toolbar's pickers in its row and "Running…", for smoke
// checks of their place on screen.
func (p *ChartPane) Pickers() (pickers []objc.ID, running, toolbar objc.ID) {
	t := p.tb

	for i, b := range t.pickers {
		if !objc.Send[bool](t.groups[i], "isHidden") {
			pickers = append(pickers, b)
		}
	}

	return pickers, t.running, t.View
}

// Overflow is the "⋯" pull-down (hidden when every picker fits) and the
// pickers in it (smoke checks).
func (p *ChartPane) Overflow() (more objc.ID, pickers []objc.ID) {
	for _, i := range p.tb.over {
		pickers = append(pickers, p.tb.pickers[i])
	}

	return p.tb.More, pickers
}

// ScalePicker is the Y scale picker (smoke checks).
func (p *ChartPane) ScalePicker() objc.ID { return p.tb.Scale }

// HeatPicker is the heatmap colour picker (smoke checks).
func (p *ChartPane) HeatPicker() objc.ID { return p.tb.Heat }

// PickerSyncs counts the pickers' menu rebuilds (smoke checks).
func (p *ChartPane) PickerSyncs() int { return p.tb.Syncs }

func toggleY(q *chartdata.Picks, name string) {
	if i := slices.Index(q.Y, name); i >= 0 {
		q.Y = slices.Delete(slices.Clone(q.Y), i, i+1)
	} else {
		q.Y = append(slices.Clone(q.Y), name)
	}
}

// columnItems are a column picker's items (at most maxPickerItems, then a
// count of the rest) and the index of the picked one (-1 when none).
// pick applies a chosen column; a missing picked column, titled
// "✕ name (missing)", is removed for good with drop (Y: toggled off).
func (t *chartToolbar) columnItems(items []chartdata.Item, checks bool,
	pick func(*chartdata.Picks, string), drop func(*chartdata.Picks),
) ([]appkit.MenuItem, int) {
	out := make([]appkit.MenuItem, 0, min(len(items), maxPickerItems)+1)
	sel := -1

	for i, it := range items {
		if i == maxPickerItems {
			out = append(out, appkit.MenuItem{Title: fmt.Sprintf("%d more columns not listed", len(items)-i), Disabled: true})

			break
		}

		name := it.Name
		mi := appkit.MenuItem{Title: name, Disabled: !it.Usable && !it.Missing}

		switch {
		case it.Missing:
			mi.Title, mi.Secondary = "✕ "+name+" (missing)", true
			mi.Run = func() {
				t.change(func(q *chartdata.Picks) {
					if checks {
						toggleY(q, name)
					} else {
						drop(q)
					}
				})
			}
		default:
			mi.Run = func() { t.change(func(q *chartdata.Picks) { pick(q, name) }) }
		}

		if checks && it.Picked && !it.Missing {
			mi.Checked = func() bool { return true }
		}

		if it.Picked && sel < 0 {
			sel = len(out)
		}

		out = append(out, mi)
	}

	return out, sel
}

// change edits a copy of the effective picks (the automatic choice
// becomes the user's picks with this one change) and applies it.
func (t *chartToolbar) change(edit func(*chartdata.Picks)) {
	q, _ := t.p.effective()
	q.Y = slices.Clone(q.Y)
	edit(&q)
	t.p.setPicks(q)
}

// Menu titles for chart and legend title editing.
const (
	chartTitleMenu       = "Chart Title…"
	chartLegendShowTitle = "Show Title"
	chartLegendRename    = "Rename Title…"
)

// Menu implements appkit.CanvasMenuHandler: the chart's context menu,
// with the chart title, legend, number format, a heatmap's Show Values
// and the app-wide series palette.
func (p *ChartPane) Menu(appkit.Point) []appkit.MenuItem {
	items := []appkit.MenuItem{
		{Title: chartCopyTitle, Symbol: copyIcon.Symbol, Run: p.CopyImage, Enabled: p.CanCopyImage},
		{},
		{Title: chartTitleMenu, Symbol: "textformat", Run: p.promptChartTitle, Enabled: p.canEditDisplay},
		{Title: "Legend", Symbol: "list.bullet.rectangle", Submenu: &appkit.Menu{Title: "Legend", Items: p.legendItems()}},
		{Title: "Number Format", Symbol: "textformat.123", Submenu: &appkit.Menu{Title: "Number Format", Items: p.formatItems()}},
	}

	if picks, _ := p.effective(); picks.Kind == chartdata.Heatmap {
		show := !picks.HideValues
		items = append(items, appkit.MenuItem{
			Title: chartShowValues, Checked: func() bool { return show },
			Run: func() { p.tb.change(func(q *chartdata.Picks) { q.HideValues = show }) },
		})
	}

	items = append(items, appkit.MenuItem{Title: "Palette", Symbol: "paintpalette", Submenu: &appkit.Menu{Title: "Palette", Items: p.paletteItems()}})

	if rename := p.renameItems(); len(rename) > 0 {
		items = append(items, appkit.MenuItem{}, appkit.MenuItem{Title: chartRenameTitle, Symbol: "pencil", Submenu: &appkit.Menu{Title: chartRenameTitle, Items: rename}})
	}

	return items
}

// canEditDisplay reports whether canvas display options (chart title,
// legend position and legend title) can be edited safely now.
func (p *ChartPane) canEditDisplay() bool {
	return p.CanCopyImage() && !p.loadingPicks && !p.src.AwaitJob
}

// legendItems reads the saved choice, even when Automatic resolved to an edge.
func (p *ChartPane) legendItems() []appkit.MenuItem {
	titles := [...]string{
		chartdata.LegendAutomatic: "Automatic", chartdata.LegendTop: "Top",
		chartdata.LegendRight: "Right", chartdata.LegendBottom: "Bottom", chartdata.LegendLeft: "Left",
		chartdata.LegendInsideTopLeft: "Inside Top Left", chartdata.LegendInsideTopRight: "Inside Top Right",
		chartdata.LegendInsideBottomLeft: "Inside Bottom Left", chartdata.LegendInsideBottomRight: "Inside Bottom Right",
		chartdata.LegendHidden: "Hidden",
	}
	var items []appkit.MenuItem
	for i, title := range titles {
		pos := chartdata.LegendPosition(i)
		if pos == chartdata.LegendTop || pos == chartdata.LegendInsideTopLeft || pos == chartdata.LegendHidden {
			items = append(items, appkit.MenuItem{})
		}
		items = append(items, appkit.MenuItem{
			Title:   title,
			Checked: func() bool { return p.chosenPicks().Legend == pos },
			Enabled: p.canEditDisplay,
			Run: func() {
				q := p.chosenPicks()
				if q.Legend != pos {
					q.Legend = pos
					p.setPicks(q)
				}
			},
		})
	}

	legendVisible := func() bool {
		return p.canEditDisplay() && p.chosenPicks().Legend != chartdata.LegendHidden
	}
	hasTitleSource := func() bool {
		return legendVisible() && (p.chosenPicks().LegendTitle != "" || p.defaultLegendTitle() != "")
	}

	items = append(items,
		appkit.MenuItem{},
		appkit.MenuItem{
			Title:   chartLegendShowTitle,
			Checked: func() bool { return !p.chosenPicks().HideLegendTitle },
			Enabled: hasTitleSource,
			Run: func() {
				q := p.chosenPicks()
				q.HideLegendTitle = !q.HideLegendTitle
				p.setPicks(q)
			},
		},
		appkit.MenuItem{
			Title:   chartLegendRename,
			Enabled: legendVisible,
			Run:     p.promptLegendTitle,
		},
	)

	return items
}

// defaultLegendTitle is the shown chart's default legend field title
// ("" without a chart or without a single backing field).
func (p *ChartPane) defaultLegendTitle() string {
	if p.shown == nil {
		return ""
	}

	return p.shown.Titles(p.columnTitle()).Legend
}

// promptChartTitle asks for the optional chart title (empty clears it).
func (p *ChartPane) promptChartTitle() {
	ask := p.prompt
	if ask == nil {
		ask = appkit.Prompt
	}

	val, ok := ask("Chart Title", "Shown above the chart. Leave it empty to show none.", p.chosenPicks().Title)
	if !ok {
		return
	}

	title, err := chartdata.CleanTitle(val)
	if err != nil {
		p.refused = "Not changed: " + strings.TrimPrefix(err.Error(), "chartdata: ")
		p.sync()

		return
	}

	q := p.chosenPicks()
	if q.Title != title {
		q.Title = title
		p.setPicks(q)
	}
}

// promptLegendTitle asks for a custom legend title (empty or matching
// the field default reverts to the default; entering text also unhides).
func (p *ChartPane) promptLegendTitle() {
	ask := p.prompt
	if ask == nil {
		ask = appkit.Prompt
	}

	def := p.defaultLegendTitle()
	cur := p.chosenPicks().LegendTitle
	if cur == "" {
		cur = def
	}

	info := "Shown on the chart legend. Leave it empty to show none."
	if def != "" {
		info = "Shown on the chart legend. Leave it empty to show “" + def + "”."
	}

	val, ok := ask("Legend Title", info, cur)
	if !ok {
		return
	}

	cleaned, err := chartdata.CleanTitle(val)
	if err != nil {
		p.refused = "Not changed: " + strings.TrimPrefix(err.Error(), "chartdata: ")
		p.sync()

		return
	}

	q := p.chosenPicks()
	unhide := cleaned != ""
	if cleaned == def {
		cleaned = ""
	}

	if unhide {
		q.HideLegendTitle = false
	}

	q.LegendTitle = cleaned
	if !q.Equal(p.chosenPicks()) {
		p.setPicks(q)
	}
}

// chartRenameTitle is the context menu's submenu that renames the
// charted columns.
const chartRenameTitle = "Rename Column"

// renameItems are Rename Column's items: the X column, the Y columns and
// the breakdown of the chart shown, each by its title, renamed as in the
// results grid (so the grid shows the new name too). None without a
// chart. While a new run has no rows yet, the chart shown is the last
// run's: renaming a column the new grid lacks does nothing.
func (p *ChartPane) renameItems() []appkit.MenuItem {
	c := p.shown
	if c == nil || p.rename == nil {
		return nil
	}

	title := p.columnTitle()
	if title == nil {
		title = func(s string) string { return s }
	}

	var items []appkit.MenuItem

	add := func(role, column string) {
		items = append(items, appkit.MenuItem{
			Title: role + ": " + title(column) + "…",
			Run:   func() { p.promptRename(column, title(column)) },
		})
	}

	add("X", c.X.Name)

	for _, y := range c.Ys {
		add("Y", y)
	}

	if c.Breakdown != "" {
		add("Breakdown", c.Breakdown)
	}

	return items
}

// promptRename asks for a charted column's new name (current is its
// title now) and renames it in the grid.
func (p *ChartPane) promptRename(column, current string) {
	ask := p.prompt
	if ask == nil {
		ask = appkit.Prompt
	}

	if t, ok := ask("Rename Column", "Shown in the chart and in the results. Leave it empty to show “"+column+"”.", current); ok {
		p.rename(column, t)
	}
}

// chartShowValues is the heatmap's Show Values item.
const chartShowValues = "Show Values"

// formatItems are Number Format's items: Automatic (each Y column's
// format in the grid), then the grid's numeric formats, then Precision
// for the picked format. Automatic has no precision: picking it clears
// one.
func (p *ChartPane) formatItems() []appkit.MenuItem {
	picks, cols := p.effective()
	item := func(title string, k colstyle.FormatKind) appkit.MenuItem {
		it := appkit.MenuItem{Title: title, Checked: func() bool { return picks.Format == k }}
		if len(cols) > 0 {
			it.Run = func() {
				p.tb.change(func(q *chartdata.Picks) {
					q.Format = k
					if k == "" {
						q.Precision = colstyle.PrecisionAuto
					}
				})
			}
		}

		return it
	}

	items := []appkit.MenuItem{item("Automatic", ""), {}}

	for _, k := range colstyle.Kinds() {
		if _, ok := colstyle.NumberSpec(k); ok {
			items = append(items, item(colstyle.Title(k), k))
		}
	}

	prec := appkit.MenuItem{Title: chartPrecision, Symbol: "number"}
	if len(cols) > 0 && picks.Format != "" {
		prec.Submenu = &appkit.Menu{Title: chartPrecision, Items: p.precisionItems(picks)}
	}

	return append(items, appkit.MenuItem{}, prec)
}

// chartPrecision is Number Format's Precision item.
const chartPrecision = "Precision"

// precisionItems are Precision's items: Auto, then 0–6 decimals.
func (p *ChartPane) precisionItems(picks chartdata.Picks) []appkit.MenuItem {
	items := make([]appkit.MenuItem, 0, len(colstyle.Precisions)+1)

	for j, prec := range colstyle.Precisions {
		items = append(items, appkit.MenuItem{
			Title:   colstyle.PrecisionTitle(prec),
			Checked: func() bool { return picks.Precision == prec },
			Run:     func() { p.tb.change(func(q *chartdata.Picks) { q.Precision = prec }) },
		})

		if j == 0 {
			items = append(items, appkit.MenuItem{}) // Auto apart from 0–6
		}
	}

	return items
}

// paletteItems are Palette's items: the series palettes, app-wide.
func (p *ChartPane) paletteItems() []appkit.MenuItem {
	pals := colorscale.Palettes()
	items := make([]appkit.MenuItem, 0, len(pals))
	cur := p.palette()

	for _, pal := range pals {
		items = append(items, appkit.MenuItem{
			Title:   pal.Title(),
			Checked: func() bool { return pal == cur },
			Run: func() {
				if p.host.app != nil {
					p.host.app.SetChartPalette(pal)
				}
			},
		})
	}

	return items
}

// Copy Image's titles: the toolbar button's tooltip and the context
// menu's item.
const (
	chartCopyTip   = "Copy Chart as Image"
	chartCopyTitle = "Copy Image"
)

// CopyButton is the toolbar's Copy Image button (smoke checks).
func (p *ChartPane) CopyButton() objc.ID { return p.tb.Copy }

// CanCopyImage reports whether a chart is drawn to copy (main thread).
func (p *ChartPane) CanCopyImage() bool { return p.shown != nil && p.shown.HasY }

// chartImagePad is the margin around a copied chart, so its axis titles
// and labels do not touch the image's edges.
const chartImagePad = 16.0

// ImageSize is the size, in points, of the image Copy Image makes: the
// canvas with a chartImagePad margin on every side.
func (p *ChartPane) ImageSize() appkit.Size {
	b := appkit.ViewBounds(p.Canvas).Size

	return appkit.Size{Width: b.Width + 2*chartImagePad, Height: b.Height + 2*chartImagePad}
}

// CopyImage copies the chart as drawn, without the hover, to the
// pasteboard as an image (copyImage), inside a chartImagePad margin of
// the chart's background. Main thread.
func (p *ChartPane) CopyImage() {
	if !p.CanCopyImage() {
		return
	}

	b := appkit.ViewBounds(p.Canvas)
	hover, pointerIn := p.hover, p.pointerIn
	p.pointerIn = false
	p.clearHover()
	defer func() { p.hover, p.pointerIn = hover, pointerIn }()

	size := p.ImageSize()
	copyImage(p.main, p.notify, p.notifyError, "chart", p.Canvas, size, func() {
		appkit.FillRect(appkit.MakeRect(0, 0, size.Width, size.Height), p.look.background)
		appkit.WithTransform(func(t objc.ID) { objc.Msg(t, "translateXBy:yBy:", chartImagePad, chartImagePad) },
			func() { p.Draw(b) })
	})
}

// SetChartPalette makes pal every chart's series palette, in every
// window, and remembers it.
func (a *App) SetChartPalette(pal colorscale.Palette) {
	a.State.SetChartPalette(pal)

	for _, w := range a.windows {
		w.Chart.restyle()
	}

	for _, w := range a.results {
		w.panes.Chart.restyle()
	}
}
