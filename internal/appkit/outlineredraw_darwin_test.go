//go:build darwin

package appkit

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/objc"
)

// redrawSrc is a flat outline whose text changes with gen; every other
// row has a cell with a button, which AppKit never reuses.
type redrawSrc struct{ n, gen int }

func (s *redrawSrc) Children(parent uint64) []uint64 {
	if parent != 0 {
		return nil
	}

	items := make([]uint64, s.n)
	for i := range items {
		items[i] = uint64(i + 1)
	}

	return items
}

func (*redrawSrc) Expandable(uint64) bool { return false }

func (s *redrawSrc) Cell(item uint64) OutlineCell {
	return OutlineCell{Title: fmt.Sprintf("row %d, pass %d", item, s.gen)}
}

func (s *redrawSrc) CellText(item uint64, col string) CellText {
	if col == "text" {
		return CellText{Text: strings.Repeat("word ", 1+(int(item)+s.gen)%7), Wrap: true}
	}

	if (int(item)+s.gen)%2 == 0 {
		return CellText{Text: "View", Buttons: []CellButton{{Icon: Icon{Symbol: "tablecells"}, Tip: "View", Run: func() {}}}}
	}

	return CellText{Text: "-"}
}

// RedrawVisible with automatic row heights reloads only the rows whose
// cells changed: an unchanged row keeps its views (a button cell, made
// fresh on every reload, stays the same object); a changed one gets new
// ones.
func TestRedrawVisibleSkipsUnchanged(t *testing.T) {
	src := &redrawSrc{n: 60}

	var (
		o   *Outline
		win objc.ID
	)

	onMain(t, func() {
		o = NewOutline(src, OutlineOptions{
			Columns:             []Column{{ID: "name", Title: "Name", Width: 120}, {ID: "text", Title: "Text", Width: 160}, {ID: "view", Width: 90}},
			AutomaticRowHeights: true,
		})
		win = NewWindow("redraw", MakeRect(100, 100, 520, 360))
		AddFilling(objc.Msg(win, "contentView"), o.Scroll, 0)
		objc.Msg(win, "orderFront:", objc.Nil)
		o.Reload(0)
		objc.Msg(win, "layoutIfNeeded")
	})

	t.Cleanup(func() { onMain(t, func() { objc.Msg(win, "close") }) })

	// Row 1 (item 2) has a button cell in column 2 while gen is even.
	cellAt := func() objc.ID {
		return objc.Msg(o.View, "viewAtColumn:row:makeIfNecessary:", int64(2), int64(1), false)
	}

	onMain(t, func() {
		before := cellAt()
		if before == objc.Nil {
			t.Fatal("no cell for row 1")
		}

		o.RedrawVisible()

		if cellAt() != before {
			t.Error("an unchanged row was reloaded")
		}

		src.gen++ // every row changes
		o.RedrawVisible()

		if cellAt() == before {
			t.Error("a changed row kept its old cell")
		}
	})
}

// RedrawVisible on a shown outline with automatic row heights and button
// cells, each pass followed by a resize. Reloading the rows through
// reloadDataForRowIndexes:columnIndexes: left a replaced button cell
// referenced after it was freed, and the resize messaged it: a crash
// under NSZombieEnabled, a random one without it.
func TestRedrawVisibleThenResize(t *testing.T) {
	src := &redrawSrc{n: 60}

	var (
		o   *Outline
		win objc.ID
	)

	onMain(t, func() {
		o = NewOutline(src, OutlineOptions{
			Columns: []Column{
				{ID: "name", Title: "Name", Width: 120},
				{ID: "text", Title: "Text", Width: 160},
				{ID: "view", Title: "", Width: 90},
			},
			AutomaticRowHeights: true,
		})
		win = NewWindow("redraw", MakeRect(100, 100, 520, 360))
		AddFilling(objc.Msg(win, "contentView"), o.Scroll, 0)
		objc.Msg(win, "orderFront:", objc.Nil)
		o.Reload(0)
	})

	t.Cleanup(func() { onMain(t, func() { objc.Msg(win, "close") }) })

	const passes = 40

	for i := range passes {
		onMain(t, func() {
			src.gen++
			o.RedrawVisible()

			f := objc.Send[Rect](win, "frame")
			f.Size.Width = 520 - float64(i%2)*220
			objc.Msg(win, "setFrame:display:", f, true)
			objc.Msg(win, "layoutIfNeeded")
			objc.Msg(win, "displayIfNeeded")
		})
		time.Sleep(10 * time.Millisecond) // let the run loop drain its pools
	}

	onMain(t, func() {
		cell := objc.Msg(o.View, "viewAtColumn:row:makeIfNecessary:", int64(0), int64(0), false)
		if cell == objc.Nil {
			t.Fatal("no cell on screen for row 0")
		}

		want := fmt.Sprintf("row 1, pass %d", passes)
		if got := objc.GoString(objc.Msg(objc.Msg(cell, "textField"), "stringValue")); got != want {
			t.Errorf("row 0 after the redraws reads %q, want %q", got, want)
		}
	})
}
