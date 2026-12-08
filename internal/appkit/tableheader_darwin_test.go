//go:build darwin

package appkit

import (
	"math"
	"strings"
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
// menu or auto-fit is asked for.
func TestTableWithoutHeaderMenu(t *testing.T) {
	onMain(t, func() {
		tbl := NewTable(&stubTableSrc{}, TableOptions{})

		header := objc.Msg(tbl.View, "headerView")
		if _, ok := tableHeaders.Get(header); ok || tbl.headerMenu != objc.Nil {
			t.Error("a table without HeaderMenu or AutoFit got the custom header view")
		}
	})
}

// TestTableHeaderDividerDoubleClick checks double-clicking column edges on an
// AutoFit table: short hand-resized columns snap back to content, capped wide
// columns expand past the default cap up to their content, fixed gutters are
// ignored, reordered columns target the column to the left, and clicking the
// middle of a header does not trigger divider auto-fit.
func TestTableHeaderDividerDoubleClick(t *testing.T) {
	var (
		tbl *Table
		win objc.ID
	)

	onMain(t, func() {
		objc.Msg(objc.Cls("NSApplication"), "sharedApplication")

		wideText := strings.Repeat("W", 70)
		src := &stubTableSrc{
			rows: 2,
			cols: map[string][]CellText{
				"gutter": {{Text: "1"}, {Text: "2"}},
				"short":  {{Text: "alice"}, {Text: "bob"}},
				"wide":   {{Text: wideText}, {Text: "ok"}},
			},
		}

		tbl = NewTable(src, TableOptions{
			AutoFit: true,
			Fit:     FitLimits{Pad: 18, Min: 48, Max: 360},
		})

		win = NewWindow("header-divider-test", MakeRect(0, 0, 900, 300))
		AddFilling(objc.Msg(win, "contentView"), tbl.Scroll, 0)
		tbl.SetColumns([]TableColumn{
			{ID: "gutter", Title: "#", Width: 40, Fixed: true},
			{ID: "short", Title: "Short", Width: 60},
			{ID: "wide", Title: "Wide", Width: 60},
		})
		tbl.Reload()
		objc.Msg(objc.Msg(win, "contentView"), "layoutSubtreeIfNeeded")
	})
	defer onMain(t, func() { objc.Msg(win, "close") })

	// Let Reload's queued fit settle before testing divider double-clicks.
	onMain(t, func() {})

	onMain(t, func() {
		shortFit := tbl.ColumnWidth("short")
		wideCapped := tbl.ColumnWidth("wide")
		if wideCapped > 361 {
			t.Fatalf("initial wide width = %.1f, want capped at <= 360", wideCapped)
		}

		// Narrow "short" by hand (mark as user-resized) and double-click its edge.
		tbl.SetColumnWidth("short", 30)
		tbl.noteColumnResized(tbl.colByID["short"], 1)
		if !tbl.UserSized("short") {
			t.Fatal("short was not marked UserSized")
		}

		if !DoubleClickHeaderDivider(tbl.View, "short") {
			t.Fatal("DoubleClickHeaderDivider(short) returned false")
		}

		if got := tbl.ColumnWidth("short"); math.Abs(got-shortFit) > 1 {
			t.Errorf("short width after divider double-click = %.1f, want %.1f", got, shortFit)
		}

		if tbl.UserSized("short") {
			t.Error("short remained UserSized after snapping back within default cap")
		}

		// Double-click "wide" right edge: expands past default 360 cap to show content.
		if !DoubleClickHeaderDivider(tbl.View, "wide") {
			t.Fatal("DoubleClickHeaderDivider(wide) returned false")
		}

		if got := tbl.ColumnWidth("wide"); got <= wideCapped+20 {
			t.Errorf("wide width after divider double-click = %.1f, want > %.1f", got, wideCapped)
		}

		if !tbl.UserSized("wide") {
			t.Error("wide expanded past default cap was not marked UserSized")
		}

		// Double-clicking the fixed gutter's right edge leaves gutter unchanged.
		gutterBefore := tbl.ColumnWidth("gutter")
		if !DoubleClickHeaderDivider(tbl.View, "gutter") {
			t.Fatal("DoubleClickHeaderDivider(gutter) returned false")
		}

		if got := tbl.ColumnWidth("gutter"); got != gutterBefore {
			t.Errorf("gutter width changed from %.1f to %.1f", gutterBefore, got)
		}

		// Reorder "short" past "wide", narrow it, and verify double-clicking its
		// right edge still fits "short" (and leaves "wide" untouched).
		wideExpanded := tbl.ColumnWidth("wide")
		objc.Msg(tbl.View, "moveColumn:toColumn:", int64(1), int64(2))
		objc.Msg(objc.Msg(win, "contentView"), "layoutSubtreeIfNeeded")
		tbl.SetColumnWidth("short", 30)

		if !DoubleClickHeaderDivider(tbl.View, "short") {
			t.Fatal("DoubleClickHeaderDivider(short after move) returned false")
		}

		if got := tbl.ColumnWidth("short"); math.Abs(got-shortFit) > 1 {
			t.Errorf("short width after move + divider double-click = %.1f, want %.1f", got, shortFit)
		}

		if got := tbl.ColumnWidth("wide"); got != wideExpanded {
			t.Errorf("wide width changed from %.1f to %.1f when fitting short", wideExpanded, got)
		}

		// Double-clicking the middle of "short"'s header must NOT auto-fit it.
		tbl.SetColumnWidth("short", 200)
		objc.Msg(objc.Msg(win, "contentView"), "layoutSubtreeIfNeeded")
		header := objc.Msg(tbl.View, "headerView")
		ci := objc.Send[int64](tbl.View, "columnWithIdentifier:", objc.String("short"))
		r := objc.Send[Rect](header, "headerRectOfColumn:", ci)
		clickMiddle(header, r, 2, 0)

		if got := tbl.ColumnWidth("short"); math.Abs(got-200) > 1 {
			t.Errorf("middle header double-click changed short from 200 to %.1f", got)
		}
	})
}

func TestOutlineHeaderDividerDoubleClick(t *testing.T) {
	onMain(t, func() {
		src := dragTestSource{kids: map[uint64][]uint64{0: {1}}}
		o := NewOutline(src, OutlineOptions{
			Columns: []Column{
				{ID: "a", Title: "A", Width: 100, MinWidth: 40},
				{ID: "b", Title: "B", Width: 100, MinWidth: 40},
			},
		})

		var got []string
		o.SetOnHeaderDividerDoubleClick(func(col string) { got = append(got, col) })

		win := NewWindow("outline-divider-test", MakeRect(0, 0, 400, 200))
		defer objc.Msg(win, "close")

		AddFilling(objc.Msg(win, "contentView"), o.Scroll, 0)
		o.Reload(0)
		objc.Msg(objc.Msg(win, "contentView"), "layoutSubtreeIfNeeded")

		if !DoubleClickHeaderDivider(o.View, "a") || !DoubleClickHeaderDivider(o.View, "b") {
			t.Fatal("DoubleClickHeaderDivider returned false on outline")
		}

		if len(got) != 2 || got[0] != "a" || got[1] != "b" {
			t.Errorf("outline divider callbacks = %q, want [a b]", got)
		}
	})
}
