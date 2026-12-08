//go:build darwin

package ui

import (
	"context"
	"strconv"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/results"
)

// rowInspectorOptions configure a row view: where its deferred work and
// messages go, and what its menus can reach.
type rowInspectorOptions struct {
	Post        func(func())                        // the window's dispatch (nil: objc.Main, tests)
	Notify      func(string)                        // app messages (nil: dropped)
	NotifyError func(string)                        // error messages (nil: falls back to Notify)
	InsertPath  func(string)                        // nil: no "Insert Path in Editor"
	Colors      func() map[results.JSONKind]objc.ID // JSON colors by token kind (nil: none)
}

// rowForm is what a row view shows.
type rowForm int

const (
	formNone rowForm = iota
	formLoading
	formTree
	formJSON
)

// rowInspector shows one result row as a typed value tree or as indented
// JSON, built off the main thread when large. The window's inspector and
// a results window's drawer each have one; it holds no chrome (title,
// copy button) of its own.
type rowInspector struct {
	o rowInspectorOptions

	view      objc.ID
	values    *appkit.Outline
	valueSrc  *valueSource
	valuesFit *columnFit
	valuesGen uint64 // gen whose value tree is shown
	loading   objc.ID
	rj        rowJSONState

	// gen counts rows shown and departures (Leave); a build for an older
	// gen is dropped. left: Leave came after the last row was shown, so
	// the next row starts from an empty view rather than that row.
	gen        uint64
	left       bool
	treeCancel context.CancelFunc // cancels any in-flight ShowTree goroutine
	// refitQueued: a refit is posted (refitSoon).
	refitQueued bool
}

func newRowInspector(o rowInspectorOptions) *rowInspector {
	o.Post = orMain(o.Post)
	r := &rowInspector{o: o, valueSrc: &valueSource{}}

	r.values = appkit.NewOutline(r.valueSrc, appkit.OutlineOptions{
		Columns: []appkit.Column{
			{ID: "name", Title: "Name", Width: 100, MinWidth: 60},
			{ID: "type", Title: "Type", Width: 86, MinWidth: 50},
			{ID: "value", Title: "Value", Width: 104, MinWidth: 80},
		},
		AutomaticRowHeights: true,
		NoHorizontalScroll:  true,
		Menu:                r.valueMenu,
		OnExpanded:          func(uint64) { r.valuesFit.Soon() },
		OnCollapse:          func(uint64) { r.valuesFit.Soon() },
	})
	r.valuesFit = newColumnFit(r.values, o.Post, columnFitOptions{
		Fill: []string{"value"}, Min: map[string]float64{"name": 60, "type": 50, "value": 80},
	})

	// The row is laid out to the view's width, past it by 5% and up to
	// the json_width setting, so lines do not wrap: the view scrolls
	// sideways. A width change lays the shown row out again.
	r.rj.text = appkit.NewTextView()
	r.rj.text.DisableWrapping()
	r.rj.cols = results.DefaultColumns
	r.rj.fit = r.rj.cols

	r.loading = appkit.SecondaryLabel("Loading…")

	r.view = appkit.NewView()
	appkit.AddFilling(r.view, r.values.Scroll, 0)
	appkit.AddFilling(r.view, r.rj.text.Scroll, 0)
	appkit.AddCenteredWrapping(r.view, r.loading, inspectorCenteredInset)
	r.setForm(formNone)

	// The text fills r.view. The observer belongs to r.view, which goes
	// with its window; text.Scroll is kept for the life of the app.
	appkit.OnFrameChange(r.view, r.refitSoon)

	return r
}

// View is the tree, the JSON text and the loading label, stacked.
func (r *rowInspector) View() objc.ID { return r.view }

func (r *rowInspector) setForm(f rowForm) {
	appkit.SetHidden(r.loading, f != formLoading)
	appkit.SetHidden(r.values.Scroll, f != formTree)
	appkit.SetHidden(r.rj.text.Scroll, f != formJSON)

	if f != formNone {
		r.left = false
	}
}

// begin starts showing a new row: older builds are dropped, and a view
// that was left shows nothing until the row is ready.
func (r *rowInspector) begin() {
	r.cancelTree()
	r.gen++

	if r.left {
		r.setForm(formNone)
	}
}

func (r *rowInspector) cancelTree() {
	if r.treeCancel != nil {
		r.treeCancel()
		r.treeCancel = nil
	}
}

// Close cancels any in-flight background row builds when the owning pane
// closes.
func (r *rowInspector) Close() {
	r.cancelTree()
	r.gen++
	r.rj.want = nil
	r.rj.row, r.rj.copied = nil, nil
}

