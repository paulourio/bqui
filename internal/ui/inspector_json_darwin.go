//go:build darwin

package ui

import (
	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/results"
)

// rowJSONState is a row view's JSON row: at most one build runs,
// the newest request waits for it, and the shown text is kept to recolor.
type rowJSONState struct {
	text      *appkit.TextView
	busy      bool        // a build goroutine runs (main thread only)
	want      *rowJSONReq // newest request waiting (nil: none); replaced, never queued
	shown     app.RowJSON // what text shows
	shownGen  uint64      // rowInspector.gen of shown
	shownCols int         // the layout width of shown
	cols      int         // the widest layout ([ui.results] json_width)
	fit       int         // the layout width for the view's width (jsonFitColumns)

	row    *inspectedRow // the row the inspector shows (tree or JSON); nil otherwise
	rowGen uint64        // rowInspector.gen when ShowJSON set row
	// copied is what the copy button copies while a row is shown. Unlike
	// row it outlives ForgetRow: the row is still on show.
	copied *inspectedRow
}

// The copy button's icon and tooltips.
var copyIcon = appkit.Icon{Symbol: "doc.on.doc"}

const (
	copyIDTip      = "Copy ID"
	copyRowTip     = "Copy Row"
	copyRowJSONTip = "Copy Row as Indented JSON"
)

// inspectedRow is the shown row, kept so a bottom tab switch can show it
// the other way.
type inspectedRow struct {
	fields []results.Field
	row    []any
	index  int64
	focus  string // the tree's focused value path (from a grid double-click)
	asJSON bool
}

type rowJSONReq struct {
	gen    uint64
	fields []results.Field
	row    []any
	cols   int // layout width
}

// buildRowJSON prepares a row's text off the main thread (tests wrap it).
var buildRowJSON = app.ShownRowJSON

// SetJSONColumns applies [ui.results] json_width: rows are shown at most
// that wide (the shown row is laid out again if its width changes), and
// the table preview copies rows at it.
func (p *InspectorPane) SetJSONColumns(cols int) {
	if p.preview != nil {
		p.preview.SetJSONColumns(cols)
	}

	p.rows.SetJSONColumns(cols)
}

// JSONColumns returns json_width, the layout width of Copy Row as
// Indented JSON; the inspector shows rows at RowFitColumns.
func (p *InspectorPane) JSONColumns() int { return p.rows.JSONColumns() }

// RowFitColumns returns the width the inspector lays rows out at now: its
// own width plus 5%, at most json_width (smoke checks).
func (p *InspectorPane) RowFitColumns() int { return p.rows.FitColumns() }

// ShowRowJSON shows one result row as indented JSON (a JSON view
// selection). The text is built off the main thread; a newer selection
// replaces a waiting one, and a stale build is dropped.
func (p *InspectorPane) ShowRowJSON(fields []results.Field, row []any, index int64) {
	p.s.recordInspected(nil)
	p.cancelFetches()
	p.gen++
	p.rows.ShowJSON(fields, row, index)
	p.showRowHeading()
}

// SyncRowForm shows the inspected row as JSON (asJSON) or as the value
// tree when the inspector shows a row in the other form: the row follows
// the bottom tab between JSON and Results. The tree's focus is kept.
func (p *InspectorPane) SyncRowForm(asJSON bool) {
	r := p.rows.Shown()
	if r == nil || r.asJSON == asJSON {
		return
	}

	if asJSON {
		p.ShowRowJSON(r.fields, r.row, r.index)
		p.rows.Shown().focus = r.focus
	} else {
		p.ShowRow(r.fields, r.row, r.index, r.focus)
	}
}

// ForgetRow stops the shown row from following the bottom tab (its
// result was replaced); the inspector keeps showing it.
func (p *InspectorPane) ForgetRow() { p.rows.Forget() }

// ShowsResultRow reports whether the inspector still shows row index of the
// JSON view's current result as JSON: no other object was shown since
// and the result was not replaced (ForgetRow).
func (p *InspectorPane) ShowsResultRow(index int64) bool { return p.rows.ShowsResultRow(index) }

// copyShown is the copy button's action: the object's ID, or the shown
// row as its value lines or as indented JSON, whichever the inspector
// shows. A row is copied whole, built off the main thread, up to
// app.MaxCopyBytes.
func (p *InspectorPane) copyShown() {
	if !p.rows.HasRow() {
		appkit.CopyToPasteboard(p.copyText)

		return
	}

	p.rows.Copy()
}

// CopyTip returns the copy button's tooltip (smoke checks).
func (p *InspectorPane) CopyTip() string {
	return objc.GoString(objc.Msg(p.copyButton, "toolTip"))
}

// ClickCopy runs the copy button's action (smoke checks).
func (p *InspectorPane) ClickCopy() { p.copyShown() }

// RowJSONColumns returns the layout width of the shown row (smoke).
func (p *InspectorPane) RowJSONColumns() int { return p.rows.rj.shownCols }

// noteColumns is where the inspector breaks a note's lines: the JSON
// view does not wrap, and a 440-point inspector shows about 60 columns.
const noteColumns = 56

// ShowsRowJSON reports whether the inspector shows a row as JSON (smoke).
func (p *InspectorPane) ShowsRowJSON() bool { return p.rows.ShowsJSON() }

// RowJSONText returns the shown row's JSON without the note (smoke).
func (p *InspectorPane) RowJSONText() string {
	if !p.ShowsRowJSON() {
		return ""
	}

	return p.rows.rj.shown.Text
}

// RowJSONNote returns the shown row's note, "" when it is colored (smoke).
func (p *InspectorPane) RowJSONNote() string {
	if !p.ShowsRowJSON() {
		return ""
	}

	return p.rows.rj.shown.Note
}

// RowJSONView returns the text view showing a row as JSON (smoke).
func (p *InspectorPane) RowJSONView() *appkit.TextView { return p.rows.rj.text }
