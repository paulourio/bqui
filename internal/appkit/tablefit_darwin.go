//go:build darwin

package appkit

import (
	"strings"

	"github.com/paulourio/bqui/internal/objc"
)

// FitTextSource is an optional TableSource extension that supplies the text
// auto-fit measures. CellText may have side effects (fetching more rows when
// a line near the end is drawn); FitText must not. Without it, auto-fit
// reads CellText.
type FitTextSource interface {
	FitText(row int, column string) CellText
}

const (
	// fitSampleRows is how many rows auto-fit samples: a wider value further
	// down does not widen its column, so columns do not jump while scrolling.
	fitSampleRows = 200
	// maxFitCache bounds the cached text widths (cleared when full).
	maxFitCache = 4096
)

// tableFit is a Table's auto-fit state (main thread only).
type tableFit struct {
	// manual holds the columns the user resized; auto-fit leaves them alone
	// until SetColumns or ResetColumnWidths. Bounded by the column count.
	manual map[string]bool
	// rows and cols are the rows and columns the last fit sampled, font the
	// cell font it measured with.
	rows, cols int
	font       fontKey
	// pending: a fit is queued; applying: widths are being set by a fit.
	pending, applying bool
	// cache holds measured widths for the cell font cacheFont and the
	// title size cacheTitle.
	cache      map[FitCell]float64
	cacheFont  fontKey
	cacheTitle float64
}

// fitLimits returns the table's limits, Max scaled with its cell font.
func (t *Table) fitLimits() FitLimits {
	lim := t.opts.Fit.WithDefaults()
	lim.Max *= max(1, t.FontSize()/defaultGridFont)

	return lim
}

// fontKey names the table's cell font, which fitted widths depend on.
func (t *Table) fontKey() fontKey { return fontKey{family: t.family, size: t.FontSize()} }

// defaultGridFont is the grid font size the fit limits are given for.
const defaultGridFont = 12.0

// queueFit fits the columns once on the main loop, outside any delegate
// callback (several triggers coalesce into one fit).
func (t *Table) queueFit() {
	if !t.opts.AutoFit || t.fit.pending {
		return
	}

	t.fit.pending = true

	t.later(func() {
		t.fit.pending = false
		t.fitNow()
	})
}

// noteRowsForFit queues a fit while the sample is still filling, or after
// the grid font changed.
func (t *Table) noteRowsForFit() {
	if !t.opts.AutoFit {
		return
	}

	want := FitSampleRows(t.src.NumberOfRows(), max(1, t.fit.cols), fitSampleRows, t.fitLimits().Cells)
	if want > t.fit.rows || t.fontKey() != t.fit.font {
		t.queueFit()
	}
}

// fitColumns returns the columns auto-fit sizes: visible, not fixed and,
// unless withManual, not resized by the user.
func (t *Table) fitColumns(withManual string) []TableColumn {
	var out []TableColumn

	for _, c := range t.cols {
		if c.Fixed || (t.fit.manual[c.ID] && c.ID != withManual) {
			continue
		}

		if col, ok := t.colByID[c.ID]; !ok || objc.Send[bool](col, "isHidden") {
			continue
		}

		out = append(out, c)
	}

	return out
}

// measureFit computes widths for cols from the first sampled rows using the
// table's default fit limits.
func (t *Table) measureFit(cols []TableColumn) (widths []float64, rows int) {
	return t.measureFitWith(cols, t.fitLimits())
}

