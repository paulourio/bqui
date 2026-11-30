//go:build darwin

package appkit

import (
	"testing"

	"github.com/paulourio/bqui/internal/objc"
)

const eventTypeRightMouseDown = uint64(3)

// rightClickHeader sends a synthesized right mouse down at the centre of
// column i's title to the table's header view and returns the menu it
// offers.
func rightClickHeader(tbl *Table, win objc.ID, i int) objc.ID {
	header := objc.Msg(tbl.View, "headerView")
	r := objc.Send[Rect](header, "headerRectOfColumn:", int64(i))
	p := objc.Send[Point](header, "convertPoint:toView:",
		Point{X: r.Origin.X + r.Size.Width/2, Y: r.Origin.Y + r.Size.Height/2}, objc.Nil)

	ev := objc.Msg(objc.Cls("NSEvent"),
		"mouseEventWithType:location:modifierFlags:timestamp:windowNumber:context:eventNumber:clickCount:pressure:",
		eventTypeRightMouseDown, p, uint64(0), float64(0), objc.Send[int64](win, "windowNumber"), objc.Nil,
		int64(0), int64(1), float32(1))

	return objc.Msg(header, "menuForEvent:", ev)
}

func firstItemTitle(menu objc.ID) string {
	if menu == objc.Nil || objc.Send[int64](menu, "numberOfItems") == 0 {
		return ""
	}

	return objc.GoString(objc.Msg(objc.Msg(menu, "itemAtIndex:", int64(0)), "title"))
}

// TestTableHeaderMenu right-clicks each column title: the header menu is
// built for that column, also after the columns are reordered, and the
// row selection is left alone. The rows' own context menu is unchanged.
func TestTableHeaderMenu(t *testing.T) {
	onMain(t, func() {
		objc.Msg(objc.Cls("NSApplication"), "sharedApplication")

		src := &stubTableSrc{rows: 3, cols: map[string][]CellText{}}
		var rowMenuCalls []string

		tbl := NewTable(src, TableOptions{
			HeaderMenu: func(col string) []MenuItem {
				if col == "gutter" {
					return nil
				}

				return []MenuItem{{Title: "Format " + col, Run: func() {}}}
			},
			Menu: func(_ int, col string) []MenuItem {
				rowMenuCalls = append(rowMenuCalls, col)

				return []MenuItem{{Title: "Copy", Run: func() {}}}
			},
		})

		win := NewWindow("header-menu-test", MakeRect(0, 0, 600, 300))
		defer objc.Msg(win, "close")

		AddFilling(objc.Msg(win, "contentView"), tbl.Scroll, 0)
		tbl.SetColumns([]TableColumn{
			{ID: "gutter", Title: "", Width: 40, Fixed: true},
			{ID: "a", Title: "A", Width: 120},
			{ID: "b", Title: "B", Width: 120},
			{ID: "c", Title: "C", Width: 120},
		})
		tbl.Reload()
		objc.Msg(objc.Msg(win, "contentView"), "layoutSubtreeIfNeeded")
		tbl.SelectRows(1, 1)

		if m := rightClickHeader(tbl, win, 0); m != objc.Nil {
			t.Errorf("the gutter offers a menu: %q", firstItemTitle(m))
		}

		for i, col := range []string{"a", "b", "c"} {
			if got := firstItemTitle(rightClickHeader(tbl, win, i+1)); got != "Format "+col {
				t.Errorf("column %d: menu %q, want %q", i+1, got, "Format "+col)
			}
		}

		// Drag column a to the end: its title is now the fourth.
		objc.Msg(tbl.View, "moveColumn:toColumn:", int64(1), int64(3))

		if got := firstItemTitle(rightClickHeader(tbl, win, 3)); got != "Format a" {
			t.Errorf("after the move: menu %q, want %q", got, "Format a")
		}

		if got := tbl.SelectedRows(); len(got) != 1 || got[0] != 1 {
			t.Errorf("header right-clicks changed the selection to %v", got)
		}

		// Control: the rows' menu still comes from Menu.
		menu := objc.Msg(tbl.View, "menu")
		tbl.rebuildMenu(menu)

		if got := firstItemTitle(menu); got != "Copy" || len(rowMenuCalls) != 1 {
			t.Errorf("row menu %q after %d calls", got, len(rowMenuCalls))
		}
	})
}

// TestTableWithoutHeaderMenu keeps AppKit's header view when no header
// menu is asked for.
func TestTableWithoutHeaderMenu(t *testing.T) {
	onMain(t, func() {
		tbl := NewTable(&stubTableSrc{}, TableOptions{})

		header := objc.Msg(tbl.View, "headerView")
		if _, ok := tableHeaders.Get(header); ok || tbl.headerMenu != objc.Nil {
			t.Error("a table without HeaderMenu got the header menu view")
		}
	})
}
