//go:build darwin

package appkit

import (
	"fmt"
	"testing"

	"github.com/paulourio/bqui/internal/objc"
)

// genSrc is a grid whose every cell, separator and band changes with gen.
type genSrc struct{ gen, rows int }

func (s *genSrc) NumberOfRows() int { return s.rows }
func (s *genSrc) CellText(row int, column string) CellText {
	return CellText{Text: fmt.Sprintf("g%d %s %d", s.gen, column, row)}
}
func (s *genSrc) RowSeparator(row int) bool { return (row+s.gen)%3 == 0 }

// genRecordSrc is genSrc with records of three lines.
type genRecordSrc struct{ genSrc }

func (*genRecordSrc) MultiLine() bool                  { return true }
func (s *genRecordSrc) RecordBand(row int) int         { return (row/3 + s.gen) & 1 }
func (*genRecordSrc) CellRule(int, string) bool        { return false }
func (s *genRecordSrc) source() (TableSource, *genSrc) { return s, &s.genSrc }

// TestReloadInPlaceShowsNewRows: Reload reuses the cells on screen
// instead of making new ones, and shows exactly what reloadData would:
// every cell on screen holds the new text, every row view the new
// separator and band, no cell of a column outside the shown window
// stays, the selection is cleared without a change notice, and rows scrolled to
// afterwards show the new data. The row count grows and shrinks, in
// narrow and wide (virtual column) grids, flat and record, with and
// without cell selection. The rows are filled at the next layout, once
// for any number of reloads before it. Controls: before the Reload the
// checks see the old data, and reloadData passes the same checks.
func TestReloadInPlaceShowsNewRows(t *testing.T) {
	onMain(t, func() {
		objc.Msg(objc.Cls("NSApplication"), "sharedApplication")

		defer SetZebraRows(true)

		SetZebraRows(true)

		cases := []struct {
			name   string
			cols   int
			record bool
			opts   TableOptions
			x      float64
		}{
			{name: "narrow", cols: 6},
			{name: "narrow record cells", cols: 6, record: true, opts: TableOptions{CellSelection: true}},
			{name: "wide", cols: 120, x: 3000},
			{name: "wide record", cols: 120, record: true, x: 1500},
			{name: "wide cells", cols: 120, opts: TableOptions{CellSelection: true}, x: 4500},
		}

		for _, tc := range cases {
			for _, full := range []bool{false, true} {
				checkReloadInPlace(t, tc.name, tc.cols, tc.record, tc.opts, tc.x, full)
			}
		}
	})
}