// loadingSoon shows "Loading…" if the row of gen is not shown after
// inspectorLoadingDelay.
func (r *rowInspector) loadingSoon(gen uint64, shown func() bool) {
	time.AfterFunc(inspectorLoadingDelay, func() {
		r.o.Post(func() {
			if gen == r.gen && !shown() {
				r.setForm(formLoading)
			}
		})
	})
}

// ShowTree shows a row as a typed value tree, revealing and selecting
// focus (a value path such as "items[1].sku"; "" for none).
func (r *rowInspector) ShowTree(fields []results.Field, row []any, index int64, focus string) {
	r.begin()
	r.rj.row = &inspectedRow{fields: fields, row: row, index: index, focus: focus}
	r.rj.copied = r.rj.row

	build := func() *valueSource {
		src := &valueSource{}
		src.set(results.Tree(fields, row))

		return src
	}

	if !results.HeavyTree(fields, row, inspectorHeavyNodes) {
		r.showValues(build(), focus)

		return
	}

	gen := r.gen
	ctx, cancel := context.WithCancel(context.Background())
	r.treeCancel = cancel

	go func() {
		if ctx.Err() != nil {
			return
		}

		src := build()
		if ctx.Err() != nil {
			return
		}

		r.o.Post(func() {
			if gen == r.gen && ctx.Err() == nil {
				r.treeCancel = nil
				r.showValues(src, focus)
			}

			cancel()
		})
	}()

	r.loadingSoon(gen, func() bool { return r.valuesGen == gen })
}

// showValues shows a built value tree, revealing and selecting focus.
func (r *rowInspector) showValues(src *valueSource, focus string) {
	r.valuesGen = r.gen
	*r.valueSrc = *src // the outline keeps its data source pointer
	r.values.Reload(0)
	r.setForm(formTree)
	r.valuesFit.Fit(true)

	if id, ok := r.valueSrc.byPath[focus]; ok {
		r.values.ExpandAll(r.valueSrc.ancestors(id))
		r.values.Select(id)
	}
}

// ShowJSON shows a row as indented JSON. The text is built off the main
// thread; a newer row replaces a waiting one, and a stale build is
// dropped.
func (r *rowInspector) ShowJSON(fields []results.Field, row []any, index int64) {
	r.begin()
	r.rj.row = &inspectedRow{fields: fields, row: row, index: index, asJSON: true}
	r.rj.rowGen = r.gen
	r.rj.copied = r.rj.row

	r.rj.want = &rowJSONReq{gen: r.gen, fields: fields, row: row, cols: r.rj.fit}
	if !r.rj.busy {
		r.startRowJSON()
	}

	gen := r.gen
	r.loadingSoon(gen, func() bool { return r.rj.shownGen == gen })
}

// SyncForm shows the shown row as JSON (asJSON) or as the value tree
// when it is shown the other way: the row follows the bottom tab
// between JSON and Results. The tree's focus is kept.
func (r *rowInspector) SyncForm(asJSON bool) {
	row := r.rj.row
	if row == nil || row.asJSON == asJSON {
		return
	}

	if asJSON {
		r.ShowJSON(row.fields, row.row, row.index)
		r.rj.row.focus = row.focus
	} else {
		r.ShowTree(row.fields, row.row, row.index, row.focus)
	}
}

// Shown is the row shown, nil when none follows the bottom tab.
func (r *rowInspector) Shown() *inspectedRow { return r.rj.row }

// Forget stops the shown row from following the bottom tab (its result
// was replaced); the view keeps showing it.
func (r *rowInspector) Forget() { r.rj.row = nil }

// Leave notes that another object is shown instead: a build under way is
// dropped and the row no longer follows the bottom tab or the copy
// button.
func (r *rowInspector) Leave() {
	r.cancelTree()
	r.gen++
	r.left = true
	r.rj.row, r.rj.copied = nil, nil
}

// ShowsResultRow reports whether the view still shows row index of the
// JSON view's current result as JSON: no other object was shown since
// and the result was not replaced (Forget).
func (r *rowInspector) ShowsResultRow(index int64) bool {
	row := r.rj.row

	return row != nil && row.asJSON && row.index == index && r.rj.rowGen == r.gen
}

// Heading is the title and subtitle of the row shown, as an inspector
// heads it ("" when none).
func (r *rowInspector) Heading() (title, subtitle string) {
	row := r.rj.copied
	if row == nil {
		return "", ""
	}

	title = "Row " + app.Count(uint64(row.index+1)) //nolint:gosec // non-negative
	subtitle = "result row · " + strconv.Itoa(len(row.fields)) + " fields"

	if row.asJSON {
		subtitle += " · JSON"
	}

	return title, subtitle
}

