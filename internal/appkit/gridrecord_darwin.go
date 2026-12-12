//go:build darwin

package appkit

import "github.com/paulourio/bqui/internal/objc"

// RecordSource is a TableSource whose records can span several lines
// (nested results). With zebra rows on, the grid gives each record one
// band instead of alternating per line, and inside a record it draws a
// rule under the cells CellRule reports. The full-width line under a
// record's last line stays RowSeparator's.
type RecordSource interface {
	TableSource
	// MultiLine reports whether a record can span several lines. While it
	// is false the table draws as a plain one, which bands and rules
	// single-line records the same way without the record row views'
	// per-row work. A change takes effect at the next Reload.
	MultiLine() bool
	// RecordBand is the zebra band (0 or 1) of the record holding row.
	RecordBand(row int) int
	// CellRule reports whether the cell at (row, column) is ruled below.
	CellRule(row int, column string) bool
}

// recordSource returns t's source as a RecordSource whose records can
// span several lines (MultiLine), or false.
func (t *Table) recordSource() (RecordSource, bool) {
	rs, ok := t.src.(RecordSource)
	if !ok || !rs.MultiLine() {
		return nil, false
	}

	return rs, true
}

// rowRecord is what a record table's row view shows: its row's band and
// the view that draws its rules.
type rowRecord struct {
	band  int
	rules objc.ID
}

var (
	rowRecords objc.Registry[*rowRecord] // row view → its record state

	// gridRulesClass draws a row's cell rules. It sits below the row's
	// cells and covers the row; it never handles events itself (an
	// NSView passes a click on to its superview).
	gridRulesClass = objc.LazyClass("BQUIGridRulesView", "NSView", nil, func() []objc.Method {
		return []objc.Method{
			{Sel: "drawRect:", Fn: func(self objc.ID, _ objc.SEL) { drawCellRules(self) }},
			{Sel: "isFlipped", Fn: func(objc.ID, objc.SEL) bool { return true }},
		}
	})
)

// recordRowView prepares a record table's row view rv for row: it records
// the row's band, applies it when it changed, and redraws the rules.
// AppKit colours a reused row view only when its alternating stripe
// changes, so a view moving to a line of the same parity in a record of
// the other band would otherwise keep its old band.
func (t *Table) recordRowView(rv objc.ID, rs RecordSource, row int) {
	rec, ok := rowRecords.Get(rv)
	if !ok {
		b := objc.Send[Rect](rv, "bounds")
		rules := objc.Msg(objc.Msg(gridRulesClass(), "alloc"), "initWithFrame:", b)
		objc.Msg(rules, "setAutoresizingMask:", autoresizeWidth|autoresizeHeight)
		objc.Msg(rv, "addSubview:positioned:relativeTo:", rules, windowBelow, objc.Nil)
		objc.Release(rules)

		rec = &rowRecord{rules: rules}
		rowRecords.Bind(rv, rec)
	}

	if band := rs.RecordBand(row); band != rec.band {
		rec.band = band
		if zebraRows {
			objc.MsgIDs(rv, "setBackgroundColor:", objc.Msg(t.View, "backgroundColor")) // the override picks the band
		}
	}

	objc.MsgBool(rec.rules, "setNeedsDisplay:", true)
}

// recordBackground is the colour a grid row view takes when AppKit asks
// for color: its record's zebra band in a record table with zebra rows on,
// else color itself.
func recordBackground(rv, color objc.ID) objc.ID {
	rec, ok := rowRecords.Get(rv)
	if !ok || !zebraRows {
		return color
	}

	colors := objc.Msg(objc.Cls("NSColor"), "alternatingContentBackgroundColors")
	if uint64(rec.band) >= objc.Send[uint64](colors, "count") { //nolint:gosec // band is 0 or 1
		return color
	}

	return objc.MsgUint(colors, "objectAtIndex:", uint64(rec.band)) //nolint:gosec // checked above
}

// drawCellRules draws the rules of the row whose rules view is self, in
// the table's grid colour across each ruled column (spacing included, so
// they meet the vertical grid lines). A wide table draws only the columns
// it has materialized; syncVisibleColumns redraws when that window moves.
func drawCellRules(self objc.ID) {
	rv := objc.Msg(self, "superview")
	tv := objc.Msg(rv, "superview")

	t, ok := tableByView.Get(tv)
	if !ok {
		return
	}

	rs, ok := t.recordSource()
	if !ok {
		return
	}

	row := objc.SendIntID(tv, "rowForView:", rv)
	if row < 0 {
		return
	}

	cols := objc.Msg(tv, "tableColumns")
	start, end := 0, int(objc.Send[uint64](cols, "count")) //nolint:gosec // bounded by the column count

	if t.virtualCols() && t.visColEnd > t.visColStart {
		start, end = t.visColStart, min(end, t.visColEnd)
	}

	h := objc.Send[Rect](self, "bounds").Size.Height
	filled := false

	for i := start; i < end; i++ {
		col := objc.MsgUint(cols, "objectAtIndex:", uint64(i))
		if objc.Send[bool](col, "isHidden") || !rs.CellRule(int(row), t.columnID(col)) {
			continue
		}

		if !filled {
			objc.Msg(objc.Msg(tv, "gridColor"), "setFill")
			filled = true
		}

		r := objc.Send[Rect](tv, "rectOfColumn:", int64(i))
		objc.Msg(objc.Cls("NSBezierPath"), "fillRect:", MakeRect(r.Origin.X, h-1, r.Size.Width, 1))
	}
}

// redrawRecordRows reapplies the bands and redraws the rules of a record
// table's prepared rows (after a zebra toggle or a column change).
func (t *Table) redrawRecordRows(recolor bool) {
	if _, ok := t.recordSource(); !ok || t.View == objc.Nil {
		return
	}

	rowRect := unionRect(objc.Send[Rect](t.View, "visibleRect"), objc.Send[Rect](t.View, "preparedContentRect"))
	rows := objc.Send[nsRange](t.View, "rowsInRect:", rowRect)
	bg := objc.Msg(t.View, "backgroundColor")

	for r := rows.Location; r < rows.Location+rows.Length; r++ {
		rv := objc.Msg(t.View, "rowViewAtRow:makeIfNecessary:", int64(r), false) //nolint:gosec // a row index
		if rv == objc.Nil {
			continue
		}

		if rec, ok := rowRecords.Get(rv); ok {
			objc.Msg(rec.rules, "setNeedsDisplay:", true)
		}

		if recolor {
			objc.Msg(rv, "setBackgroundColor:", bg) // the override picks the band
		}
	}
}

// RecordRowState reports, for the row view currently displaying row, its
// background colour and whether it has a rules view (smoke checks).
func (t *Table) RecordRowState(row int) (background objc.ID, rules bool) {
	rv := objc.Msg(t.View, "rowViewAtRow:makeIfNecessary:", int64(row), true)
	if rv == objc.Nil {
		return objc.Nil, false
	}

	_, ok := rowRecords.Get(rv)

	return objc.Msg(rv, "backgroundColor"), ok
}
