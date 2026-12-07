//go:build darwin

package appkit

import (
	"testing"

	"github.com/paulourio/bqui/internal/objc"
)

// chipSrc shows one body row (1): an emoji, then a chip span with a
// background, tooltip and link, then plain text.
type chipSrc struct{ bg objc.ID }

func (*chipSrc) Children(parent uint64) []uint64 {
	if parent == 0 {
		return []uint64{1}
	}

	return nil
}

func (*chipSrc) Expandable(uint64) bool { return false }

func (*chipSrc) Cell(uint64) OutlineCell { return OutlineCell{Title: "READ", Wrap: true} }

func (s *chipSrc) CellText(uint64, string) CellText {
	return CellText{Body: true, Mono: true, Wrap: true, Spans: []Span{
		{Text: "😀 x "},
		{Text: "$20", Background: s.bg, ToolTip: "$20: word", Link: "var:20"},
		{Text: ", rest"},
	}}
}

// TestOutlineBodySpanAttributes checks that a body cell's chip carries
// its background, tooltip and link over its exact UTF-16 range (after a
// two-unit emoji) and not over its neighbours, and that a click on the
// link reaches OnLink with the row's item on the next turn, not inside
// the delegate call.
func TestOutlineBodySpanAttributes(t *testing.T) {
	var (
		gotItem uint64
		gotLink string
		calls   int
		inCall  bool
		during  bool
		win     objc.ID
	)

	onMain(t, func() {
		src := &chipSrc{bg: SystemColor("systemYellowColor")}
		o := NewOutline(src, OutlineOptions{
			Columns:             []Column{{ID: "key", Title: "Step", Width: 80}, {ID: "value", Title: "Value", Width: 400}},
			AutomaticRowHeights: true,
			OnLink: func(item uint64, link string) {
				calls++
				during = inCall
				gotItem, gotLink = item, link
			},
		})
		win = NewWindow("body-span", MakeRect(0, 0, 600, 200))

		AddFilling(objc.Msg(win, "contentView"), o.Scroll, 0)
		o.Reload(0)
		objc.Msg(win, "orderFront:", objc.Nil)
		objc.Msg(o.View, "layoutSubtreeIfNeeded")

		row := objc.Send[int64](o.View, "rowForItem:", objc.Number(1))
		col := objc.Send[int64](o.View, "columnWithIdentifier:", objc.String("value"))
		as := CellAttributedString(objc.Msg(o.View, "viewAtColumn:row:makeIfNecessary:", col, row, true))

		if as == objc.Nil {
			t.Fatal("no body text")
		}

		// "😀 x " is 5 UTF-16 units (the emoji takes 2), so "$20" is 5..8.
		at := func(key objc.ID, i uint64) objc.ID {
			return objc.Msg(as, "attribute:atIndex:effectiveRange:", key, i, objc.Nil)
		}

		for _, i := range []uint64{5, 7} {
			if !objc.Send[bool](at(backgroundKey(), i), "isEqual:", src.bg) {
				t.Errorf("index %d: no chip background", i)
			}

			if objc.GoString(at(toolTipKey(), i)) != "$20: word" || objc.GoString(at(linkKey(), i)) != "var:20" {
				t.Errorf("index %d: tooltip %q link %q", i, objc.GoString(at(toolTipKey(), i)), objc.GoString(at(linkKey(), i)))
			}
		}

		for _, i := range []uint64{4, 8} {
			if at(backgroundKey(), i) != objc.Nil || at(toolTipKey(), i) != objc.Nil || at(linkKey(), i) != objc.Nil {
				t.Errorf("index %d: a neighbour of the chip carries its attributes", i)
			}
		}

		if o.ClickBodyLink(1, "value", 4) {
			t.Error("a click off the link was taken")
		}

		inCall = true
		ok := o.ClickBodyLink(1, "value", 6)
		inCall = false

		if !ok {
			t.Fatal("the delegate did not take the link click")
		}
	})

	// OnLink runs on a later turn of the main loop.
	onMain(t, func() { objc.Msg(win, "close") })

	if calls != 1 || during || gotItem != 1 || gotLink != "var:20" {
		t.Errorf("OnLink: %d calls (inside the click: %v), item %d, link %q", calls, during, gotItem, gotLink)
	}
}
