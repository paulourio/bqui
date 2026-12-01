//go:build darwin

package appkit

import (
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/objc"
)

// TestTableHeaderClicksAndIndicators: clicks on sortable titles reach
// OnHeaderClick, other titles ignore them; indicators read back; the row
// selection is left alone.
func TestTableHeaderClicksAndIndicators(t *testing.T) {
	clicked := make(chan string, 8)

	var (
		tbl *Table
		win objc.ID
	)

	onMain(t, func() {
		SharedApplication()

		tbl = NewTable(&stubTableSrc{rows: 3, cols: map[string][]CellText{}}, TableOptions{
			OnHeaderClick: func(col string) { clicked <- col },
		})
		// The window keeps the table alive between the onMain calls; a
		// freed table drops its pending clicks (Table.later).
		win = NewWindow("table-sort", MakeRect(0, 0, 400, 300))
		AddFilling(objc.Msg(win, "contentView"), tbl.Scroll, 0)
		tbl.SetColumns([]TableColumn{
			{ID: "a", Title: "A", Width: 80, Sortable: true},
			{ID: "b", Title: "B", Width: 80},
			{ID: "c", Title: "C", Width: 80},
		})
		tbl.SetColumnSortable("c", true)
		tbl.SelectRows(1, 1)

		tbl.ClickHeader("a")
		tbl.ClickHeader("b") // not sortable: ignored
		tbl.ClickHeader("c")
	})

	var got []string

	for len(got) < 2 {
		select {
		case c := <-clicked:
			got = append(got, c)
		case <-time.After(5 * time.Second):
			t.Fatalf("clicks %v", got)
		}
	}

	select {
	case c := <-clicked:
		t.Errorf("extra click %q", c)
	case <-time.After(100 * time.Millisecond):
	}

	if got[0] != "a" || got[1] != "c" {
		t.Errorf("clicks %v, want [a c]", got)
	}

	onMain(t, func() {
		defer objc.Msg(win, "close")

		tbl.SetSortIndicators(map[string]SortDir{"a": SortDescending, "c": SortAscending}, "a")

		if a, b, c := tbl.SortIndicator("a"), tbl.SortIndicator("b"), tbl.SortIndicator("c"); a != SortDescending || b != SortNone || c != SortAscending {
			t.Errorf("indicators %d %d %d", a, b, c)
		}

		if h := objc.Msg(tbl.View, "highlightedTableColumn"); h != tbl.colByID["a"] {
			t.Error("primary column not highlighted")
		}

		tbl.SetSortIndicators(nil, "")

		if tbl.SortIndicator("a") != SortNone || objc.Msg(tbl.View, "highlightedTableColumn") != objc.Nil {
			t.Error("indicators not cleared")
		}

		if rows := tbl.SelectedRows(); len(rows) != 1 || rows[0] != 1 {
			t.Errorf("selection changed to %v", rows)
		}
	})
}
