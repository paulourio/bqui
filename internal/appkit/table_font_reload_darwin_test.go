//go:build darwin

package appkit

import (
	"fmt"
	"testing"

	"github.com/paulourio/bqui/internal/objc"
)

// TestTableFontReloadShowsAfterLayout: a cell on screen shows a new font
// family after the table's next layout, which runs before every draw.
// SetFontFamily reloads the rows on screen in place and fills them at that
// layout (finishReload), so a cell read with no layout in between still
// has the old family: the control below. Smoke checks that read cell
// views lay the table out first (internal/smoke cellAfterLayout).
func TestTableFontReloadShowsAfterLayout(t *testing.T) {
	onMain(t, func() {
		objc.Msg(objc.Cls("NSApplication"), "sharedApplication")

		win := NewWindow("font-reload", MakeRect(0, 0, 600, 400))
		defer objc.Msg(win, "close")

		tbl := NewTable(&genSrc{gen: 1, rows: 50}, TableOptions{})
		AddFilling(objc.Msg(win, "contentView"), tbl.Scroll, 0)

		cols := make([]TableColumn, 3)
		for i := range cols {
			cols[i] = TableColumn{ID: fmt.Sprintf("c%d", i), Title: fmt.Sprintf("c%d", i), Width: 120}
		}

		tbl.SetColumns(cols)
		tbl.Reload()
		objc.Msg(win, "orderFront:", objc.Nil)
		objc.Msg(objc.Msg(win, "contentView"), "layoutSubtreeIfNeeded")
		objc.Msg(win, "displayIfNeeded")

		family := func() string {
			cell := objc.Msg(tbl.View, "viewAtColumn:row:makeIfNecessary:", int64(1), int64(0), true)
			if cell == objc.Nil {
				return "<no cell>"
			}

			return objc.GoString(objc.Msg(objc.Msg(objc.Msg(cell, "textField"), "font"), "familyName"))
		}

		before := family()
		if before == "Menlo" || before == "<no cell>" {
			t.Fatalf("cell family before the change: %q", before)
		}

		tbl.SetFontFamily("Menlo")

		// Control: the in-place reload waits for the layout.
		if !tbl.reload.pending {
			t.Errorf("SetFontFamily left no in-place reload pending (reloadData path?)")
		}

		if got := family(); got != before {
			t.Errorf("cell family %q before any layout, want the old %q (the reload is deferred to layout)", got, before)
		}

		objc.Msg(tbl.View, "layoutSubtreeIfNeeded")

		if got := family(); got != "Menlo" {
			t.Errorf("cell family after layout: %q, want Menlo", got)
		}
	})
}
