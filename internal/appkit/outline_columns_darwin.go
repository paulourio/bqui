//go:build darwin

package appkit

import (
	"math"
	"slices"

	"github.com/paulourio/bqui/internal/objc"
)

const (
	// cellTextInset is what a cell adds around its text on one line: the
	// text field's 2pt constraints on each side plus NSTextField's own
	// 2pt text inset on each side.
	cellTextInset = 8.0
	// headerTextInset is the header cell's padding around its title.
	headerTextInset = 12.0
	// cellIconWidth is an outline cell's symbol and the gap after it.
	cellIconWidth = 22.0
	// maxFitRows bounds the rows ContentWidths measures.
	maxFitRows = 1000
)

// ContentWidths returns, for each visible column ID, the width that
// shows its header and every cell of the rows now in the outline on one
// line: expanded items count, collapsed children and group rows (which
// span the row) do not. The outline column includes each row's
// indentation and disclosure triangle. Text is measured in the fonts
// the cells draw with. Only the first 1,000 rows are measured, and only
// the first DefaultFitLimits.TextBytes bytes of each text.
//
// Columns listed in skip (such as a Fill column when Overflow is false)
// still appear in the returned map with their header width, but skip
// per-row CellText fetching and text measurement.
func (o *Outline) ContentWidths(skip ...string) map[string]float64 {
	out, cols := o.visibleFitColumns(skip)
	if len(cols) == 0 {
		return out
	}

	cs, _ := o.src.(ColumnSource)
	n := DefaultFitLimits.TextBytes

	objc.WithPool(func() {
		m := newCellMeasure(o.dataFamily)

		for row := range min(o.Rows(), maxFitRows) {
			item := objc.Uint64(objc.Msg(o.View, "itemAtRow:", row))

			cell := o.src.Cell(item)
			if cell.Group {
				continue
			}

			for _, c := range cols {
				var w float64

				switch {
				case c.outline:
					indent := objc.Send[Rect](o.View, "frameOfCellAtColumn:row:", c.index, row).Origin.X -
						objc.Send[Rect](o.View, "rectOfColumn:", c.index).Origin.X

					w = indent + m.width(ClipFitText(cell.Title, n), CellText{})
					if cell.Symbol != "" {
						w += cellIconWidth
					}
				case cs != nil:
					t := cs.CellText(item, c.id)
					w = m.width(ClipFitText(t.Text, n), t)
				}

				out[c.id] = max(out[c.id], w)
			}
		}
	})

	return out
}

// CellTextWidths are the one-line widths of texts in a cell drawn as c
// (its Text is not read), insets included: what ContentWidths counts for
// a ColumnSource cell. The fonts are set up once for all of them.
func (o *Outline) CellTextWidths(texts []string, c CellText) []float64 {
	out := make([]float64, len(texts))

	objc.WithPool(func() {
		m := newCellMeasure(o.dataFamily)

		for i, t := range texts {
			out[i] = m.width(ClipFitText(t, DefaultFitLimits.TextBytes), c)
		}
	})

	return out
}

type fitColumn struct {
	id      string
	index   int64
	outline bool
}

func (o *Outline) visibleFitColumns(skip []string) (map[string]float64, []fitColumn) {
	out := make(map[string]float64)

	var cols []fitColumn

	all := objc.Msg(o.View, "tableColumns")
	outlineCol := objc.Msg(o.View, "outlineTableColumn")

	for i := range objc.Send[uint64](all, "count") {
		col := objc.Msg(all, "objectAtIndex:", i)
		if objc.Send[bool](col, "isHidden") {
			continue
		}

		id := objc.GoString(objc.Msg(col, "identifier"))
		title := objc.GoString(objc.Msg(objc.Msg(col, "headerCell"), "stringValue"))
		out[id] = math.Ceil(TextWidth(title, FontHeader)) + headerTextInset

		if slices.Contains(skip, id) {
			continue
		}

		cols = append(cols, fitColumn{id: id, index: int64(i), outline: col == outlineCol})
	}

	return out, cols
}

