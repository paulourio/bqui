//go:build darwin

package appkit

import (
	"fmt"
	"strconv"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/objc"
)

type wideGridSrc struct {
	rows int
}

func (s wideGridSrc) NumberOfRows() int { return s.rows }

func (wideGridSrc) CellText(row int, column string) CellText {
	return CellText{Text: column + ":" + strconv.Itoa(row)}
}

func (wideGridSrc) RowSeparator(int) bool { return false }

// countRowCells counts non-nil materialized cell views across all columns of row.
func countRowCells(tv objc.ID, row, cols int) int {
	n := 0

	for ci := range cols {
		if objc.Msg(tv, "viewAtColumn:row:makeIfNecessary:", int64(ci), int64(row), false) != objc.Nil {
			n++
		}
	}

	return n
}

// TestWideTableVirtualColumnsAndFastReplace verifies that an 800-column table:
//   - materializes only the horizontal viewport window (+ overscan) rather than
//     all 800 columns per row, while a control table at wideColThreshold still
//     materializes all of its columns;
//   - populates far-right columns and evicts far-left columns on horizontal scroll;
//   - replaces 800 columns while rows are live in well under a second (no O(C^2) hang).
func TestWideTableVirtualColumnsAndFastReplace(t *testing.T) {
	onMain(t, func() {
		const (
			wideCols = 800
			rows     = 2000
		)

		makeCols := func(n int, prefix string) []TableColumn {
			cols := make([]TableColumn, n)
			for i := range n {
				id := fmt.Sprintf("%s%d", prefix, i)
				cols[i] = TableColumn{ID: id, Title: id, Width: 90, MinWidth: 48}
			}

			return cols
		}

		// Control just at the threshold: every column is materialized.
		ctl := NewTable(wideGridSrc{rows: 20}, TableOptions{})
		ctlWin := NewWindow("wide-ctl", MakeRect(0, 0, 800, 300))
		defer objc.Msg(ctlWin, "close")

		AddFilling(objc.Msg(ctlWin, "contentView"), ctl.Scroll, 0)
		ctl.SetColumns(makeCols(wideColThreshold, "k"))
		ctl.Reload()
		objc.Msg(objc.Msg(ctlWin, "contentView"), "layoutSubtreeIfNeeded")
		objc.Msg(ctlWin, "displayIfNeeded")

		if got := countRowCells(ctl.View, 0, wideColThreshold); got != wideColThreshold {
			t.Errorf("control table (%d cols): row 0 materialized %d cells, want %d", wideColThreshold, got, wideColThreshold)
		}

		// 800-column table with AutoFit enabled (matches ResultsPane).
		tbl := NewTable(wideGridSrc{rows: rows}, TableOptions{AutoFit: true})
		win := NewWindow("wide-800", MakeRect(0, 0, 900, 400))
		defer objc.Msg(win, "close")

		AddFilling(objc.Msg(win, "contentView"), tbl.Scroll, 0)

		t0 := time.Now()
		tbl.SetColumns(makeCols(wideCols, "c"))
		tbl.Reload()
		objc.Msg(win, "orderFront:", objc.Nil)
		objc.Msg(objc.Msg(win, "contentView"), "layoutSubtreeIfNeeded")
		objc.Msg(win, "displayIfNeeded")
		initialDur := time.Since(t0)

		row0Cells := countRowCells(tbl.View, 0, wideCols)
		if row0Cells == 0 || row0Cells > 64 {
			t.Errorf("800-col table row 0 materialized %d cells, want in [1, 64]", row0Cells)
		}

		if info := TableRenderedCell(tbl, 0, "c0"); !info.Found || info.Text != "c0:0" {
			t.Errorf("initial c0 = %+v, want Found=true Text=c0:0", info)
		}

		if info := TableRenderedCell(tbl, 0, "c799"); info.Found {
			t.Errorf("far-offscreen c799 should not be materialized initially, got %+v", info)
		}

		// Scroll horizontally to column 400 and verify cells populate and c0 evicts.
		tbl.ScrollToColumn("c400")
		objc.Msg(objc.Msg(win, "contentView"), "layoutSubtreeIfNeeded")
		objc.Msg(win, "displayIfNeeded")

		if info := TableRenderedCell(tbl, 0, "c400"); !info.Found || info.Text != "c400:0" {
			t.Errorf("after scroll to c400: got %+v, want Found=true Text=c400:0", info)
		}

		if info := TableRenderedCell(tbl, 0, "c0"); info.Found {
			t.Errorf("after scroll to c400: c0 should be evicted, got %+v", info)
		}

		if got := countRowCells(tbl.View, 0, wideCols); got == 0 || got > 64 {
			t.Errorf("after scroll to c400: row 0 materialized %d cells, want in [1, 64]", got)
		}

		// Scroll to the final column c799.
		tbl.ScrollToColumn("c799")
		objc.Msg(objc.Msg(win, "contentView"), "layoutSubtreeIfNeeded")
		objc.Msg(win, "displayIfNeeded")

		if info := TableRenderedCell(tbl, 0, "c799"); !info.Found || info.Text != "c799:0" {
			t.Errorf("after scroll to c799: got %+v, want Found=true Text=c799:0", info)
		}

		// Replace 800 live columns (clear -> rebuild -> replace) without O(C^2) hang.
		t1 := time.Now()
		tbl.SetColumns(nil)
		tbl.SetColumns(makeCols(wideCols, "d"))
		tbl.Reload()
		objc.Msg(objc.Msg(win, "contentView"), "layoutSubtreeIfNeeded")
		objc.Msg(win, "displayIfNeeded")
		replaceDur := time.Since(t1)

		if info := TableRenderedCell(tbl, 0, "d0"); !info.Found || info.Text != "d0:0" {
			t.Errorf("after replace d0 = %+v, want Found=true Text=d0:0", info)
		}

		t.Logf("800-col initial=%s replace=%s row0Cells=%d", initialDur.Round(time.Millisecond), replaceDur.Round(time.Millisecond), row0Cells)

		if replaceDur > 5*time.Second {
			t.Errorf("800-col SetColumns replace took %s, want < 5s", replaceDur)
		}
	})
}

