//go:build darwin

package appkit

import (
	"fmt"
	"testing"

	"github.com/paulourio/bqui/internal/objc"
)

// TestFitResizesColumnsInOneUpdate: auto-fit of a 449-column grid with
// live rows lays the rows out once. Each width change on its own makes
// AppKit ask again, in every live row, for the view of every column after
// the resized one, so a fit that changes every width asked rows ×
// columns² times (seconds on a wide result). The fit may ask for each
// row's columns a few times, no more. Control: setting 60 of the widths
// one at a time asks far more often, so the count sees the re-layouts.
func TestFitResizesColumnsInOneUpdate(t *testing.T) {
	onMain(t, func() {
		const cols = 449

		tbl := NewTable(wideGridSrc{rows: 300}, TableOptions{AutoFit: true})
		win := NewWindow("fit-batch", MakeRect(0, 0, 1400, 900))
		defer objc.Msg(win, "close")

		AddFilling(objc.Msg(win, "contentView"), tbl.Scroll, 0)

		tc := make([]TableColumn, cols)
		for i := range tc {
			id := fmt.Sprintf("c%d", i)
			tc[i] = TableColumn{ID: id, Title: id, Width: 30}
		}

		tbl.SetColumns(tc)
		tbl.Reload()
		objc.Msg(win, "orderFront:", objc.Nil)

		settle := func() {
			objc.Msg(objc.Msg(win, "contentView"), "layoutSubtreeIfNeeded")
			objc.Msg(win, "displayIfNeeded")
		}

		narrow := func() {
			for _, c := range tc {
				tbl.SetColumnWidth(c.ID, 30)
			}
		}

		tbl.batchColumnWidths(narrow)
		settle()

		rowRect := unionRect(objc.Send[Rect](tbl.View, "visibleRect"), objc.Send[Rect](tbl.View, "preparedContentRect"))
		rows := int(objc.Send[nsRange](tbl.View, "rowsInRect:", rowRect).Length)
		once := rows * cols

		before := cellViewAsks

		tbl.fitNow()
		settle()

		fit := cellViewAsks - before

		if w := tbl.ColumnWidth("c5"); w <= 30 {
			t.Fatalf("the fit left c5 at %v pt: it changed no width", w)
		}

		if fit > 3*once {
			t.Errorf("the fit asked for %d cell views; laying out %d rows of %d columns once asks %d", fit, rows, cols, once)
		}

		// Control: one update per column, for the first 60 (all 449 take
		// seconds).
		before = cellViewAsks

		for _, c := range tc[:60] {
			tbl.SetColumnWidth(c.ID, 30)
		}

		settle()

		apart := cellViewAsks - before
		if apart < 20*once {
			t.Errorf("control: setting 60 widths one at a time asked %d times, want many more than %d", apart, once)
		}

		t.Logf("%d rows of %d columns: the fit asked %d times, one width at a time %d", rows, cols, fit, apart)
	})
}
