//go:build darwin

package ui

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/results"
)

const (
	inspectorInset                  = 12.0
	inspectorCenteredInset          = 16.0
	charWrapTokenRunes              = 18
	lineBreakWordWrap        uint64 = 0
	lineBreakCharWrap        uint64 = 1
	tableAutoresizingUniform uint64 = 1
	metadataTimeout                 = 30 * time.Second
	metadataCacheTTL                = 5 * time.Minute
	segSchema                       = 0
	segDetails                      = 1
	segPreview                      = 2

	// A row's value tree beyond inspectorHeavyNodes nodes (or holding a
	// value to truncate) is built off the main thread: a nested row of 1M
	// values took 130–210 ms. "Loading…" shows only if it is not ready
	// after inspectorLoadingDelay.
	inspectorHeavyNodes   = 20_000
	inspectorLoadingDelay = 100 * time.Millisecond
)

// InspectorPane shows the selected object's schema and details.
type InspectorPane struct {
	View objc.ID

	be   app.Backend
	jobs app.JobsBackend
	fmt  app.Formatter

	title, subtitle, status objc.ID
	copyButton, actions     objc.ID // actions: Query, Insert Reference, Run Again
	queryButton, insertBtn  objc.ID
	runAgainBtn             objc.ID   // shown for jobs (see syncRunAgain)
	job                     *jobAgain // the job shown, nil for other objects
	copyToActions           objc.ID   // copy button trailing → actions leading
	copyText                string    // what the copy button copies ("" hides it)
	seg                     *appkit.TabBar
	schema, details, values *appkit.Outline
	valueSrc                *valueSource
	schemaSrc               *schemaSource
	detailsSrc              *detailsSource
	s                       *Shell

	gen       uint64
	valuesGen uint64       // gen whose value tree is shown
	rj        rowJSONState // JSON view rows (inspector_json_darwin.go)
	current   app.ObjectInfo
	table     *bigquery.Table // current table/view metadata (nil otherwise)

	schemaEmpty   objc.ID // "This table has no columns." (Schema tab, no fields)
	preview       *ResultsPane
	previewHolder objc.ID
	viewPrompt    objc.ID
	promptText    objc.ID
	previewFor    string // FullID whose preview is loaded or offered
	wantSeg       int    // tab the user last picked (kept across objects)

	schemaResizeObs objc.ID
	fittingSchema   bool
	refitPending    bool // a refit after expand/collapse is queued
	lastSchemaW     float64

	cacheMu sync.Mutex
	cache   map[string]cached
}

type cached struct {
	v  any
	at time.Time
}

