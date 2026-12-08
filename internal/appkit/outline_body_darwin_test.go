//go:build darwin

package appkit

import (
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/objc"
)

// bodyOutlineSrc shows a plain row (1) and a body row (2) whose text is
// lines lines of about 60 characters, the first word of each red.
type bodyOutlineSrc struct {
	lines int
	red   objc.ID
}

func (*bodyOutlineSrc) Children(parent uint64) []uint64 {
	if parent == 0 {
		return []uint64{1, 2}
	}

	return nil
}

func (*bodyOutlineSrc) Expandable(uint64) bool { return false }

func (*bodyOutlineSrc) Cell(item uint64) OutlineCell {
	return OutlineCell{Title: fmt.Sprintf("key %d", item), Wrap: true}
}

func (s *bodyOutlineSrc) spans() []Span {
	var out []Span

	for i := range s.lines {
		out = append(out, Span{Text: "SELECT", Color: s.red}, Span{Text: fmt.Sprintf(" column_%04d, another_column, a_third_column FROM t\n", i)})
	}

	return out
}

func (s *bodyOutlineSrc) CellText(item uint64, _ string) CellText {
	if item != 2 {
		return CellText{Text: "plain value", Wrap: true}
	}

	return CellText{Spans: s.spans(), Mono: true, Wrap: true, Body: true}
}

// TestOutlineBodyCell checks that a body cell shows its text in a text
// view whose height the outline sets to the text's laid-out height at the
// width the view gets, that the row holds it, that a narrower column
// measures it again, and that its context menu is its row's.
func TestOutlineBodyCell(t *testing.T) {
	onMain(t, func() {
		src := &bodyOutlineSrc{lines: 40, red: SystemColor("systemRedColor")}
		o := NewOutline(src, OutlineOptions{
			Columns: []Column{
				{ID: "key", Title: "Property", Width: 100},
				{ID: "value", Title: "Value", Width: 700},
			},
			AutomaticRowHeights: true,
			Menu: func(item uint64) []MenuItem {
				return []MenuItem{{Title: fmt.Sprintf("item %d", item), Run: func() {}}}
			},
		})
		win := NewWindow("body-cell", MakeRect(0, 0, 900, 600))
		defer objc.Msg(win, "close")

		AddFilling(objc.Msg(win, "contentView"), o.Scroll, 0)
		o.Reload(0)
		objc.Msg(win, "orderFront:", objc.Nil)

		row := objc.Send[int64](o.View, "rowForItem:", objc.Number(2))
		col := objc.Send[int64](o.View, "columnWithIdentifier:", objc.String("value"))

		// check lays the outline out and returns the body's text view and
		// its measured height and width, failing on a mismatch.
		check := func(stage string) (objc.ID, float64, float64) {
			o.InvalidateRowHeights()
			objc.Msg(o.View, "layoutSubtreeIfNeeded")

			cell := objc.Msg(o.View, "viewAtColumn:row:makeIfNecessary:", col, row, true)
			objc.Msg(o.View, "layoutSubtreeIfNeeded")

			tv := objc.Msg(objc.Msg(cell, "subviews"), "firstObject")
			if !objc.Send[bool](tv, "isKindOfClass:", objc.Cls("NSTextView")) {
				t.Fatalf("%s: the body cell holds no text view", stage)
			}

			heights, widths := o.BodyHeights()
			if len(heights) != 1 {
				t.Fatalf("%s: %d body cells, want 1", stage, len(heights))
			}

			frame := objc.Send[Rect](tv, "frame")
			if math.Abs(frame.Size.Width-widths[0]) > 0.5 {
				t.Errorf("%s: text measured at width %.1f, drawn at %.1f", stage, widths[0], frame.Size.Width)
			}

			if math.Abs(frame.Size.Height-heights[0]) > 0.5 {
				t.Errorf("%s: text view %.1f pt tall, measured %.1f", stage, frame.Size.Height, heights[0])
			}

			if rh := objc.Send[Rect](o.View, "rectOfRow:", row).Size.Height; rh < heights[0]+2*cellPad-0.5 {
				t.Errorf("%s: row %.1f pt tall, text %.1f", stage, rh, heights[0])
			}

			return tv, heights[0], widths[0]
		}

		tv, wide, _ := check("wide")

		font := objc.Msg(objc.Cls("NSFont"), "monospacedSystemFontOfSize:weight:", UISize(monoFontSize), 0.0)
		line := objc.Send[float64](objc.Msg(tv, "layoutManager"), "defaultLineHeightForFont:", font)

		// One line per source line, plus the empty line after the last
		// newline.
		if want := float64(src.lines+1) * line; math.Abs(wide-want) > 1 {
			t.Errorf("wide: text %.1f pt tall, want %.1f (%d lines)", wide, want, src.lines+1)
		}

		got := objc.GoString(objc.Msg(tv, "string"))
		if want := strings.Count(got, "SELECT"); want != src.lines {
			t.Errorf("text holds %d lines, want %d", want, src.lines)
		}

		o.SetColumnWidth("value", 180)

		_, narrow, w := check("narrow")
		if narrow < 2*wide {
			t.Errorf("narrow (%.0f pt): text %.1f pt tall, want over twice %.1f", w, narrow, wide)
		}

		as := CellAttributedString(objc.Msg(o.View, "viewAtColumn:row:makeIfNecessary:", col, row, true))
		if c := objc.Msg(as, "attribute:atIndex:effectiveRange:", objc.String("NSColor"), uint64(0), objc.Nil); !objc.Send[bool](c, "isEqual:", src.red) {
			t.Error("the body lost its colors")
		}

		menuTitles := func() []string {
			menu := o.bodyMenu(tv)

			var titles []string
			for i := range objc.Send[int64](menu, "numberOfItems") {
				titles = append(titles, objc.GoString(objc.Msg(objc.Msg(menu, "itemAtIndex:", i), "title")))
			}

			return titles
		}

		if got := menuTitles(); len(got) != 1 || got[0] != "item 2" {
			t.Errorf("menu %q, want the row's [item 2]", got)
		}

		objc.Msg(tv, "setSelectedRange:", objc.Range{Length: 6})

		if got := menuTitles(); len(got) != 3 || got[0] != "Copy" || got[2] != "item 2" {
			t.Errorf("menu with a selection %q, want [Copy, separator, item 2]", got)
		}

		// RedrawVisible must preserve the user's text selection inside a live body cell.
		o.RedrawVisible()
		if sel := objc.Send[objc.Range](tv, "selectedRange"); sel.Length != 6 {
			t.Errorf("RedrawVisible cleared body selection: got %+v, want Length=6", sel)
		}

		// RestyleBody span-count change fallback refreshes b.spans so subsequent
		// same-count RestyleBody calls still apply new colors.
		full := objc.GoString(objc.Msg(tv, "string"))
		blue := SystemColor("systemBlueColor")
		green := SystemColor("systemGreenColor")
		if !o.RestyleBody(2, "value", []Span{{Text: full, Color: blue}}) {
			t.Fatal("RestyleBody single-span fallback returned false")
		}
		origGreen := src.spans()
		for i := range origGreen {
			if origGreen[i].Color != objc.Nil {
				origGreen[i].Color = green
			}
		}
		if !o.RestyleBody(2, "value", origGreen) {
			t.Fatal("RestyleBody back to multi-span returned false")
		}
		if !o.RestyleBody(2, "value", src.spans()) {
			t.Fatal("RestyleBody diff to red returned false")
		}
		as2 := CellAttributedString(objc.Msg(o.View, "viewAtColumn:row:makeIfNecessary:", col, row, true))
		if c := objc.Msg(as2, "attribute:atIndex:effectiveRange:", objc.String("NSColor"), uint64(0), objc.Nil); !objc.Send[bool](c, "isEqual:", src.red) {
			t.Error("RestyleBody after span-count fallback kept stale cached colors")
		}
	})
}

