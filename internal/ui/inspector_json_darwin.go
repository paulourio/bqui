//go:build darwin

package ui

import (
	"strconv"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/results"
)

// rowJSONState is the inspector's JSON view row: at most one build runs,
// the newest request waits for it, and the shown text is kept to recolor.
type rowJSONState struct {
	text      *appkit.TextView
	busy      bool        // a build goroutine runs (main thread only)
	want      *rowJSONReq // newest request waiting (nil: none); replaced, never queued
	shown     app.RowJSON // what text shows
	shownGen  uint64      // p.gen of shown
	shownCols int         // the layout width of shown
	cols      int         // the layout width ([ui.results] json_width)

	row    *inspectedRow // the row the inspector shows (tree or JSON); nil otherwise
	rowGen uint64        // p.gen when ShowRowJSON set row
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

// newRowJSONView builds the JSON text view. The row is laid out to the
// json_width setting, not to the view, so lines do not wrap: the view
// scrolls sideways.
func (p *InspectorPane) newRowJSONView() objc.ID {
	p.rj.text = appkit.NewTextView()
	p.rj.text.DisableWrapping()
	appkit.SetHidden(p.rj.text.Scroll, true)

	p.rj.cols = results.DefaultColumns

	return p.rj.text.Scroll
}

// SetJSONColumns applies [ui.results] json_width: the shown row, if any,
// is laid out again at the new width, and the table preview copies rows
// at it.
func (p *InspectorPane) SetJSONColumns(cols int) {
	if p.preview != nil {
		p.preview.SetJSONColumns(cols)
	}

	if cols == p.rj.cols {
		return
	}

	p.rj.cols = cols

	r := p.rj.row
	if r == nil || !r.asJSON || p.rj.shownGen != p.gen {
		return
	}

	p.rj.want = &rowJSONReq{gen: p.gen, fields: r.fields, row: r.row, cols: cols}
	if !p.rj.busy {
		p.startRowJSON()
	}
}

// JSONColumns returns the layout width rows are shown and copied at.
func (p *InspectorPane) JSONColumns() int { return p.rj.cols }

// ShowRowJSON shows one result row as indented JSON (a JSON view
// selection). The text is built off the main thread; a newer selection
// replaces a waiting one, and a stale build is dropped.
func (p *InspectorPane) ShowRowJSON(fields []results.Field, row []any, index int64) {
	p.s.recordInspected(nil)
	p.gen++
	p.current = app.ObjectInfo{Kind: app.KindPlaceholder, Name: "Row " + app.Count(uint64(index+1))} //nolint:gosec // non-negative

	p.setTitle(p.current.Name)
	p.setSubtitle("result row · " + strconv.Itoa(len(fields)) + " fields · JSON")
	p.setActions(app.ObjectInfo{}, "")
	p.rj.row = &inspectedRow{fields: fields, row: row, index: index, asJSON: true}
	p.rj.rowGen = p.gen
	p.showRowCopy()

	p.rj.want = &rowJSONReq{gen: p.gen, fields: fields, row: row, cols: p.rj.cols}
	if !p.rj.busy {
		p.startRowJSON()
	}

	gen := p.gen

	time.AfterFunc(inspectorLoadingDelay, func() {
		p.s.main(func() {
			if gen == p.gen && p.rj.shownGen != gen {
				appkit.SetString(p.status, "Loading…")
				p.setState(stateLoading)
			}
		})
	})
}

// SyncRowForm shows the inspected row as JSON (asJSON) or as the value
// tree when the inspector shows a row in the other form: the row follows
// the bottom tab between JSON and Results. The tree's focus is kept.
func (p *InspectorPane) SyncRowForm(asJSON bool) {
	r := p.rj.row
	if r == nil || r.asJSON == asJSON {
		return
	}

	if asJSON {
		p.ShowRowJSON(r.fields, r.row, r.index)
		p.rj.row.focus = r.focus
	} else {
		p.ShowRow(r.fields, r.row, r.index, r.focus)
	}
}

// ForgetRow stops the shown row from following the bottom tab (its
// result was replaced); the inspector keeps showing it.
func (p *InspectorPane) ForgetRow() { p.rj.row = nil }

// ShowsResultRow reports whether the inspector still shows row index of the
// JSON view's current result as JSON: no other object was shown since
// (each Show* bumps p.gen) and the result was not replaced (ForgetRow).
func (p *InspectorPane) ShowsResultRow(index int64) bool {
	r := p.rj.row

	return r != nil && r.asJSON && r.index == index && p.rj.rowGen == p.gen
}

// showRowCopy shows the copy button for the row just set in p.rj.row
// (after setActions, which hides it).
func (p *InspectorPane) showRowCopy() {
	p.rj.copied = p.rj.row

	tip := copyRowTip
	if p.rj.row.asJSON {
		tip = copyRowJSONTip
	}

	appkit.SetIconTip(p.copyButton, copyIcon, tip)
	appkit.SetHidden(p.copyButton, false)
}

// copyShown is the copy button's action: the object's ID, or the shown
// row as its value lines or as indented JSON, whichever the inspector
// shows. A row is copied whole, built off the main thread, up to
// app.MaxCopyBytes.
func (p *InspectorPane) copyShown() {
	r := p.rj.copied
	if r == nil {
		appkit.CopyToPasteboard(p.copyText)

		return
	}

	form := app.CopyRowValues
	if r.asJSON {
		form = app.CopyRowIndented
	}

	copyRowLater(p.s.main, p.s.notify, form, r.fields, r.row, p.rj.cols)
}

// CopyTip returns the copy button's tooltip (smoke checks).
func (p *InspectorPane) CopyTip() string {
	return objc.GoString(objc.Msg(p.copyButton, "toolTip"))
}

// ClickCopy runs the copy button's action (smoke checks).
func (p *InspectorPane) ClickCopy() { p.copyShown() }

// startRowJSON builds the waiting request in a goroutine (main thread).
func (p *InspectorPane) startRowJSON() {
	req := p.rj.want
	p.rj.want, p.rj.busy = nil, true

	go func() {
		v := buildRowJSON(req.fields, req.row, req.cols)

		p.s.main(func() {
			p.rj.busy = false

			if req.gen == p.gen {
				p.showRowJSON(v, req)
			}

			if p.rj.want == nil {
				return
			}

			if p.rj.want.gen == p.gen {
				p.startRowJSON()
			} else {
				p.rj.want = nil // stale: release its row
			}
		})
	}()
}

func (p *InspectorPane) showRowJSON(v app.RowJSON, req *rowJSONReq) {
	p.rj.shown, p.rj.shownGen, p.rj.shownCols = v, p.gen, req.cols
	p.rj.text.SetSpans(p.rowJSONSpans(v))
	p.setState(stateJSON)
}

// RowJSONColumns returns the layout width of the shown row (smoke).
func (p *InspectorPane) RowJSONColumns() int { return p.rj.shownCols }

// recolorRowJSON applies new theme colors to the shown row.
func (p *InspectorPane) recolorRowJSON() {
	if p.rj.shownGen == p.gen && p.rj.shown.Spans != nil {
		p.rj.text.SetSpans(p.rowJSONSpans(p.rj.shown))
	}
}

// noteColumns is where the inspector breaks a note's lines: the JSON
// view does not wrap, and a 440-point inspector shows about 60 columns.
const noteColumns = 56

// rowJSONSpans colors v by the JSON view's theme colors. Plain text, too
// large to color, follows its note; a row too large to show is only the
// note. The note is secondary text at the top, where it is seen, broken
// into lines at noteColumns.
func (p *InspectorPane) rowJSONSpans(v app.RowJSON) []appkit.Span {
	if v.Spans == nil {
		var out []appkit.Span

		if v.Note != "" {
			note := app.WrapWords(v.Note, noteColumns)
			if v.Text != "" {
				note += "\n\n"
			}

			out = append(out, appkit.Span{Text: note, Color: appkit.SystemColor("secondaryLabelColor")})
		}

		if v.Text != "" {
			out = append(out, appkit.Span{Text: v.Text})
		}

		return out
	}

	var colors map[results.JSONKind]objc.ID
	if p.s != nil && p.s.JSON != nil {
		colors = p.s.JSON.colors
	}

	out := make([]appkit.Span, 0, len(v.Spans))
	for _, sp := range v.Spans {
		out = append(out, appkit.Span{Text: v.Text[sp.Start:sp.End], Color: colors[sp.Kind]})
	}

	return out
}

// ShowsRowJSON reports whether the inspector shows a row as JSON (smoke).
func (p *InspectorPane) ShowsRowJSON() bool {
	return p.rj.shownGen == p.gen && !objc.Send[bool](p.rj.text.Scroll, "isHidden")
}

// RowJSONText returns the shown row's JSON without the note (smoke).
func (p *InspectorPane) RowJSONText() string {
	if !p.ShowsRowJSON() {
		return ""
	}

	return p.rj.shown.Text
}

// RowJSONNote returns the shown row's note, "" when it is colored (smoke).
func (p *InspectorPane) RowJSONNote() string {
	if !p.ShowsRowJSON() {
		return ""
	}

	return p.rj.shown.Note
}

// RowJSONView returns the text view showing a row as JSON (smoke).
func (p *InspectorPane) RowJSONView() *appkit.TextView { return p.rj.text }