func newInspectorPane(s *Shell, be app.Backend) *InspectorPane {
	p := &InspectorPane{s: s, be: be, cache: make(map[string]cached)}
	p.schemaSrc = &schemaSource{}
	p.detailsSrc = &detailsSource{}

	p.schema = appkit.NewOutline(p.schemaSrc, appkit.OutlineOptions{
		Columns: []appkit.Column{ // in schemaColumnIDs order
			{ID: "name", Title: "Field name", Width: 118, MinWidth: 40},
			{ID: "type", Title: "Type", Width: 62, MinWidth: 30},
			{ID: "attr", Title: "Attr", Width: 30, MinWidth: 20},
			{ID: "description", Title: "Description", Width: 126, MinWidth: 40},
		},
		Alternating:         true,
		AutomaticRowHeights: true,
		NoHorizontalScroll:  true,
		Menu:                p.schemaMenu,
		// Name and Type widths follow the rows on show.
		OnExpanded:     func(uint64) { p.refitSchemaSoon() },
		OnCollapse:     func(uint64) { p.refitSchemaSoon() },
		OnColumnsMoved: func() { p.s.recordSchemaColumns(p.schema.ColumnOrder()) },
	})
	objc.Msg(p.schema.View, "setColumnAutoresizingStyle:", tableAutoresizingUniform)
	objc.Msg(p.schema.Scroll, "setPostsFrameChangedNotifications:", true)
	p.schemaResizeObs = objc.NewTarget(func(objc.ID) { p.fitSchemaColumnsIfResized() })
	objc.Msg(objc.Msg(objc.Cls("NSNotificationCenter"), "defaultCenter"),
		"addObserver:selector:name:object:",
		p.schemaResizeObs, objc.Sel(objc.ActionSelector), objc.String("NSViewFrameDidChangeNotification"), p.schema.Scroll)

	p.details = appkit.NewOutline(p.detailsSrc, appkit.OutlineOptions{
		Columns: []appkit.Column{
			{ID: "key", Title: "Property", Width: 130, MinWidth: 70},
			{ID: "value", Title: "Value", Width: 160, MinWidth: 100},
		},
		Menu:                p.detailsMenu,
		AutomaticRowHeights: true,
		NoHorizontalScroll:  true,
	})

	p.title = appkit.WrappingLabel("No selection", 0)
	objc.Msg(p.title, "setFont:", objc.Msg(objc.Cls("NSFont"), "boldSystemFontOfSize:", 14.0))
	p.subtitle = appkit.WrappingLabel("Select a table, view, routine or model in the explorer.", 0)
	objc.Msg(p.subtitle, "setTextColor:", objc.Msg(objc.Cls("NSColor"), "secondaryLabelColor"))
	p.status = appkit.SecondaryLabel("")
	p.seg = appkit.NewTabBar([]string{"Schema", "Details", "Preview"}, func(i int) {
		p.wantSeg = i
		p.showSegment(i)
		p.s.recordInspectorTab(i)
	})

	// The copy button and the editor actions form one icon group at the
	// trailing edge of the title row; the title fills the row before it
	// and wraps there. The insert arrow points left, from the inspector
	// toward the editor.
	// Icon buttons have a fixed frame and highlight on hover, so they read
	// as clickable.
	p.copyButton = appkit.IconButton(appkit.SymbolImage("doc.on.doc", "Copy ID"), "Copy ID", func() { appkit.CopyToPasteboard(p.copyText) })
	p.queryButton = appkit.IconButton(appkit.SymbolImage("magnifyingglass", "Query"), "Query", p.QueryCurrent)
	p.insertBtn = appkit.IconButton(appkit.MirroredSymbolImage("text.insert", "Insert Reference"), "Insert Reference", p.InsertCurrent)
	p.runAgainBtn = appkit.IconButton(appkit.SymbolImage("play", runAgainTitle), runAgainTitle, p.RunAgain)
	// The title takes the row's spare width.
	appkit.SetHuggingPriority(p.title, 0, hugLowest)

	p.actions = objc.Msg(objc.Cls("NSStackView"), "stackViewWithViews:", objc.Array(p.queryButton, p.insertBtn, p.runAgainBtn))
	objc.Msg(p.actions, "setSpacing:", actionSpacing)
	// A stack view hugs weakly; without this it stretches over the title's
	// space and its icons drift left with the leading gravity. A stack has
	// no intrinsic size, so content hugging would not apply here.
	objc.Msg(p.actions, "setHuggingPriority:forOrientation:", float32(hugRequired), int64(0))

	p.View = appkit.NewView()
	content := appkit.NewView()

	for _, v := range []objc.ID{p.title, p.copyButton, p.subtitle, p.actions, p.seg.View, content} {
		appkit.UseAutoLayout(v)
		objc.Msg(p.View, "addSubview:", v)
	}

	appkit.AddFilling(content, p.schema.Scroll, 0)
	appkit.AddFilling(content, p.details.Scroll, 0)

	p.valueSrc = &valueSource{}
	p.values = appkit.NewOutline(p.valueSrc, appkit.OutlineOptions{
		Columns: []appkit.Column{
			{ID: "name", Title: "Name", Width: 100, MinWidth: 60},
			{ID: "type", Title: "Type", Width: 86, MinWidth: 50},
			{ID: "value", Title: "Value", Width: 104, MinWidth: 80},
		},
		AutomaticRowHeights: true,
		NoHorizontalScroll:  true,
		Menu:                p.valueMenu,
	})
	appkit.AddFilling(content, p.values.Scroll, 0)
	appkit.AddFilling(content, p.newRowJSONView(), 0)
	appkit.AddFilling(content, p.newPreview(), 0)
	appkit.AddCenteredWrapping(content, p.status, inspectorCenteredInset)

	p.schemaEmpty = appkit.SecondaryLabel("")
	appkit.AddCenteredWrapping(content, p.schemaEmpty, inspectorCenteredInset)
	appkit.SetHidden(p.schemaEmpty, true)

	safeTop := objc.Msg(objc.Msg(p.View, "safeAreaLayoutGuide"), "topAnchor")
	lead, trail := appkit.Anchor(p.View, "leadingAnchor"), appkit.Anchor(p.View, "trailingAnchor")
	subtitleTop := appkit.Equal(appkit.Anchor(p.subtitle, "topAnchor"), appkit.Anchor(p.title, "bottomAnchor"), subtitleGap)
	objc.Msg(subtitleTop, "setPriority:", subtitlePullPrio)
	appkit.Activate(
		appkit.Equal(appkit.Anchor(p.title, "topAnchor"), safeTop, inspectorInset),
		appkit.Equal(appkit.Anchor(p.title, "leadingAnchor"), lead, inspectorInset),
		// A wrapping label has no intrinsic width, so the title is pinned
		// to the icons: with only an upper bound it collapses.
		appkit.Equal(appkit.Anchor(p.title, "trailingAnchor"), appkit.Anchor(p.copyButton, "leadingAnchor"), -copyGap),
		appkit.Equal(appkit.Anchor(p.copyButton, "firstBaselineAnchor"), appkit.Anchor(p.title, "firstBaselineAnchor"), 0),
		// The copy button keeps its frame while hidden, so it pins the
		// actions to the title's first line whether or not it shows.
		appkit.Equal(appkit.Anchor(p.actions, "centerYAnchor"), appkit.Anchor(p.copyButton, "centerYAnchor"), 0),
		appkit.Equal(appkit.Anchor(p.actions, "trailingAnchor"), trail, -inspectorInset),
		// The subtitle sits under the title, and under the icons when they
		// reach lower than the title's line; it spans the full width, so
		// a long subtitle would otherwise run beneath them.
		appkit.GreaterOrEqual(appkit.Anchor(p.subtitle, "topAnchor"), appkit.Anchor(p.title, "bottomAnchor"), subtitleGap),
		appkit.GreaterOrEqual(appkit.Anchor(p.subtitle, "topAnchor"), appkit.Anchor(p.copyButton, "bottomAnchor"), subtitleGap),
		appkit.GreaterOrEqual(appkit.Anchor(p.subtitle, "topAnchor"), appkit.Anchor(p.actions, "bottomAnchor"), subtitleGap),
		subtitleTop,
		appkit.Equal(appkit.Anchor(p.subtitle, "leadingAnchor"), lead, inspectorInset),
		appkit.Equal(appkit.Anchor(p.subtitle, "trailingAnchor"), trail, -inspectorInset),
		appkit.Equal(appkit.Anchor(p.seg.View, "topAnchor"), appkit.Anchor(p.subtitle, "bottomAnchor"), segGap),
		appkit.Equal(appkit.Anchor(p.seg.View, "leadingAnchor"), lead, inspectorInset),
		appkit.Equal(appkit.Anchor(p.seg.View, "trailingAnchor"), trail, -inspectorInset),
		appkit.Equal(appkit.Anchor(content, "topAnchor"), appkit.Anchor(p.seg.View, "bottomAnchor"), 8),
		appkit.Equal(appkit.Anchor(content, "leadingAnchor"), lead, 0),
		appkit.Equal(appkit.Anchor(content, "trailingAnchor"), trail, 0),
		appkit.Equal(appkit.Anchor(content, "bottomAnchor"), appkit.Anchor(p.View, "bottomAnchor"), 0),
	)

	// The copy button sits just before the actions; setActions drops the
	// gap when they are hidden (jobs), so it then ends at the inset. The
	// constraint is retained because setActions changes it later.
	p.copyToActions = objc.Retain(appkit.Equal(appkit.Anchor(p.copyButton, "trailingAnchor"), appkit.Anchor(p.actions, "leadingAnchor"), -actionSpacing))
	appkit.Activate(p.copyToActions)
	p.setActions(app.ObjectInfo{}, "")

	p.setState(stateEmpty)

	return p
}

type inspectorState int

const (
	stateEmpty inspectorState = iota
	stateLoading
	stateError
	stateReady
	stateValue
	stateJSON // a row as JSON (inspector_json_darwin.go)
)

