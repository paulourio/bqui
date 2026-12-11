//go:build darwin

package appkit

import (
	"slices"
	"strconv"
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

func appendBool(b *strings.Builder, v bool) {
	if v {
		b.WriteByte('1')

		return
	}

	b.WriteByte('0')
}

func appendLenStr(b *strings.Builder, s string) {
	var buf [20]byte

	b.Write(strconv.AppendInt(buf[:0], int64(len(s)), 10))
	b.WriteByte(':')
	b.WriteString(s)
}

func appendUint64(b *strings.Builder, v uint64) {
	var buf [20]byte

	b.Write(strconv.AppendUint(buf[:0], v, 16))
	b.WriteByte(',')
}

// outlineCellContent is what an outline cell shows, for comparison.
func outlineCellContent(c OutlineCell) string {
	var b strings.Builder

	b.Grow(len(c.Title) + len(c.Symbol) + len(c.ToolTip) + 16)
	appendBool(&b, c.Group)
	appendBool(&b, c.Secondary)
	appendBool(&b, c.Wrap)
	appendBool(&b, c.CharWrap)
	appendBool(&b, c.Italic)
	appendLenStr(&b, c.Title)
	appendLenStr(&b, c.Symbol)
	appendLenStr(&b, c.ToolTip)

	return b.String()
}

// textCellContent is what a text cell shows, for comparison: its
// buttons by their icons and tips (their actions are new functions on
// every call, and show nothing).
func textCellContent(c CellText) string {
	var b strings.Builder

	b.Grow(len(c.Text) + len(c.ToolTip) + len(c.Symbol) + 32)
	appendBool(&b, c.Secondary)
	appendBool(&b, c.Mono)
	appendBool(&b, c.Wrap)
	appendBool(&b, c.CharWrap)
	appendBool(&b, c.Italic)
	appendBool(&b, c.Right)
	appendBool(&b, c.Data)
	appendBool(&b, c.Body)
	appendUint64(&b, uint64(c.Align))
	appendUint64(&b, uint64(c.Fill))
	appendUint64(&b, uint64(c.Color))
	appendLenStr(&b, c.Text)
	appendLenStr(&b, c.ToolTip)
	appendLenStr(&b, c.Symbol)

	appendUint64(&b, uint64(len(c.Spans)))

	for _, sp := range c.Spans {
		appendLenStr(&b, sp.Text)
		appendUint64(&b, uint64(sp.Color))
		appendUint64(&b, uint64(sp.Background))
		appendBool(&b, sp.Bold)
		appendLenStr(&b, sp.ToolTip)
		appendLenStr(&b, sp.Link)
	}

	appendUint64(&b, uint64(len(c.Buttons)))

	for _, btn := range c.Buttons {
		appendLenStr(&b, btn.Icon.Symbol)
		appendBool(&b, btn.Icon.Mirrored)
		appendLenStr(&b, btn.Tip)
	}

	return b.String()
}

// redrawChanged refreshes the rows in rows that have a view and whose
// cells would show something else than they do. Fixed-height plain or
// attributed cells without buttons are updated in place to avoid
// per-row Auto Layout height passes; rows whose layout or buttons can
// change fall back to reloadItem:.
func (o *Outline) redrawChanged(rows []int64) {
	cols := o.shownColumns()

	objc.WithPool(func() {
		for _, row := range rows {
			rv := objc.Msg(o.View, "rowViewAtRow:makeIfNecessary:", row, false)
			if rv == objc.Nil {
				continue
			}

			item := objc.Msg(o.View, "itemAtRow:", row)
			if item == objc.Nil {
				continue
			}

			if !o.updateRowInPlace(objc.Uint64(item), row, rv, cols) {
				objc.Msg(o.View, "reloadItem:", item)
			}
		}
	})
}

// shownColumn is a column AppKit makes views for: its index in
// tableColumns, its identifier, and whether it is the outline column.
type shownColumn struct {
	index   int64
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

		cols = append(cols, shownColumn{
			index:   int64(i),
			id:      objc.GoString(objc.Msg(col, "identifier")),
			outline: col == outlineCol,
		})
	}

	return cols
}