// TestWideTableNoBlankColumnsWhileScrolling: a wide table materializes
// only a few columns past the visible ones, so every sideways scroll
// step must give each column in view its cells before the frame draws,
// in either direction and with rows scrolled. The step (13 pt) is
// smaller than any column, so every column edge is crossed.
func TestWideTableNoBlankColumnsWhileScrolling(t *testing.T) {
	onMain(t, func() {
		const cols = wideColThreshold + 72

		tbl := NewTable(wideGridSrc{rows: 300}, TableOptions{})
		win := NewWindow("wide-blank", MakeRect(0, 0, 900, 400))
		defer objc.Msg(win, "close")

		AddFilling(objc.Msg(win, "contentView"), tbl.Scroll, 0)

		tc := make([]TableColumn, cols)
		for i := range tc {
			id := fmt.Sprintf("c%d", i)
			tc[i] = TableColumn{ID: id, Title: id, Width: float64(50 + 9*(i%7))}
		}

		tbl.SetColumns(tc)
		tbl.Reload()
		objc.Msg(win, "orderFront:", objc.Nil)

		frame := func(x, y float64) {
			ScrollDocumentTo(tbl.Scroll, Point{X: x, Y: y})
			objc.Msg(objc.Msg(win, "contentView"), "layoutSubtreeIfNeeded")
			objc.Msg(win, "displayIfNeeded")
		}

		blank := 0
		check := func(x, y float64) {
			vis := objc.Send[Rect](tbl.View, "visibleRect")
			cr := objc.Send[nsRange](tbl.View, "columnsInRect:", vis)
			rr := objc.Send[nsRange](tbl.View, "rowsInRect:", vis)

			for _, r := range []uint64{rr.Location, rr.Location + rr.Length/2, rr.Location + rr.Length - 1} {
				for c := cr.Location; c < cr.Location+cr.Length; c++ {
					if objc.Msg(tbl.View, "viewAtColumn:row:makeIfNecessary:", int64(c), int64(r), false) == objc.Nil {
						if blank < 5 {
							t.Errorf("at (%v, %v): column %d of row %d in view has no cell", x, y, c, r)
						}

						blank++
					}
				}
			}
		}

		docW := objc.Send[Rect](tbl.View, "frame").Size.Width

		for _, y := range []float64{0, 1717} {
			for x := 0.0; x < docW; x += 13 {
				frame(x, y)
				check(x, y)
			}

			for x := docW; x > 0; x -= 13 {
				frame(x, y)
				check(x, y)
			}
		}

		if blank > 0 {
			t.Errorf("%d cells in view were blank", blank)
		}
	})
}