// measureFitWith computes widths for cols from the first sampled rows using lim.
func (t *Table) measureFitWith(cols []TableColumn, lim FitLimits) (widths []float64, rows int) {
	font, title := t.fontKey(), t.TitleFontSize()
	if font != t.fit.cacheFont || title != t.fit.cacheTitle || len(t.fit.cache) >= maxFitCache {
		t.fit.cache, t.fit.cacheFont, t.fit.cacheTitle = make(map[FitCell]float64), font, title
	}

	fit := make([]FitColumn, len(cols))
	for i, c := range cols {
		fit[i] = FitColumn{Header: c.Title, Min: c.MinWidth}
	}

	rows = FitSampleRows(t.src.NumberOfRows(), len(cols), fitSampleRows, lim.Cells)
	fts, hasFit := t.src.(FitTextSource)
	badges := badgeWidthMeasurer{table: t}

	for row := range rows {
		for i, c := range cols {
			var ct CellText
			if hasFit {
				ct = fts.FitText(row, c.ID)
			} else {
				ct = t.src.CellText(row, c.ID)
			}

			text := fitCellText(ct, lim.TextBytes)
			if ct.Badge != "" {
				text.Extra += badges.extra(ct.Badge, text.Text != "")
			}

			if text.Text != "" || text.Extra > 0 {
				fit[i].Texts = append(fit[i].Texts, text)
			}
		}
	}

	family, size := t.family, t.FontSize()
	measure := func(c FitCell) float64 {
		w := textWidthAt(family, size, c.Text, c.Font)
		if len(t.fit.cache) < maxFitCache {
			t.fit.cache[c] = w
		}

		return w
	}
	known := func(c FitCell) (float64, bool) {
		w, ok := t.fit.cache[c]

		return w, ok
	}

	return FitWidths(fit, measure, known, lim), rows
}

// fitCellText is the text auto-fit measures for a cell, clipped to n bytes:
// spans are joined, and italic text is measured in the regular font.
func fitCellText(c CellText, n int) FitCell {
	text := c.Text

	if len(c.Spans) > 0 {
		var b strings.Builder

		for _, s := range c.Spans {
			if b.Len() >= n {
				break
			}

			b.WriteString(s.Text)
		}

		text = b.String()
	}

	font := FontRegular
	if c.Mono {
		font = FontMono
	}

	return FitCell{Text: ClipFitText(text, n), Font: font, Extra: max(c.TrailingPad, 0)}
}

type badgeWidthMeasurer struct {
	table *Table
	font  objc.ID
	cache map[string]float64
}

func (m *badgeWidthMeasurer) extra(label string, hasText bool) float64 {
	if m.cache == nil {
		m.font = m.table.pillFont()
		m.cache = make(map[string]float64, 8)
	}

	bw, ok := m.cache[label]
	if !ok {
		bw = badgeBoxWidth(label, m.font)
		m.cache[label] = bw
	}

	if hasText {
		return bw + badgeTextGap
	}

	return bw
}

// preFitWidths computes initial auto-fit widths for cols before they are
// attached to the NSTableView, avoiding per-column resize notifications and
// table re-layouts during SetColumns.
func (t *Table) preFitWidths(cols []TableColumn) map[string]float64 {
	fitCols := make([]TableColumn, 0, len(cols))
	for _, c := range cols {
		if !c.Fixed {
			fitCols = append(fitCols, c)
		}
	}

	widths, rows := t.measureFit(fitCols)
	t.fit.rows, t.fit.cols, t.fit.font = rows, len(fitCols), t.fontKey()

	out := make(map[string]float64, len(fitCols))
	for i, c := range fitCols {
		out[c.ID] = widths[i]
	}

	return out
}

// fitNow fits every auto-fitted column to its header and sampled rows.
func (t *Table) fitNow() {
	if !t.opts.AutoFit || t.View == objc.Nil {
		return
	}

	cols := t.fitColumns("")
	widths, rows := t.measureFit(cols)
	t.fit.rows, t.fit.cols, t.fit.font = rows, len(cols), t.fontKey()

	t.fit.applying = true
	defer func() { t.fit.applying = false }()

	changed := false

	t.batchColumnWidths(func() {
		for i, c := range cols {
			if t.ColumnWidth(c.ID) != widths[i] {
				t.SetColumnWidth(c.ID, widths[i])
				changed = true
			}
		}
	})

	if changed {
		t.syncVisibleColumns(false)
	}
}

// batchColumnWidths runs fn, which resizes columns, as one update of the
// table. Each width change on its own makes AppKit lay out every live row
// again from the resized column on, re-adding each later column's view
// (and looking the column up in a list), so resizing every column of a
// grid with live rows costs rows × columns² view adds: 7.9 s for 449
// columns on a macOS 26 guest, 145 ms in one update.
func (t *Table) batchColumnWidths(fn func()) {
	objc.Msg(t.View, "beginUpdates")
	defer objc.Msg(t.View, "endUpdates")

	fn()
}

// ResetColumnWidths forgets the columns the user resized and fits every
// column again.
func (t *Table) ResetColumnWidths() {
	clear(t.fit.manual)
	t.fitNow()
}