func (p *InspectorPane) setState(st inspectorState) {
	appkit.SetHidden(p.seg.View, st != stateReady)
	appkit.SetHidden(p.status, st == stateReady || st == stateValue || st == stateJSON)
	appkit.SetHidden(p.values.Scroll, st != stateValue)
	appkit.SetHidden(p.rj.text.Scroll, st != stateJSON)

	if st != stateReady {
		appkit.SetHidden(p.schemaEmpty, true)
		appkit.SetHidden(p.schema.Scroll, true)
		appkit.SetHidden(p.details.Scroll, true)
		appkit.SetHidden(p.previewHolder, true)
	}
}

// ShowSections shows prepared detail sections (plan stages).
func (p *InspectorPane) ShowSections(title, subtitle string, sections []app.Section) {
	p.s.recordInspected(nil)
	p.gen++
	p.current = app.ObjectInfo{Kind: app.KindPlaceholder, Name: title}

	p.setTitle(title)
	p.setSubtitle(subtitle)
	p.setActions(app.ObjectInfo{}, "")
	p.schemaSrc.set(nil)
	p.detailsSrc.set(sections)
	p.schema.Reload(0)
	p.details.Reload(0)
	p.details.Expand(0, true)
	p.seg.SetEnabled(segSchema, false)
	p.seg.SetEnabled(segPreview, false)
	p.table = nil
	p.resetPreview()
	p.setState(stateReady)
	p.seg.Select(segDetails)
	p.showSegment(segDetails)
}

// ShowRow shows one result row as a typed value tree, revealing and
// selecting focus (a value path such as "items[1].sku"; "" for none).
func (p *InspectorPane) ShowRow(fields []results.Field, row []any, index int64, focus string) {
	p.s.recordInspected(nil)
	p.gen++
	p.current = app.ObjectInfo{Kind: app.KindPlaceholder, Name: "Row " + app.Count(uint64(index+1))} //nolint:gosec // non-negative

	p.setTitle(p.current.Name)
	p.setSubtitle("result row · " + strconv.Itoa(len(fields)) + " fields")
	p.setActions(app.ObjectInfo{}, "")
	p.rj.row = &inspectedRow{fields: fields, row: row, index: index, focus: focus}

	build := func() *valueSource {
		src := &valueSource{}
		src.set(results.Tree(fields, row))

		return src
	}

	if !results.HeavyTree(fields, row, inspectorHeavyNodes) {
		p.showValues(build(), focus)

		return
	}

	gen := p.gen

	go func() {
		src := build()

		objc.Main(func() {
			if gen == p.gen {
				p.showValues(src, focus)
			}
		})
	}()

	time.AfterFunc(inspectorLoadingDelay, func() {
		objc.Main(func() {
			if gen == p.gen && p.valuesGen != gen {
				appkit.SetString(p.status, "Loading…")
				p.setState(stateLoading)
			}
		})
	})
}

// showValues shows a built value tree, revealing and selecting focus.
func (p *InspectorPane) showValues(src *valueSource, focus string) {
	p.valuesGen = p.gen
	*p.valueSrc = *src // the outline keeps its data source pointer
	p.values.Reload(0)
	p.setState(stateValue)

	if id, ok := p.valueSrc.byPath[focus]; ok {
		p.values.ExpandAll(p.valueSrc.ancestors(id))
		p.values.Select(id)
	}
}

// ValueRows reports visible value-tree rows and the selected path (smoke).
func (p *InspectorPane) ValueRows() (int64, string) {
	sel := p.values.Selected()
	if n, ok := p.valueSrc.nodes[sel]; ok {
		return p.values.Rows(), n.Path
	}

	return p.values.Rows(), ""
}

func (p *InspectorPane) valueMenu(item uint64) []appkit.MenuItem {
	n, ok := p.valueSrc.nodes[item]
	if !ok {
		return nil
	}

	return []appkit.MenuItem{
		{Title: "Copy Value", Symbol: "doc.on.doc", Run: func() { appkit.CopyToPasteboard(n.Display) }},
		{Title: "Copy Path", Symbol: "link", Run: func() { appkit.CopyToPasteboard(n.Path) }},
		{Title: "Insert Path in Editor", Symbol: "text.insert", Mirror: true, Run: func() { p.s.Editor.InsertText(n.Path) }},
	}
}

// valueSource flattens a ValueNode tree into outline handles.
type valueSource struct {
	nodes    map[uint64]*results.ValueNode
	children map[uint64][]uint64
	parent   map[uint64]uint64
	byPath   map[string]uint64
}

func (s *valueSource) set(tree []results.ValueNode) {
	s.nodes = make(map[uint64]*results.ValueNode)
	s.children = make(map[uint64][]uint64)
	s.parent = make(map[uint64]uint64)
	s.byPath = make(map[string]uint64)

	next := uint64(1)

	var add func(parent uint64, ns []results.ValueNode)

	add = func(parent uint64, ns []results.ValueNode) {
		for i := range ns {
			id := next
			next++
			s.nodes[id], s.parent[id], s.byPath[ns[i].Path] = &ns[i], parent, id
			s.children[parent] = append(s.children[parent], id)
			add(id, ns[i].Children)
		}
	}

	add(0, tree)
}

func (s *valueSource) ancestors(id uint64) []uint64 {
	var out []uint64
	for p := s.parent[id]; p != 0; p = s.parent[p] {
		out = append([]uint64{p}, out...)
	}

	return out
}

func (s *valueSource) Children(parent uint64) []uint64 { return s.children[parent] }
func (s *valueSource) Expandable(item uint64) bool     { return len(s.children[item]) > 0 }

func (s *valueSource) Cell(item uint64) appkit.OutlineCell {
	n, ok := s.nodes[item]
	if !ok || n == nil {
		return appkit.OutlineCell{}
	}

	return appkit.OutlineCell{Title: n.Name, Wrap: true, CharWrap: needsCharWrap(n.Name)}
}

func (s *valueSource) CellText(item uint64, column string) appkit.CellText {
	n, ok := s.nodes[item]
	if !ok || n == nil {
		return appkit.CellText{}
	}

	switch column {
	case "value":
		return appkit.CellText{
			Text:      n.Display,
			Secondary: n.Null || len(n.Children) > 0,
			Italic:    n.Null,
			Wrap:      true,
			CharWrap:  needsCharWrap(n.Display),
			Mono:      !n.Null && len(n.Children) == 0,
		}
	case "type":
		return appkit.CellText{Text: n.Type, Secondary: true, Wrap: true, CharWrap: needsCharWrap(n.Type)}
	}

	return appkit.CellText{}
}