// updateRowInPlace updates any changed cells of item at row in place and
// reports true if every changed cell was updated without reloadItem:.
func (o *Outline) updateRowInPlace(item uint64, row int64, rv objc.ID, cols []shownColumn) bool {
	cs, hasColumns := o.src.(ColumnSource)

	for _, c := range cols {
		switch {
		case c.outline:
			if !o.updateOutlineCellInPlace(item, row, rv, c) {
				return false
			}
		case hasColumns:
			if !o.updateTextCellInPlace(cs, item, row, c) {
				return false
			}
		}
	}

	return true
}

func (o *Outline) updateOutlineCellInPlace(item uint64, row int64, rv objc.ID, c shownColumn) bool {
	oc := o.src.Cell(item)
	now := outlineCellContent(oc)

	if was, ok := o.drawn[drawnKey{item, c.id}]; ok && now == was {
		return true
	}

	if oc.Group || oc.Wrap || objc.Send[bool](rv, "isGroupRowStyle") {
		return false
	}

	cell := objc.Msg(o.View, "viewAtColumn:row:makeIfNecessary:", c.index, row, false)
	if cell == objc.Nil || objc.GoString(objc.Msg(cell, "identifier")) != outlineCellViewID(oc, o.opts.AutomaticRowHeights) {
		return false
	}

	applyOutlineCell(cell, oc)
	o.noteDrawn(item, c.id, now)

	return true
}

func (o *Outline) updateTextCellInPlace(cs ColumnSource, item uint64, row int64, c shownColumn) bool {
	ct := cs.CellText(item, c.id)
	if ct.Body {
		return o.updateBodyCellInPlace(row, c, ct)
	}

	now := textCellContent(ct)
	was, had := o.drawn[drawnKey{item, c.id}]

	if len(ct.Buttons) > 0 {
		if !had || now != was {
			return false
		}

		cell := objc.Msg(o.View, "viewAtColumn:row:makeIfNecessary:", c.index, row, false)

		return rebindCellButtons(cell, ct.Buttons)
	}

	if had && now == was {
		return true
	}

	if ct.Wrap {
		return false
	}

	cell := objc.Msg(o.View, "viewAtColumn:row:makeIfNecessary:", c.index, row, false)
	if cell == objc.Nil || objc.GoString(objc.Msg(cell, "identifier")) != textCellViewID(ct, o.opts.AutomaticRowHeights) {
		return false
	}

	tf := objc.Msg(cell, "textField")
	if tf == objc.Nil {
		return false
	}

	font := cellFont(ct, o.dataFamily)
	if o.opts.AutomaticRowHeights && objc.Msg(tf, "font") != font {
		return false
	}

	applyTextCell(cell, ct, font)
	o.noteDrawn(item, c.id, now)

	return true
}

func (o *Outline) updateBodyCellInPlace(row int64, c shownColumn, ct CellText) bool {
	if !o.opts.AutomaticRowHeights {
		return false
	}

	cell := objc.Msg(o.View, "viewAtColumn:row:makeIfNecessary:", c.index, row, false)
	if cell == objc.Nil {
		return false
	}

	b, ok := o.bodies[cell]
	if !ok {
		return false
	}

	font := cellFont(ct, o.dataFamily)
	if b.mono != ct.Mono || b.data != ct.Data || b.italic != ct.Italic || b.charWrap != ct.CharWrap || b.font != font {
		return false
	}

	if ct.ToolTip != b.toolTip {
		b.toolTip = ct.ToolTip
		objc.Msg(cell, "setToolTip:", stringOrNil(ct.ToolTip))
	}

	spans := ct.Spans
	if len(spans) == 0 {
		spans = []Span{{Text: ct.Text}}
	}

	return o.restyleBodyCell(b, spans)
}

func rebindCellButtons(cell objc.ID, buttons []CellButton) bool {
	if cell == objc.Nil {
		return false
	}

	subviews := objc.Msg(cell, "subviews")
	if objc.Send[uint64](subviews, "count") != uint64(1+len(buttons)) {
		return false
	}

	subIdx := uint64(1)
	for _, b := range slices.Backward(buttons) {
		btn := objc.Msg(subviews, "objectAtIndex:", subIdx)
		subIdx++
		target := objc.Msg(btn, "target")
		run := b.Run
		if !objc.SetTarget(target, func(objc.ID) {
			if run != nil {
				run()
			}
		}) {
			return false
		}

		SetToolTip(btn, b.Tip)
	}

	return true
}
