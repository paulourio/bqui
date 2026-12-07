//go:build darwin

package appkit

import (
	"fmt"
	"strings"

	"github.com/paulourio/bqui/internal/objc"
)

// maxDrawnCells bounds the cells whose content an outline remembers
// (Outline.drawn). Past it the record starts over, and the next
// RedrawVisible reloads every row on screen once.
const maxDrawnCells = 4096

// drawnKey names one cell: an item in a column (by identifier).
type drawnKey struct {
	item uint64
	col  string
}

// noteDrawn records what the cell of item in column col shows, as the
// outline hands its view to AppKit.
func (o *Outline) noteDrawn(item uint64, col, content string) {
	if o.drawn == nil || len(o.drawn) >= maxDrawnCells {
		o.drawn = make(map[drawnKey]string)
	}

	o.drawn[drawnKey{item, col}] = content
}

// outlineCellContent is what an outline cell shows, for comparison.
func outlineCellContent(c OutlineCell) string { return fmt.Sprintf("%+v", c) }

// textCellContent is what a text cell shows, for comparison: its
// buttons by their icons and tips (their actions are new functions on
// every call, and show nothing).
func textCellContent(c CellText) string {
	buttons := c.Buttons
	c.Buttons = nil

	var b strings.Builder

	fmt.Fprintf(&b, "%+v", c)

	for _, x := range buttons {
		fmt.Fprintf(&b, "|%+v %q", x.Icon, x.Tip)
	}

	return b.String()
}

// redrawChanged reloads, one item at a time, the rows in rows that have a
// view and whose cells would show something else than they do; rows
// without a view are asked for when they show. It is RedrawVisible for
// outlines with automatic row heights, where
// reloadDataForRowIndexes:columnIndexes: is unsafe (see RedrawVisible)
// and reloadItem: costs a height measure per row.
func (o *Outline) redrawChanged(rows nsRange) {
	n := o.Rows()
	first := min(int64(rows.Location), n)           //nolint:gosec // bounded by the row count
	end := min(int64(rows.Location+rows.Length), n) //nolint:gosec // bounded by the row count

	cols := o.shownColumns()

	for row := first; row < end; row++ {
		if objc.Msg(o.View, "rowViewAtRow:makeIfNecessary:", row, false) == objc.Nil {
			continue
		}

		item := objc.Msg(o.View, "itemAtRow:", row)
		if item == objc.Nil {
			continue
		}

		if o.rowChanged(objc.Uint64(item), cols) {
			objc.Msg(o.View, "reloadItem:", item)
		}
	}
}

// shownColumn is a column AppKit makes views for: its identifier, and
// whether it is the outline column.
type shownColumn struct {
	id      string
	outline bool
}

// shownColumns lists the outline's columns that are not hidden.
func (o *Outline) shownColumns() []shownColumn {
	all := objc.Msg(o.View, "tableColumns")
	outlineCol := objc.Msg(o.View, "outlineTableColumn")

	var cols []shownColumn

	for i := range objc.Send[uint64](all, "count") {
		col := objc.Msg(all, "objectAtIndex:", i)
		if objc.Send[bool](col, "isHidden") {
			continue
		}

		cols = append(cols, shownColumn{id: objc.GoString(objc.Msg(col, "identifier")), outline: col == outlineCol})
	}

	return cols
}

// rowChanged reports whether a cell of item would show something else
// than it was drawn with (or was not recorded).
func (o *Outline) rowChanged(item uint64, cols []shownColumn) bool {
	cs, hasColumns := o.src.(ColumnSource)

	for _, c := range cols {
		var now string

		switch {
		case c.outline:
			now = outlineCellContent(o.src.Cell(item))
		case hasColumns:
			now = textCellContent(cs.CellText(item, c.id))
		default:
			continue // no view in this column
		}

		if was, ok := o.drawn[drawnKey{item, c.id}]; !ok || now != was {
			return true
		}
	}

	return false
}