func (p *InspectorPane) showSegment(i int) {
	// A table without columns shows a plain note in place of the schema.
	noColumns := len(p.schemaSrc.fields) == 0
	appkit.SetHidden(p.schemaEmpty, i != segSchema || !noColumns)
	appkit.SetHidden(p.schema.Scroll, i != segSchema || noColumns)
	appkit.SetHidden(p.details.Scroll, i != segDetails)
	appkit.SetHidden(p.previewHolder, i != segPreview)

	switch i {
	case segSchema:
		p.fitSchemaColumns(true)
	case segPreview:
		p.preparePreview()
	}
}

func (p *InspectorPane) fitSchemaColumnsIfResized() {
	clip := objc.Msg(p.schema.Scroll, "contentView")
	avail := appkit.ViewBounds(clip).Size.Width
	if avail <= 0 {
		avail = appkit.ViewBounds(p.schema.Scroll).Size.Width
	}

	if avail <= 0 || math.Abs(avail-p.lastSchemaW) <= 0.5 {
		return
	}

	p.fitSchemaColumns(false)
	objc.Main(func() { p.schema.InvalidateRowHeights() })
}

func (p *InspectorPane) fitSchemaColumns(invalidate bool) {
	if p.fittingSchema {
		return
	}

	clip := objc.Msg(p.schema.Scroll, "contentView")
	avail := appkit.ViewBounds(clip).Size.Width
	if avail <= 0 {
		avail = appkit.ViewBounds(p.schema.Scroll).Size.Width
	}

	if avail <= 0 {
		return
	}

	p.fittingSchema = true
	defer func() { p.fittingSchema = false }()

	p.lastSchemaW = avail

	// Each visible column wants its content on one line (over the rows
	// on show); Description, or Field name when Description is hidden or
	// sized by hand, takes what is left. Attr never shrinks: its codes do
	// not wrap. Columns the user sized keep their width.
	want := p.schema.ContentWidths()
	_, hasDesc := want["description"]
	_, descSized := p.schema.UserWidth("description")
	descFills := hasDesc && !descSized

	var (
		ids   []string
		needs []app.ColumnNeed
	)

	for _, id := range p.schema.ColumnOrder() {
		w, visible := want[id]
		if !visible {
			continue
		}

		need := app.ColumnNeed{Want: w, Min: schemaColumnMin[id], Fill: (id == "description" && descFills) || (id == "name" && !descFills)}

		if hand, ok := p.schema.UserWidth(id); ok {
			need = app.ColumnNeed{Want: hand, Min: hand}
		} else if id == "attr" {
			need.Min = w
		}

		ids = append(ids, id)
		needs = append(needs, need)
	}

	spacing := objc.Send[appkit.Size](p.schema.View, "intercellSpacing").Width
	widths := app.FitColumns(max(0, avail-float64(len(ids))*spacing), needs)

	changed := false

	for i, id := range ids {
		changed = changed || math.Abs(p.schema.ColumnWidth(id)-widths[i]) > 0.5
		p.schema.SetColumnWidth(id, widths[i])
	}

	// Rows measured at the old widths (a nested field shown while Field
	// name was narrow) would keep their wrapped heights.
	switch {
	case changed:
		p.schema.RemeasureRowHeights()
	case invalidate:
		p.schema.InvalidateRowHeights()
	}
}

// schemaColumnMin is how narrow each schema column may get before the
// columns overflow the pane (Attr is never narrower than its codes).
var schemaColumnMin = map[string]float64{"name": 80, "type": 48, "description": 80}

// refitSchemaSoon refits the schema columns once the outline settles
// after items expand or collapse (an Option-click fires one per item).
func (p *InspectorPane) refitSchemaSoon() {
	if p.refitPending {
		return
	}

	p.refitPending = true

	objc.Main(func() {
		p.refitPending = false
		p.fitSchemaColumns(true)
	})
}

// showSchemaColumns hides the Type, Attr and Description columns when
// no field has a value for them.
func (p *InspectorPane) showSchemaColumns(fields []app.SchemaField) {
	values := map[string]func(app.SchemaField) string{
		"type":        func(f app.SchemaField) string { return f.Type },
		"attr":        app.SchemaField.Attr,
		"description": func(f app.SchemaField) string { return f.Description },
	}

	for id, value := range values {
		p.schema.SetColumnHidden(id, !anyField(fields, value))
	}
}

// anyField reports whether some field, nested ones included, has a
// non-empty value.
func anyField(fields []app.SchemaField, value func(app.SchemaField) string) bool {
	for _, f := range fields {
		if value(f) != "" || anyField(f.Children, value) {
			return true
		}
	}

	return false
}

// Current returns the object being shown.
func (p *InspectorPane) Current() app.ObjectInfo { return p.current }

// SchemaRows reports visible schema rows (smoke checks).
func (p *InspectorPane) SchemaRows() int64 { return p.schema.Rows() }

// DetailRows reports visible detail rows (smoke checks).
func (p *InspectorPane) DetailRows() int64 { return p.details.Rows() }

// SchemaFields reports the number of schema fields, nested included.
func (p *InspectorPane) SchemaFields() int { return len(p.schemaSrc.fields) }

// SegmentEnabled reports whether tab i can be clicked (smoke checks).
func (p *InspectorPane) SegmentEnabled(i int) bool { return p.seg.Enabled(i) }

// SchemaEmptyText returns the Schema tab's "has no columns" note and
// whether it shows in place of the schema list (smoke checks).
func (p *InspectorPane) SchemaEmptyText() (string, bool) {
	shown := !objc.Send[bool](p.schemaEmpty, "isHidden") && objc.Send[bool](p.schema.Scroll, "isHidden")

	return appkit.StringValue(p.schemaEmpty), shown
}

// Segment reports the selected tab (0 schema, 1 details).
func (p *InspectorPane) Segment() int { return p.seg.Selected() }

// StatusText reports the loading/error message.
func (p *InspectorPane) StatusText() string { return objc.GoString(objc.Msg(p.status, "stringValue")) }

// SegmentGeometry describes the segmented control (smoke diagnostics).
func (p *InspectorPane) SegmentGeometry() string {
	f := objc.Send[appkit.Rect](p.seg.View, "frame")
	w0 := objc.Send[appkit.Rect](p.seg.Button(0), "frame").Size.Width
	w1 := objc.Send[appkit.Rect](p.seg.Button(1), "frame").Size.Width
	en := p.seg.Enabled(1)

	return fmt.Sprintf("frame %.0fx%.0f at %.0f,%.0f; widths %.0f/%.0f; details enabled %v; hidden %v",
		f.Size.Width, f.Size.Height, f.Origin.X, f.Origin.Y, w0, w1, en, objc.Send[bool](p.seg.View, "isHidden"))
}