// HasRow reports whether a row is on show for the copy button.
func (r *rowInspector) HasRow() bool { return r.rj.copied != nil }

// Copy copies the shown row, whole, as its value lines or as indented
// JSON, whichever is shown; built off the main thread, up to
// app.MaxCopyBytes.
func (r *rowInspector) Copy() {
	row := r.rj.copied
	if row == nil {
		return
	}

	form := app.CopyRowValues
	if row.asJSON {
		form = app.CopyRowIndented
	}

	copyRowLater(r.o.Post, r.notify, r.notifyError, form, row.fields, row.row, r.rj.fit)
}

// CopyTip is the copy button's tooltip for the shown row.
func (r *rowInspector) CopyTip() string {
	if row := r.rj.copied; row != nil && row.asJSON {
		return copyRowJSONTip
	}

	return copyRowTip
}

func (r *rowInspector) notify(msg string) {
	if r.o.Notify != nil {
		r.o.Notify(msg)
	}
}

func (r *rowInspector) notifyError(msg string) {
	if r.o.NotifyError != nil {
		r.o.NotifyError(msg)

		return
	}

	r.notify(msg)
}

// SetJSONColumns applies [ui.results] json_width, the widest layout: the
// shown row, if any, is laid out again when its width changes.
func (r *rowInspector) SetJSONColumns(cols int) {
	if cols == r.rj.cols {
		return
	}

	r.rj.cols = cols
	r.refit()
}

// refitSoon refits on the next turn of the main loop, once AppKit has
// laid out the text inside r.view; changes until then refit once.
func (r *rowInspector) refitSoon() {
	if r.refitQueued {
		return
	}

	r.refitQueued = true

	r.o.Post(func() {
		r.refitQueued = false
		r.refit()
	})
}

// refit lays the shown row out again when the view's width, its font or
// json_width gives it another layout width (jsonFitColumns). While the
// view has no width (a collapsed inspector), the last width stays.
func (r *rowInspector) refit() {
	fit := min(r.rj.fit, r.rj.cols)
	if cols := r.rj.text.VisibleColumns(); cols > 0 {
		fit = jsonFitColumns(cols, r.rj.cols)
	}

	if fit == r.rj.fit {
		return
	}

	r.rj.fit = fit

	// The current row, shown or still being built, is built again; a
	// build under way finishes first, and this one replaces any waiting.
	row := r.rj.row
	if row == nil || !row.asJSON || r.rj.rowGen != r.gen {
		return
	}

	r.rj.want = &rowJSONReq{gen: r.gen, fields: row.fields, row: row.row, cols: fit}
	if !r.rj.busy {
		r.startRowJSON()
	}
}

// JSONColumns returns json_width, the width the JSON view's Copy Row as
// Indented JSON lays rows out at.
func (r *rowInspector) JSONColumns() int { return r.rj.cols }

// FitColumns returns the width the view lays rows out at now.
func (r *rowInspector) FitColumns() int { return r.rj.fit }

// ResetFits drops hand-sized tree columns and fits them again.
func (r *rowInspector) ResetFits() {
	r.valuesFit.o.ResetUserSizes()
	r.valuesFit.Fit(true)
}

// setFontFamily draws the row's values and its JSON in the results font
// family ("": the defaults) and refits the tree's columns.
func (r *rowInspector) setFontFamily(family string) {
	r.values.SetDataFamily(family)
	r.rj.text.SetFontFamily(family)
	r.Recolor() // sets the shown JSON again, in the new font
	r.refit()   // another font fits another number of characters
	r.valuesFit.Soon()
}

// Recolor applies new theme colors to the shown JSON row.
func (r *rowInspector) Recolor() {
	if r.rj.shownGen == r.gen && r.rj.shown.Spans != nil {
		r.rj.text.SetSpans(r.rowJSONSpans(r.rj.shown))
	}
}

// startRowJSON builds the waiting request in a goroutine (main thread).
func (r *rowInspector) startRowJSON() {
	req := r.rj.want
	r.rj.want, r.rj.busy = nil, true

	go func() {
		v := buildRowJSON(req.fields, req.row, req.cols)

		r.o.Post(func() {
			r.rj.busy = false

			if req.gen == r.gen {
				r.showRowJSON(v, req)
			}

			if r.rj.want == nil {
				return
			}

			if r.rj.want.gen == r.gen {
				r.startRowJSON()
			} else {
				r.rj.want = nil // stale: release its row
			}
		})
	}()
}