type buttonRebindSrc struct {
	group   int
	clicked *int
}

func (*buttonRebindSrc) Children(parent uint64) []uint64 {
	if parent == 0 {
		return []uint64{1}
	}

	return nil
}

func (*buttonRebindSrc) Expandable(uint64) bool { return false }

func (s *buttonRebindSrc) Cell(uint64) OutlineCell {
	return OutlineCell{Title: fmt.Sprintf("row-g%d", s.group)}
}

func (s *buttonRebindSrc) CellText(_ uint64, col string) CellText {
	if col != "action" {
		return CellText{Text: fmt.Sprintf("val-%d", s.group)}
	}

	g := s.group

	return CellText{
		Text: "View Results",
		Buttons: []CellButton{{
			Icon: Icon{Symbol: "tablecells"},
			Tip:  "View Results",
			Run:  func() { *s.clicked = g },
		}},
	}
}

func TestOutlineRedrawVisibleRebindsButtonClosures(t *testing.T) {
	onMain(t, func() {
		clicked := -1
		src := &buttonRebindSrc{group: 1, clicked: &clicked}
		o := NewOutline(src, OutlineOptions{
			Columns: []Column{
				{ID: "num", Title: "#", Width: 80},
				{ID: "val", Title: "Val", Width: 80},
				{ID: "action", Title: "Results", Width: 140},
			},
			AutomaticRowHeights: true,
		})
		win := NewWindow("button-rebind", MakeRect(0, 0, 400, 200))
		defer objc.Msg(win, "close")

		AddFilling(objc.Msg(win, "contentView"), o.Scroll, 0)
		o.Reload(0)
		objc.Msg(win, "orderFront:", objc.Nil)
		objc.Msg(o.View, "layoutSubtreeIfNeeded")

		src.group = 2
		o.RedrawVisible()
		objc.Msg(o.View, "layoutSubtreeIfNeeded")

		col := objc.Send[int64](o.View, "columnWithIdentifier:", objc.String("action"))
		cell := objc.Msg(o.View, "viewAtColumn:row:makeIfNecessary:", col, int64(0), false)
		if cell == objc.Nil {
			t.Fatal("action cell is nil")
		}

		btn := objc.Msg(objc.Msg(cell, "subviews"), "objectAtIndex:", uint64(1))
		objc.Msg(btn, "performClick:", objc.Nil)

		if clicked != 2 {
			t.Fatalf("clicked button ran stale closure for group %d, want 2", clicked)
		}
	})
}