// SegmentView returns the segmented control (smoke diagnostics).
func (p *InspectorPane) SegmentView() objc.ID { return p.seg.View }

// TitleView returns the title label (smoke checks).
func (p *InspectorPane) TitleView() objc.ID { return p.title }

// SubtitleView returns the subtitle label (smoke checks).
func (p *InspectorPane) SubtitleView() objc.ID { return p.subtitle }

// StatusView returns the loading/error status label (smoke checks).
func (p *InspectorPane) StatusView() objc.ID { return p.status }

// TabBar returns the inspector tab bar (smoke checks).
func (p *InspectorPane) TabBar() *appkit.TabBar { return p.seg }

// SchemaOutline returns the schema outline view (smoke checks).
func (p *InspectorPane) SchemaOutline() *appkit.Outline { return p.schema }

// DetailsOutline returns the details outline view (smoke checks).
func (p *InspectorPane) DetailsOutline() *appkit.Outline { return p.details }

// SQLColorCount counts the distinct text colors of the details row keyed
// "SQL" as drawn (its first 4096 characters; 0 without that row; smoke
// checks).
func (p *InspectorPane) SQLColorCount() int {
	return sqlColorCount(p.details, p.detailsSrc)
}

func sqlColorCount(o *appkit.Outline, src *detailsSource) int {
	for item, r := range src.rows {
		if r.Key != "SQL" {
			continue
		}

		row := objc.Send[int64](o.View, "rowForItem:", objc.Number(item))
		col := objc.Send[int64](o.View, "columnWithIdentifier:", objc.String("value"))

		if row < 0 || col < 0 {
			return 0
		}

		cell := objc.Msg(o.View, "viewAtColumn:row:makeIfNecessary:", col, row, true)
		as := objc.Msg(objc.Msg(cell, "textField"), "attributedStringValue")
		n := min(objc.Send[uint64](as, "length"), 4096)
		key := objc.String("NSColor")

		var colors []objc.ID

		for i := range n {
			c := objc.Msg(as, "attribute:atIndex:effectiveRange:", key, i, objc.Nil)
			if !slices.ContainsFunc(colors, func(x objc.ID) bool { return x == c || objc.Send[bool](x, "isEqual:", c) }) {
				colors = append(colors, c)
			}
		}

		return len(colors)
	}

	return 0
}

// ValuesOutline returns the value-tree outline view (smoke checks).
func (p *InspectorPane) ValuesOutline() *appkit.Outline { return p.values }

// ViewPromptViews returns the preview container, prompt stack, and prompt label (smoke checks).
func (p *InspectorPane) ViewPromptViews() (holder, prompt, text objc.ID) {
	return p.previewHolder, p.viewPrompt, p.promptText
}

// ShowTable loads table metadata directly on the main thread (smoke checks).
func (p *InspectorPane) ShowTable(info app.ObjectInfo, tbl *bigquery.Table) {
	p.s.recordInspected(&info)
	p.gen++
	if info.FullID() != p.current.FullID() {
		p.table = nil
		p.resetPreview()
		p.schema.ResetUserSizes() // hand sizes belong to one object's schema
	}

	p.current = info
	p.setTitle(displayName(info))
	p.setSubtitle(info.Kind.String() + " · " + info.FullID())
	p.setActions(info, info.FullID())
	p.apply(p.gen, info, tbl, nil)
}

// ShowJob displays a job's details (from the job history).
func (p *InspectorPane) ShowJob(ref bq.JobRef) {
	if p.jobs == nil {
		return
	}

	p.s.recordInspected(nil)
	p.gen++
	gen := p.gen
	info := app.ObjectInfo{Kind: app.KindPlaceholder, Project: ref.Project, Name: ref.JobID}
	p.current = info

	p.setTitle(ref.JobID)
	p.setSubtitle("job · " + ref.Project + " · " + ref.Location)
	p.setActions(app.ObjectInfo{}, ref.JobID)
	p.showJobActions(ref)
	appkit.SetString(p.status, "Loading…")
	p.setState(stateLoading)

	f := p.fmt

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), metadataTimeout)
		defer cancel()

		job, err := p.jobs.GetJob(ctx, ref)

		// Formatting and highlighting the SQL can take a while: not on
		// the main thread.
		var v jobView
		if err == nil {
			v = jobView{job: job, sections: f.JobSections(job)}
		}

		objc.Main(func() { p.apply(gen, info, v, err) })
	}()
}

// jobView is a job with its detail sections, built off the main thread.
type jobView struct {
	job      *bigquery.Job
	sections []app.Section
}

// Show displays an explorer object, fetching its metadata off the main thread.
func (p *InspectorPane) Show(info app.ObjectInfo) {
	p.s.recordInspected(&info)
	p.gen++
	gen := p.gen

	// Re-selecting the same object keeps its preview (and running query).
	if info.FullID() != p.current.FullID() {
		p.table = nil
		p.resetPreview()
		p.schema.ResetUserSizes() // hand sizes belong to one object's schema
	}

	p.current = info

	p.setTitle(displayName(info))
	p.setSubtitle(info.Kind.String() + " · " + info.FullID())
	p.setActions(info, info.FullID())

	if info.Kind == app.KindProject || info.Kind == app.KindPlaceholder {
		p.apply(gen, info, nil, nil)

		return
	}

	if v, ok := p.cached(info.FullID()); ok {
		p.apply(gen, info, v, nil)

		return
	}

	appkit.SetString(p.status, "Loading…")
	p.setState(stateLoading)

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), metadataTimeout)
		defer cancel()

		v, err := p.fetch(ctx, info)
		if err == nil {
			p.store(info.FullID(), v)
		}

		objc.Main(func() { p.apply(gen, info, v, err) })
	}()
}

const (
	copyGap     = 6.0 // between the title and the copy button
	segGap      = 14.0
	subtitleGap = 2.0
	// subtitlePullPrio keeps the subtitle against the title unless an icon
	// reaches lower (NSLayoutPriorityDefaultLow).
	subtitlePullPrio = float32(250)
	actionSpacing    = 2.0 // between the icons' frames (each has a margin)
	hugLowest        = 1
	hugRequired      = 1000
)