func (r *rowInspector) showRowJSON(v app.RowJSON, req *rowJSONReq) {
	// The row shown, laid out again at another width, keeps its place.
	relayout := r.rj.shownGen == r.gen && !objc.Send[bool](r.rj.text.Scroll, "isHidden")
	r.rj.shown, r.rj.shownGen, r.rj.shownCols = v, r.gen, req.cols

	if relayout {
		r.rj.text.ReplaceSpans(r.rowJSONSpans(v))
	} else {
		r.rj.text.SetSpans(r.rowJSONSpans(v))
	}

	r.setForm(formJSON)
}

// rowJSONSpans colors v by the JSON view's theme colors. Plain text, too
// large to color, follows its note; a row too large to show is only the
// note. The note is secondary text at the top, where it is seen, broken
// into lines at noteColumns. The note after a cut line is secondary text
// too, as in the JSON view.
func (r *rowInspector) rowJSONSpans(v app.RowJSON) []appkit.Span {
	secondary := appkit.SystemColor("secondaryLabelColor")

	if v.Spans == nil {
		var out []appkit.Span

		if v.Note != "" {
			note := app.WrapWords(v.Note, noteColumns)
			if v.Text != "" {
				note += "\n\n"
			}

			out = append(out, appkit.Span{Text: note, Color: secondary})
		}

		at := 0
		for _, c := range v.Cuts {
			out = append(out, appkit.Span{Text: v.Text[at:c.Start]}, appkit.Span{Text: v.Text[c.Start:c.End], Color: secondary})
			at = c.End
		}

		if at < len(v.Text) {
			out = append(out, appkit.Span{Text: v.Text[at:]})
		}

		return out
	}

	var colors map[results.JSONKind]objc.ID
	if r.o.Colors != nil {
		colors = r.o.Colors()
	}

	out := make([]appkit.Span, 0, len(v.Spans))
	cuts := v.Cuts

	for _, sp := range v.Spans {
		color := colors[sp.Kind]
		if len(cuts) > 0 && sp.Start == cuts[0].Start {
			color, cuts = secondary, cuts[1:]
		}

		out = append(out, appkit.Span{Text: v.Text[sp.Start:sp.End], Color: color})
	}

	return out
}

// ShowsJSON reports whether the view shows a row as JSON.
func (r *rowInspector) ShowsJSON() bool {
	return r.rj.shownGen == r.gen && !objc.Send[bool](r.rj.text.Scroll, "isHidden")
}

// ValueRows reports visible value-tree rows and the selected path.
// valueFontFamily is the font family of the value cell in row ("" without
// one).
func (r *rowInspector) valueFontFamily(row int64) string {
	col := objc.Send[int64](r.values.View, "columnWithIdentifier:", objc.String("value"))
	if col < 0 || row >= r.values.Rows() {
		return ""
	}

	cell := objc.Msg(r.values.View, "viewAtColumn:row:makeIfNecessary:", col, row, true)
	if cell == objc.Nil {
		return ""
	}

	return objc.GoString(objc.Msg(objc.Msg(objc.Msg(cell, "textField"), "font"), "familyName"))
}

func (r *rowInspector) ValueRows() (int64, string) {
	sel := r.values.Selected()
	if n, ok := r.valueSrc.nodes[sel]; ok {
		return r.values.Rows(), n.Path
	}

	return r.values.Rows(), ""
}

func (r *rowInspector) valueMenu(item uint64) []appkit.MenuItem {
	n, ok := r.valueSrc.nodes[item]
	if !ok {
		return nil
	}

	items := []appkit.MenuItem{
		{Title: "Copy Value", Symbol: "doc.on.doc", Run: func() { r.copyValue(n.Value()) }},
		{Title: "Copy Path", Symbol: "link", Run: func() { appkit.CopyToPasteboard(n.Path) }},
	}

	if insert := r.o.InsertPath; insert != nil {
		items = append(items, appkit.MenuItem{
			Title: "Insert Path in Editor", Symbol: "text.insert", Mirror: true, Run: func() { insert(n.Path) },
		})
	}

	return items
}

// copyValue copies one value of the tree, whole (Display may be cut),
// unless it is larger than a copy holds.
func (r *rowInspector) copyValue(v string) {
	if msg := app.ValueTooLarge(len(v)); msg != "" {
		r.notifyError(msg)

		return
	}

	appkit.CopyToPasteboard(v)
}