//nolint:cyclop,funlen // one scenario, step by step
func checkReloadInPlace(t *testing.T, name string, ncols int, record bool, opts TableOptions, x float64, full bool) {
	t.Helper()

	if full {
		name += " (control: reloadData)"
	}

	var (
		src TableSource
		gs  *genSrc
	)

	if record {
		src, gs = (&genRecordSrc{genSrc{gen: 1, rows: 400}}).source()
	} else {
		gs = &genSrc{gen: 1, rows: 400}
		src = gs
	}

	win := NewWindow("reload-in-place", MakeRect(0, 0, 900, 600))
	defer objc.Msg(win, "close")

	tbl := NewTable(src, opts)
	AddFilling(objc.Msg(win, "contentView"), tbl.Scroll, 0)

	cols := make([]TableColumn, ncols)
	for i := range cols {
		cols[i] = TableColumn{ID: fmt.Sprintf("c%d", i), Title: fmt.Sprintf("c%d", i), Width: 80}
	}

	tbl.SetColumns(cols)
	tbl.Reload()
	objc.Msg(win, "orderFront:", objc.Nil)

	settle := func() {
		objc.Msg(objc.Msg(win, "contentView"), "layoutSubtreeIfNeeded")
		objc.Msg(win, "displayIfNeeded")
	}

	scrollTo := func(p Point) {
		ScrollDocumentTo(tbl.Scroll, p)
		settle()
	}

	stripes := objc.Msg(objc.Cls("NSColor"), "alternatingContentBackgroundColors")

	// stale counts what the rows on screen show that the source does not.
	stale := func(where string, report bool) int {
		bad := 0
		miss := func(format string, args ...any) {
			if bad++; report && bad <= 8 {
				t.Errorf("%s: %s: "+format, append([]any{name, where}, args...)...)
			}
		}

		rows := tbl.preparedRows()
		if end := int(rows.Location + rows.Length); end > gs.rows {
			miss("rows up to %d on screen, the source has %d", end, gs.rows)
		}

		shown := 0

		for r := int(rows.Location); r < int(rows.Location+rows.Length); r++ {
			rv := objc.Msg(tbl.View, "rowViewAtRow:makeIfNecessary:", int64(r), false)
			if rv == objc.Nil {
				continue
			}

			if sep, ok := rowSeparators.Get(rv); ok && objc.Send[bool](sep, "isHidden") == gs.RowSeparator(r) {
				miss("row %d separator hidden %v", r, !gs.RowSeparator(r))
			}

			if rs, ok := src.(RecordSource); ok {
				want := objc.Msg(stripes, "objectAtIndex:", uint64(rs.RecordBand(r)))
				if !objc.Send[bool](objc.Msg(rv, "backgroundColor"), "isEqual:", want) {
					miss("row %d does not show band %d", r, rs.RecordBand(r))
				}
			}

			for ci := range ncols {
				v := objc.Msg(tbl.View, "viewAtColumn:row:makeIfNecessary:", int64(ci), int64(r), false)
				if v == objc.Nil {
					if !tbl.skipOffscreenColumn(tbl.colByID[cols[ci].ID]) {
						miss("row %d column %d has no cell", r, ci)
					}

					continue
				}

				shown++

				if tbl.skipOffscreenColumn(tbl.colByID[cols[ci].ID]) {
					miss("row %d column %d outside the window keeps a cell", r, ci)
				}

				tf := objc.Msg(v, "textField")
				if got, want := objc.GoString(objc.Msg(tf, "stringValue")), gs.CellText(r, cols[ci].ID).Text; got != want {
					miss("row %d column %d shows %q, want %q", r, ci, got, want)
				}
			}
		}

		if shown == 0 {
			miss("no cell on screen")
		}

		return bad
	}

	// reload reloads; when the rows on screen stay the same (same is
	// true), an in-place reload must ask for no cell before the layout.
	// AppKit makes the rows a count change brings on screen at once.
	reload := func(same bool) {
		if full {
			objc.Msg(tbl.View, "reloadData")
		} else {
			// Two reloads in a turn fill the rows once, at the layout.
			asks := cellViewAsks

			tbl.Reload()
			tbl.Reload()

			if same && cellViewAsks != asks {
				t.Errorf("%s: the reloads asked for %d cells before the layout", name, cellViewAsks-asks)
			}
		}

		settle()
	}

	// Each step: scroll, select, change the data, reload, check.
	steps := []struct {
		y    float64
		rows int
	}{
		{y: 0, rows: 400},    // same count
		{y: 2500, rows: 600}, // more rows, scrolled down
		{y: 4000, rows: 210}, // fewer rows than the bottom of the screen
		{y: 0, rows: 5},      // fewer rows than the screen
		{y: 0, rows: 400},    // more again
	}

	for i, st := range steps {
		scrollTo(Point{X: x, Y: st.y})
		tbl.SelectRows(1, 3)

		gs.gen++
		gs.rows = st.rows

		if i == 0 && stale("before the reload (control)", false) == 0 {
			t.Errorf("%s: control: the checks find nothing stale before the reload", name)
		}

		made, sel := gridCellsMade, selectionChanges

		reload(i < 2)

		where := fmt.Sprintf("step %d (%d rows, y %v)", i, st.rows, st.y)
		stale(where, true)

		if n := objc.Send[uint64](objc.Msg(tbl.View, "selectedRowIndexes"), "count"); n != 0 {
			t.Errorf("%s: %s: %d rows stay selected", name, where, n)
		}

		if selectionChanges != sel {
			t.Errorf("%s: %s: the table was told of %d selection changes; reloadData tells of none", name, where, selectionChanges-sel)
		}

		if !full && i < 3 && gridCellsMade != made {
			t.Errorf("%s: %s: the reload made %d cells, want none", name, where, gridCellsMade-made)
		}
	}

	// Rows that had no views at the reload show the new data too.
	for y := 0.0; y < float64(gs.rows)*tbl.rowH; y += 700 {
		scrollTo(Point{X: x, Y: y})
		stale(fmt.Sprintf("scrolled to %v", y), true)
	}
}