// setActions shows the copy button (copying copyText) and the editor
// actions that fit the object: Query for tables and table-like objects,
// Insert Reference for those and routines. It forgets the job Run Again
// would run and the inspected row; ShowJob, ShowRow and ShowRowJSON set
// them after.
func (p *InspectorPane) setActions(info app.ObjectInfo, copyText string) {
	p.job = nil
	p.rj.row = nil
	p.copyText = copyText
	appkit.SetHidden(p.copyButton, copyText == "")

	insert := info.CanInsert()
	query := insert && info.Kind != app.KindRoutine

	p.layoutActions(query, insert)
}

// layoutActions shows the editor actions given and, for a job, Run Again.
func (p *InspectorPane) layoutActions(query, insert bool) {
	job := p.job != nil
	shown := (query || insert || job) && p.s != nil
	appkit.SetHidden(p.queryButton, !query)
	appkit.SetHidden(p.insertBtn, !insert)
	appkit.SetHidden(p.runAgainBtn, !job)
	appkit.SetHidden(p.actions, !shown)

	gap := 0.0
	if shown {
		gap = actionSpacing
	}

	objc.Msg(p.copyToActions, "setConstant:", -gap)
}

// QueryCurrent appends a SELECT of the shown object to the editor and
// focuses it.
func (p *InspectorPane) QueryCurrent() {
	if p.s == nil {
		return
	}

	p.s.Editor.AppendText(selectStar(p.current))
	p.s.Editor.Focus()
}

// InsertCurrent inserts the shown object's SQL reference at the editor's
// cursor and focuses it.
func (p *InspectorPane) InsertCurrent() {
	if p.s == nil {
		return
	}

	p.s.Editor.InsertText(p.current.SQLName())
	p.s.Editor.Focus()
}

// ActionViews returns the copy button and the action row (smoke checks).
func (p *InspectorPane) ActionViews() (copyButton, actions objc.ID) { return p.copyButton, p.actions }

// CopyText returns what the copy button copies (smoke checks).
func (p *InspectorPane) CopyText() string { return p.copyText }

func displayName(info app.ObjectInfo) string {
	switch info.Kind {
	case app.KindProject:
		return info.Project
	case app.KindDataset:
		return info.Dataset
	default:
		return info.Name
	}
}

func (p *InspectorPane) fetch(ctx context.Context, info app.ObjectInfo) (any, error) {
	switch info.Kind {
	case app.KindDataset:
		return p.be.GetDataset(ctx, info.DatasetRef())
	case app.KindRoutine:
		return p.be.GetRoutine(ctx, info.ObjectRef())
	case app.KindModel:
		return p.be.GetModel(ctx, info.ObjectRef())
	default:
		return p.be.GetTable(ctx, info.ObjectRef())
	}
}

func (p *InspectorPane) cached(key string) (any, bool) {
	p.cacheMu.Lock()
	defer p.cacheMu.Unlock()

	c, ok := p.cache[key]
	if !ok || time.Since(c.at) > metadataCacheTTL {
		return nil, false
	}

	return c.v, true
}

func (p *InspectorPane) store(key string, v any) {
	p.cacheMu.Lock()
	defer p.cacheMu.Unlock()

	p.cache[key] = cached{v: v, at: time.Now()}
}

// apply runs on the main thread; stale responses (older gen) are dropped.
func (p *InspectorPane) apply(gen uint64, info app.ObjectInfo, v any, err error) {
	if gen != p.gen {
		return
	}

	if err != nil {
		appkit.SetString(p.status, "Could not load metadata: "+err.Error())
		p.setState(stateError)
		p.jobLoaded(nil, err)

		return
	}

	var (
		fields   []app.SchemaField
		sections []app.Section
	)

	switch x := v.(type) {
	case *bigquery.Table:
		p.table = x
		fields = app.SchemaTree(x)
		sections = p.fmt.TableSections(x)

		if info.Kind == app.KindShardGroup && len(info.Shards) > 0 {
			sections = append([]app.Section{{Title: "Sharded table", Rows: []app.Detail{
				{Key: "Shards", Value: app.Count(uint64(len(info.Shards)))},
				{Key: "Newest", Value: info.Shards[0], Mono: true},
				{Key: "Oldest", Value: info.Shards[len(info.Shards)-1], Mono: true},
			}}}, sections...)
		}
	case *bigquery.Dataset:
		sections = p.fmt.DatasetSections(x)
	case *bigquery.Routine:
		sections = p.fmt.RoutineSections(x)
	case *bigquery.Model:
		fields = app.ModelSchema(x)
		sections = p.fmt.ModelSections(x)
	case jobView:
		sections = x.sections
		p.jobLoaded(x.job, nil)
	default:
		sections = []app.Section{{Title: "Project", Rows: []app.Detail{{Key: "Project ID", Value: info.Project, Mono: true}}}}
	}

	p.schemaSrc.set(fields)
	p.detailsSrc.set(sections)

	// Columns no field fills are hidden. Reload before unhiding so
	// NSOutlineView does not query stale handles.
	p.schema.Reload(0)
	p.schema.ExpandAll(p.schemaSrc.groups())
	p.showSchemaColumns(fields)
	p.fitSchemaColumns(true)
	p.details.Reload(0)
	p.details.Expand(0, true)

	// Both tabs follow the value received: p.table may still hold the
	// previous table while a job is shown.
	_, isTable := v.(*bigquery.Table)
	hasSchema := len(fields) > 0
	canPreview := isTable && info.Kind != app.KindShardGroup
	// A table-like object without fields still opens its Schema tab, which
	// says so, rather than looking broken.
	p.seg.SetEnabled(segSchema, hasSchema || isTable)
	appkit.SetString(p.schemaEmpty, "This "+info.Kind.String()+" has no columns.")
	p.seg.SetEnabled(segPreview, canPreview)
	p.setState(stateReady)

	// Keep the tab the user picked when the new object has it.
	seg := segDetails

	switch {
	case p.wantSeg == segPreview && canPreview:
		seg = segPreview
	case p.wantSeg == segDetails:
	case hasSchema:
		seg = segSchema
	}

	p.seg.Select(seg)
	p.showSegment(seg)
}

func (p *InspectorPane) schemaMenu(item uint64) []appkit.MenuItem {
	f, ok := p.schemaSrc.fields[item]
	if !ok || f.Group {
		return nil
	}

	path := p.schemaSrc.path(item)

	return []appkit.MenuItem{
		{Title: "Insert Field Name", Symbol: "text.insert", Mirror: true, Run: func() { p.s.Editor.InsertText(path) }},
		{Title: "Copy Field Name", Symbol: "doc.on.doc", Run: func() { appkit.CopyToPasteboard(f.Name) }},
		{Title: "Copy Field Path", Symbol: "link", Run: func() { appkit.CopyToPasteboard(path) }},
	}
}