// cellMeasure measures cell texts with font attributes built once (in the
// caller's autorelease pool). data and dataItalic are nil without a data
// family.
type cellMeasure struct{ regular, mono, data, dataItalic objc.ID }

func newCellMeasure(dataFamily string) cellMeasure {
	fontKey, _ := attributeKeys()
	dict := func(font objc.ID) objc.ID {
		return objc.Msg(objc.Cls("NSDictionary"), "dictionaryWithObject:forKey:", font, fontKey)
	}

	m := cellMeasure{
		regular: dict(uiSystemFont()),
		mono:    dict(objc.Msg(objc.Cls("NSFont"), "monospacedSystemFontOfSize:weight:", UISize(monoFontSize), 0.0)),
	}

	if dataFamily != "" {
		fs := dataFonts(dataFamily)
		m.data, m.dataItalic = dict(fs.regular), dict(fs.italic)
	}

	return m
}

// width is the one-line width of a cell showing text as c asks (its Text
// is not read), in the font textCell gives it, insets included ("" needs
// none).
func (m cellMeasure) width(text string, c CellText) float64 {
	if text == "" {
		return 0
	}

	attrs := m.regular

	switch {
	case c.Data && m.data != objc.Nil:
		attrs = m.data
		if c.Italic {
			attrs = m.dataItalic
		}
	case c.Mono:
		attrs = m.mono
	}

	return math.Ceil(objc.Send[Size](objc.String(text), "sizeWithAttributes:", attrs).Width) + cellTextInset
}

// RemeasureRowHeights recomputes every automatic row height from
// scratch, for after columns change width. InvalidateRowHeights lets
// rows grow, but rows measured while a column was narrower stay too tall
// after it widens; switching automatic row heights off and on drops the
// cached heights.
func (o *Outline) RemeasureRowHeights() {
	if o == nil || o.View == objc.Nil || !o.opts.AutomaticRowHeights {
		return
	}

	checkReentrancy("outline remeasure heights")
	objc.Msg(o.View, "setUsesAutomaticRowHeights:", false)
	objc.Msg(o.View, "setUsesAutomaticRowHeights:", true)
	o.InvalidateRowHeights()
}

// ColumnWidth returns the width of the column with identifier id (0 if
// there is none).
func (o *Outline) ColumnWidth(id string) float64 {
	col := objc.Msg(o.View, "tableColumnWithIdentifier:", objc.String(id))
	if col == objc.Nil {
		return 0
	}

	return objc.Send[float64](col, "width")
}

// SetColumnHidden hides or shows the column with identifier id, if any.
func (o *Outline) SetColumnHidden(id string, hidden bool) {
	checkReentrancy("outline hide column")

	if col := objc.Msg(o.View, "tableColumnWithIdentifier:", objc.String(id)); col != objc.Nil {
		objc.Msg(col, "setHidden:", hidden)
	}
}

// ColumnOrder returns the column IDs in display order, hidden ones
// included.
func (o *Outline) ColumnOrder() []string {
	all := objc.Msg(o.View, "tableColumns")
	n := objc.Send[uint64](all, "count")
	ids := make([]string, 0, n)

	for i := range n {
		ids = append(ids, objc.GoString(objc.Msg(objc.Msg(all, "objectAtIndex:", i), "identifier")))
	}

	return ids
}

// SetColumnOrder moves the named columns to the front in the given
// order; unknown IDs are skipped and unnamed columns keep their relative
// order after them. OnColumnsMoved does not run.
func (o *Outline) SetColumnOrder(ids []string) {
	checkReentrancy("outline move column")

	o.moving = true
	defer func() { o.moving = false }()

	var next int64

	for _, id := range ids {
		if !slices.Contains(o.ColumnOrder(), id) {
			continue
		}

		cur := objc.Send[int64](o.View, "columnWithIdentifier:", objc.String(id))
		if cur > next {
			objc.Msg(o.View, "moveColumn:toColumn:", cur, next)
		}

		if cur >= next {
			next++
		}
	}
}