// explicitFitMaxWidth caps an explicit single-column auto-fit (double-clicking
// a column edge), scaled with the grid font.
const explicitFitMaxWidth = 1200.0

// FitColumn sizes column id to its header and sampled rows (bounded by
// explicitFitMaxWidth scaled with the grid font), leaving other columns
// unchanged. When the fitted width fits within the default AutoFit cap, manual
// sizing is cleared so auto-fit tracks column id again; when it exceeds the
// default cap, it is held as manual so subsequent row-arrival fits do not
// shrink it back.
func (t *Table) FitColumn(id string) {
	if !t.opts.AutoFit || t.View == objc.Nil {
		return
	}

	idx, ok := t.colIndex[id]
	if !ok {
		return
	}

	c := t.cols[idx]
	if c.Fixed {
		return
	}

	if col, ok := t.colByID[id]; !ok || objc.Send[bool](col, "isHidden") {
		return
	}

	defaultLim := t.fitLimits()
	lim := defaultLim
	lim.Max = max(defaultLim.Max, explicitFitMaxWidth*max(1, t.FontSize()/defaultGridFont))

	widths, _ := t.measureFitWith([]TableColumn{c}, lim)
	if len(widths) == 0 {
		return
	}

	w := widths[0]
	if w > defaultLim.Max {
		if t.fit.manual == nil {
			t.fit.manual = make(map[string]bool)
		}

		t.fit.manual[id] = true
	} else {
		delete(t.fit.manual, id)
	}

	t.fit.applying = true
	changed := t.ColumnWidth(id) != w
	if changed {
		t.SetColumnWidth(id, w)
	}
	t.fit.applying = false

	if changed {
		t.syncVisibleColumns(false)
	}
}

// FitWidth returns the width auto-fit gives column id now, whether or not
// the user resized it (0 if the column is not auto-fitted).
func (t *Table) FitWidth(id string) float64 {
	cols := t.fitColumns(id)
	widths, _ := t.measureFit(cols)

	for i, c := range cols {
		if c.ID == id {
			return widths[i]
		}
	}

	return 0
}

// AutoFitColumns returns the columns auto-fit sizes now: visible, not
// fixed and not resized by the user (smoke checks).
func (t *Table) AutoFitColumns() []string {
	if !t.opts.AutoFit {
		return nil
	}

	cols := t.fitColumns("")
	ids := make([]string, len(cols))

	for i, c := range cols {
		ids[i] = c.ID
	}

	return ids
}

// ColumnWidth returns column id's current width (0 if there is none).
func (t *Table) ColumnWidth(id string) float64 {
	col, ok := t.colByID[id]
	if !ok {
		return 0
	}

	return objc.Send[float64](col, "width")
}

// UserSized reports whether the user resized column id by hand.
func (t *Table) UserSized(id string) bool { return t.fit.manual[id] }

// noteColumnResized records a column the user resized. userIndex is the
// header's resizedColumn: AppKit sets it only while the user drags a
// divider, so resizes made by code, and the compensating resizes of other
// columns, are not the user's.
func (t *Table) noteColumnResized(col objc.ID, userIndex int64) {
	if t.fit.applying || userIndex < 0 || col == objc.Nil {
		return
	}

	cols := objc.Msg(t.View, "tableColumns")
	if uint64(userIndex) >= objc.Send[uint64](cols, "count") || objc.Msg(cols, "objectAtIndex:", uint64(userIndex)) != col {
		return
	}

	if t.fit.manual == nil {
		t.fit.manual = make(map[string]bool)
	}

	t.fit.manual[t.columnID(col)] = true
}

// onColumnDidResize handles NSTableViewColumnDidResizeNotification.
func (t *Table) onColumnDidResize(notif objc.ID) {
	if !t.opts.AutoFit || notif == objc.Nil {
		return
	}

	col := objc.Msg(objc.Msg(notif, "userInfo"), "objectForKey:", objc.String("NSTableColumn"))
	header := objc.Msg(t.View, "headerView")

	userIndex := int64(-1)
	if header != objc.Nil {
		userIndex = objc.Send[int64](header, "resizedColumn")
	}

	t.noteColumnResized(col, userIndex)
}