func (p *InspectorPane) detailsMenu(item uint64) []appkit.MenuItem {
	r, ok := p.detailsSrc.rows[item]
	if !ok {
		return nil
	}

	items := []appkit.MenuItem{
		{Title: "Copy Value", Symbol: "doc.on.doc", Run: func() { appkit.CopyToPasteboard(r.Value) }},
		{Title: "Copy Property and Value", Symbol: "doc.on.doc", Run: func() { appkit.CopyToPasteboard(r.Key + ": " + r.Value) }},
	}

	if r.Mono && strings.Contains(r.Value, "\n") {
		items = append(items, appkit.MenuItem{}, appkit.MenuItem{
			Title: "Open in Editor", Symbol: "square.and.pencil", Run: func() { p.s.Editor.AppendText(strings.TrimRight(r.Value, ";") + ";") },
		})
	}

	return items
}

// schemaSource flattens a SchemaField tree into outline handles.
type schemaSource struct {
	fields   map[uint64]*app.SchemaField
	children map[uint64][]uint64
	parent   map[uint64]uint64
}

func (s *schemaSource) set(fields []app.SchemaField) {
	s.fields = make(map[uint64]*app.SchemaField)
	s.children = make(map[uint64][]uint64)
	s.parent = make(map[uint64]uint64)

	next := uint64(1)

	var add func(parent uint64, fs []app.SchemaField)

	add = func(parent uint64, fs []app.SchemaField) {
		for i := range fs {
			id := next
			next++
			s.fields[id] = &fs[i]
			s.parent[id] = parent
			s.children[parent] = append(s.children[parent], id)
			add(id, fs[i].Children)
		}
	}

	add(0, fields)
}

// path is the field's dotted path; group headings are not part of it.
func (s *schemaSource) path(id uint64) string {
	var parts []string

	for ; id != 0; id = s.parent[id] {
		if f := s.fields[id]; !f.Group {
			parts = append([]string{f.Name}, parts...)
		}
	}

	return strings.Join(parts, ".")
}

// groups returns the top-level group headings, to expand on load.
func (s *schemaSource) groups() []uint64 {
	var out []uint64

	for _, id := range s.children[0] {
		if s.fields[id].Group {
			out = append(out, id)
		}
	}

	return out
}

func (s *schemaSource) Children(parent uint64) []uint64 { return s.children[parent] }
func (s *schemaSource) Expandable(item uint64) bool     { return len(s.children[item]) > 0 }

func (s *schemaSource) Cell(item uint64) appkit.OutlineCell {
	f, ok := s.fields[item]
	if !ok || f == nil {
		return appkit.OutlineCell{}
	}

	if f.Group {
		return appkit.OutlineCell{Title: f.Name, Group: true}
	}

	return appkit.OutlineCell{Title: f.Name, ToolTip: f.Description, Wrap: true, CharWrap: needsCharWrap(f.Name)}
}

func (s *schemaSource) CellText(item uint64, column string) appkit.CellText {
	f, ok := s.fields[item]
	if !ok || f == nil {
		return appkit.CellText{}
	}

	switch column {
	case "type":
		return appkit.CellText{Text: f.Type, Mono: true, Wrap: true, CharWrap: needsCharWrap(f.Type)}
	case "attr":
		// Keys stand out in the accent color; other codes stay quiet. The
		// tooltip spells every code out.
		cell := appkit.CellText{Text: f.Attr(), Secondary: true, ToolTip: f.AttrDetail()}
		if f.PKRank > 0 || len(f.ForeignKeys) > 0 {
			cell.Color = appkit.SystemColor("controlAccentColor")
		}

		return cell
	case "description":
		return appkit.CellText{Text: f.Description, Secondary: true, Wrap: true, CharWrap: needsCharWrap(f.Description), ToolTip: f.Description}
	}

	return appkit.CellText{}
}

// detailsSource shows sections as group rows with key/value children.
type detailsSource struct {
	titles   map[uint64]string
	rows     map[uint64]app.Detail
	children map[uint64][]uint64
	// sqlColors color SQL rows by token kind (nil: plain SQL; a missing
	// kind uses the label color). Set by Shell.restyle.
	sqlColors map[app.SQLKind]objc.ID
}

func (s *detailsSource) set(sections []app.Section) {
	s.titles = make(map[uint64]string)
	s.rows = make(map[uint64]app.Detail)
	s.children = make(map[uint64][]uint64)

	next := uint64(1)

	for _, sec := range sections {
		sid := next
		next++
		s.titles[sid] = sec.Title
		s.children[0] = append(s.children[0], sid)

		for _, r := range sec.Rows {
			s.rows[next] = r
			s.children[sid] = append(s.children[sid], next)
			next++
		}
	}
}

func (s *detailsSource) Children(parent uint64) []uint64 { return s.children[parent] }
func (s *detailsSource) Expandable(item uint64) bool     { return len(s.children[item]) > 0 }

func (s *detailsSource) Cell(item uint64) appkit.OutlineCell {
	if t, ok := s.titles[item]; ok {
		return appkit.OutlineCell{Title: t, Group: true}
	}

	key := s.rows[item].Key

	return appkit.OutlineCell{Title: key, Wrap: true, CharWrap: needsCharWrap(key)}
}

func (s *detailsSource) CellText(item uint64, column string) appkit.CellText {
	r, ok := s.rows[item]
	if !ok || column != "value" {
		return appkit.CellText{}
	}

	if len(r.SQL) > 0 {
		// No tooltip: it would repeat up to app.MaxShownSQLBytes of SQL.
		return appkit.CellText{Text: r.Value, Mono: r.Mono, Wrap: true, CharWrap: needsCharWrap(r.Value), Spans: s.sqlSpans(r.SQL)}
	}

	return appkit.CellText{Text: r.Value, Mono: r.Mono, Wrap: true, CharWrap: needsCharWrap(r.Value), ToolTip: r.Value}
}

// sqlSpans colors SQL runs (nil without theme colors).
func (s *detailsSource) sqlSpans(spans []app.SQLSpan) []appkit.Span {
	if s.sqlColors == nil {
		return nil
	}

	out := make([]appkit.Span, len(spans))
	for i, sp := range spans {
		out[i] = appkit.Span{Text: sp.Text, Color: s.sqlColors[sp.Kind]}
	}

	return out
}

