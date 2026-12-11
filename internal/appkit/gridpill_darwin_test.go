//go:build darwin

package appkit

import (
	"testing"

	"github.com/paulourio/bqui/internal/objc"
)

type pillSrc struct {
	fill, text objc.ID
}

func (*pillSrc) NumberOfRows() int { return 4 }

func (s *pillSrc) CellText(_ int, column string) CellText {
	if column == "kind" {
		return CellText{Text: "table", Color: s.text, Pill: s.fill, ToolTip: "table"}
	}
	return CellText{Text: "orders"}
}

func (*pillSrc) RowSeparator(int) bool { return false }

func TestTablePillCellAndEmphasis(t *testing.T) {
	onMain(t, func() {
		objc.Msg(objc.Cls("NSApplication"), "sharedApplication")

		blue := objc.Retain(RGB(0.1, 0.4, 0.85, 1))
		defer objc.Release(blue)
		blueTint := objc.Retain(RGB(0.1, 0.4, 0.85, 0.15))
		defer objc.Release(blueTint)
		green := objc.Retain(RGB(0.1, 0.55, 0.25, 1))
		defer objc.Release(green)
		greenTint := objc.Retain(RGB(0.1, 0.55, 0.25, 0.15))
		defer objc.Release(greenTint)

		src := &pillSrc{fill: blueTint, text: blue}
		tbl := NewTable(src, TableOptions{})
		win := NewWindow("pill-test", MakeRect(0, 0, 400, 240))
		defer objc.Msg(win, "close")

		AddFilling(objc.Msg(win, "contentView"), tbl.Scroll, 0)
		tbl.SetColumns([]TableColumn{{ID: "name", Title: "Name", Width: 180}, {ID: "kind", Title: "Kind", Width: 130}})
		tbl.Reload()
		objc.Msg(objc.Msg(win, "contentView"), "layoutSubtreeIfNeeded")

		if shown, _, _ := tbl.CellPill(0, "name"); shown {
			t.Error("plain text column reported as pill")
		}
		shown, fill, text := tbl.CellPill(0, "kind")
		if !shown || fill != blueTint || text != blue {
			t.Fatalf("row 0 pill = (%v, %#x, %#x), want (true, %#x, %#x)", shown, fill, text, blueTint, blue)
		}

		// Emphasized selection switches the pill to translucent white + white text;
		// returning to normal restores the tinted pill.
		colIdx := objc.Send[int64](tbl.View, "columnWithIdentifier:", objc.String("kind"))
		cell := objc.Msg(tbl.View, "viewAtColumn:row:makeIfNecessary:", colIdx, int64(0), false)
		objc.Msg(cell, "setBackgroundStyle:", backgroundStyleEmphasized)
		_, fill, text = tbl.CellPill(0, "kind")
		if fill != pillEmphasizedFill || text != pillEmphasizedText {
			t.Errorf("emphasized pill = (%#x, %#x), want (%#x, %#x)", fill, text, pillEmphasizedFill, pillEmphasizedText)
		}

		objc.Msg(cell, "setBackgroundStyle:", int64(0))
		_, fill, text = tbl.CellPill(0, "kind")
		if fill != blueTint || text != blue {
			t.Errorf("restored pill = (%#x, %#x), want (%#x, %#x)", fill, text, blueTint, blue)
		}

		// Redraw picks up new colours (light/dark switch) and preserves selection.
		tbl.SelectRows(1, 1)
		src.fill, src.text = greenTint, green
		tbl.Redraw()
		objc.Msg(objc.Msg(win, "contentView"), "layoutSubtreeIfNeeded")

		if sel := tbl.SelectedRows(); len(sel) != 1 || sel[0] != 1 {
			t.Errorf("selection after Redraw = %v, want [1]", sel)
		}
		_, fill, text = tbl.CellPill(2, "kind")
		if fill != greenTint || text != green {
			t.Errorf("recoloured pill = (%#x, %#x), want (%#x, %#x)", fill, text, greenTint, green)
		}
	})
}

type longPillSrc struct{ fill objc.ID }

func (longPillSrc) NumberOfRows() int { return 1 }

func (s longPillSrc) CellText(_ int, column string) CellText {
	if column == "kind" {
		return CellText{Text: "materialized view", Pill: s.fill}
	}
	return CellText{Text: column}
}

func (longPillSrc) RowSeparator(int) bool { return false }

// TestPillColumnWidthAndFillColumn checks that a pill column as wide as
// PillColumnWidth shows its longest label whole, and that a Fill column
// alone takes the table's spare width, as the window grows and shrinks.
func TestPillColumnWidthAndFillColumn(t *testing.T) {
	onMain(t, func() {
		objc.Msg(objc.Cls("NSApplication"), "sharedApplication")

		tint := objc.Retain(RGB(0.1, 0.4, 0.85, 0.15))
		defer objc.Release(tint)

		tbl := NewTable(longPillSrc{fill: tint}, TableOptions{})
		win := NewWindow("fill-test", MakeRect(0, 0, 900, 240))
		defer objc.Msg(win, "close")

		content := objc.Msg(win, "contentView")
		AddFilling(content, tbl.Scroll, 0)

		kind := tbl.PillColumnWidth("Kind", []string{"table", "materialized view", "view"})
		tbl.SetColumns([]TableColumn{
			{ID: "name", Title: "Name", Width: 200, MinWidth: 100},
			{ID: "kind", Title: "Kind", Width: kind, MinWidth: kind, MaxWidth: kind},
			{ID: "place", Title: "Where", Width: 150, MinWidth: 120, Fill: true},
			{ID: "match", Title: "Match", Width: 180, MinWidth: 100},
		})
		tbl.Reload()
		objc.Msg(content, "layoutSubtreeIfNeeded")

		col := objc.Send[int64](tbl.View, "columnWithIdentifier:", objc.String("kind"))
		cell := objc.Msg(tbl.View, "viewAtColumn:row:makeIfNecessary:", col, int64(0), true)
		tf := objc.Msg(cell, "textField")
		need := objc.Send[Size](tf, "intrinsicContentSize").Width
		have := objc.Send[Rect](tf, "frame").Size.Width
		if have+0.5 < need {
			t.Errorf("pill label %.1f pt wide in a %.1f pt column, needs %.1f", have, kind, need)
		}
		if kind > 140 {
			t.Errorf("kind column %.1f pt, want the label's width, not more", kind)
		}

		spare := func() float64 {
			clip := objc.Send[Rect](objc.Msg(tbl.Scroll, "contentView"), "bounds").Size.Width
			spacing := objc.Send[Size](tbl.View, "intercellSpacing").Width
			return clip - 4*spacing - tbl.ColumnWidth("name") - tbl.ColumnWidth("kind") - tbl.ColumnWidth("match")
		}
		for _, width := range []float64{900, 1300, 760} {
			objc.Msg(win, "setContentSize:", Size{Width: width, Height: 240})
			objc.Msg(content, "layoutSubtreeIfNeeded")

			if got := tbl.ColumnWidth("name"); got != 200 {
				t.Errorf("at %v pt: name column %v, want 200 (not Fill)", width, got)
			}
			if got := tbl.ColumnWidth("match"); got != 180 {
				t.Errorf("at %v pt: match column %v, want 180 (not Fill)", width, got)
			}
			if got, want := tbl.ColumnWidth("place"), max(120, spare()); got < want-2 || got > want+2 {
				t.Errorf("at %v pt: fill column %.1f, want about %.1f", width, got, want)
			}
		}
	})
}