// needsCharWrap reports whether s contains any whitespace-delimited token
// longer than charWrapTokenRunes (such as KMS keys, gs:// URIs, table/job IDs,
// URLs, emails, or UUID labels) that would overflow narrow columns under word wrap.
func needsCharWrap(s string) bool {
	for tok := range strings.FieldsSeq(s) {
		if utf8.RuneCountInString(tok) > charWrapTokenRunes {
			return true
		}
	}

	return false
}

func (p *InspectorPane) setTitle(text string) {
	appkit.SetString(p.title, text)

	mode := lineBreakWordWrap
	if needsCharWrap(text) {
		mode = lineBreakCharWrap
	}

	objc.Msg(p.title, "setLineBreakMode:", mode)
}

func (p *InspectorPane) setSubtitle(text string) {
	appkit.SetString(p.subtitle, text)

	mode := lineBreakWordWrap
	if needsCharWrap(text) {
		mode = lineBreakCharWrap
	}

	objc.Msg(p.subtitle, "setLineBreakMode:", mode)
}

// newPreview builds the Preview tab: a results grid, and a prompt with a
// Load Preview button for views (whose preview runs a query).
func (p *InspectorPane) newPreview() objc.ID {
	p.preview = newResultsPane()
	p.preview.SetEmptyText("Select a table to preview its rows.")

	p.promptText = appkit.WrappingLabel("", 0)
	objc.Msg(p.promptText, "setTextColor:", objc.Msg(objc.Cls("NSColor"), "secondaryLabelColor"))
	objc.Msg(p.promptText, "setAlignment:", appkit.TextAlignmentCenter)

	button := appkit.Button("Load Preview", func() { p.LoadViewPreview() })
	p.viewPrompt = objc.Msg(objc.Cls("NSStackView"), "stackViewWithViews:", objc.Array(p.promptText, button))
	objc.Msg(p.viewPrompt, "setOrientation:", int64(1)) // vertical
	objc.Msg(p.viewPrompt, "setAlignment:", int64(9))   // NSLayoutAttributeCenterX
	objc.Msg(p.viewPrompt, "setSpacing:", 10.0)
	appkit.UseAutoLayout(p.promptText)
	appkit.Activate(appkit.Equal(appkit.Anchor(p.promptText, "widthAnchor"), appkit.Anchor(p.viewPrompt, "widthAnchor"), 0))

	p.previewHolder = appkit.NewView()
	appkit.AddFilling(p.previewHolder, p.preview.View, 0)
	appkit.UseAutoLayout(p.viewPrompt)
	objc.Msg(p.previewHolder, "addSubview:", p.viewPrompt)
	appkit.Activate(
		appkit.Equal(appkit.Anchor(p.viewPrompt, "centerXAnchor"), appkit.Anchor(p.previewHolder, "centerXAnchor"), 0),
		appkit.Equal(appkit.Anchor(p.viewPrompt, "centerYAnchor"), appkit.Anchor(p.previewHolder, "centerYAnchor"), 0),
		appkit.LessOrEqualConst(appkit.Anchor(p.viewPrompt, "widthAnchor"), previewPromptWidth),
		appkit.GreaterOrEqual(appkit.Anchor(p.viewPrompt, "leadingAnchor"), appkit.Anchor(p.previewHolder, "leadingAnchor"), inspectorCenteredInset),
		appkit.LessOrEqual(appkit.Anchor(p.viewPrompt, "trailingAnchor"), appkit.Anchor(p.previewHolder, "trailingAnchor"), -inspectorCenteredInset),
	)
	appkit.SetHidden(p.viewPrompt, true)
	appkit.SetHidden(p.previewHolder, true)

	return p.previewHolder
}

const previewPromptWidth = 300.0

// isView reports whether the current object previews through a query.
func (p *InspectorPane) isView() bool {
	return p.table != nil && (p.table.Type == "VIEW" || p.table.Type == "MATERIALIZED_VIEW")
}

// resetPreview stops any preview of the previous object.
func (p *InspectorPane) resetPreview() {
	p.previewFor = ""
	p.preview.Reset()
	appkit.SetHidden(p.viewPrompt, true)
}

// preparePreview starts a table preview (Storage Read API, free) or offers
// to run the view's query.
func (p *InspectorPane) preparePreview() {
	id := p.current.FullID()
	if p.table == nil || p.previewFor == id {
		return
	}

	p.previewFor = id

	if p.isView() {
		p.preview.Reset()
		appkit.SetString(p.promptText, fmt.Sprintf(
			"Previewing a %s runs its query (up to %s rows, billed to %s). It is cancelled if it takes more than %s.",
			strings.ToLower(strings.ReplaceAll(p.table.Type, "_", " ")), app.Count(app.PreviewQueryRows),
			p.s.BillingProject(), seconds(app.PreviewQueryTimeout)))
		appkit.SetHidden(p.viewPrompt, false)

		return
	}

	appkit.SetHidden(p.viewPrompt, true)
	p.preview.Show(p.s.Runner.PreviewTable(p.current.ObjectRef(), p.table)) // metadata already loaded
}

// LoadViewPreview runs the view preview query (capped at 1,024 rows and 10
// seconds).
func (p *InspectorPane) LoadViewPreview() {
	if p.table == nil {
		return
	}

	appkit.SetHidden(p.viewPrompt, true)
	p.preview.Show(p.s.Runner.PreviewQuery(p.current.ObjectRef(), p.s.BillingProject(), app.PreviewQueryTimeout))
}

// TableLoaded reports whether the current table's metadata has arrived.
func (p *InspectorPane) TableLoaded() bool {
	return p.table != nil && p.table.TableReference != nil && p.table.TableReference.TableId == p.current.Name
}

// PreviewPane is the Preview tab's results pane (smoke checks).
func (p *InspectorPane) PreviewPane() *ResultsPane { return p.preview }

// ViewPromptVisible reports whether the Load Preview prompt is shown.
func (p *InspectorPane) ViewPromptVisible() bool { return !objc.Send[bool](p.viewPrompt, "isHidden") }

// SelectSegment switches tabs as if clicked (smoke checks).
func (p *InspectorPane) SelectSegment(i int) {
	p.seg.Select(i)
	p.wantSeg = i
	p.showSegment(i)
	p.s.recordInspectorTab(i)
}
